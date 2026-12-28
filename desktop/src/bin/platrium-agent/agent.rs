//! Follows who is signed in, and keeps their files up to date.

use std::collections::{HashMap, HashSet};
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex, RwLock};
use std::time::Duration;

use anyhow::{Context, Result, bail};
use clap::Parser;
use platrium::accounts::{self, Account, Accounts};
use platrium::kept;
use platrium::status::{self, AccountStatus, Problem, Status};
use platrium_sync::{Error, Folders, Keeping, RemoteServer, Sync, Timing, clean, rescue_all, unsent};
use tokio::signal::unix::{SignalKind, signal};
use tokio::sync::Notify;
use tokio::task::AbortHandle;

use crate::fuse;

/// How often the list of accounts is looked at, and the status is written if it is new.
const ACCOUNTS: Duration = Duration::from_secs(1);
/// How many changes the status names for each account.
const NAMED: usize = 50;
/// How often the server is asked for changes while somebody uses the files, and while nobody does.
const IN_USE: Duration = Duration::from_secs(20);
const IDLE: Duration = Duration::from_secs(300);

#[derive(Parser)]
#[command(name = "platrium-agent", version, about = "Shows your files in Platrium as a folder on this computer")]
pub struct Args {
    /// The folder to show them in [default: ~/Platrium]
    #[arg(long, env = "PLATRIUM_MOUNT")]
    mount: Option<PathBuf>,
    /// How many gigabytes of contents to keep on this computer, for each account
    #[arg(long, env = "PLATRIUM_CACHE_GB", default_value_t = 10)]
    cache_gb: u64,
    /// List the changes that the server doesn't have yet, and end
    #[arg(long)]
    unsent: bool,
}

/// The files of an account.
pub struct Files {
    /// Tells accounts apart as long as the agent runs.
    pub index: u64,
    pub sync: Sync<RemoteServer>,
    problem: Mutex<Option<Problem>>,
    used: AtomicBool,
    wake: Notify,
    /// How often it was up to date with the server.
    refreshed: AtomicU64,
    keeping: Keeping,
    keeping_problem: Mutex<Option<String>>,
}

impl Files {
    /// Somebody looks at them, so changes on the server matter now.
    pub fn touch(&self) {
        if !self.used.swap(true, Ordering::Relaxed) {
            self.wake.notify_one();
        }
    }

    /// Has everything here that the user wants to have here.
    async fn keep(&self, account: &str) {
        let mut done = None;
        loop {
            // First, so that nothing is missed that changes meanwhile.
            let refreshed = self.refreshed.load(Ordering::Relaxed);
            match kept::read(account) {
                Ok(ids) => {
                    let now = Some((ids, refreshed));
                    if now != done {
                        let kept = self.sync.keep(&now.as_ref().expect("it was set").0, &self.keeping).await;
                        let is_done = kept.is_ok();
                        *self.keeping_problem.lock().expect("problem lock") = kept.err().map(|e| e.to_string());
                        if is_done {
                            done = now;
                            continue;
                        }
                        tokio::time::sleep(IN_USE).await;
                    }
                }
                Err(e) => eprintln!("What to keep here can't be read: {e:#}"),
            }
            tokio::time::sleep(ACCOUNTS).await;
        }
    }

    async fn follow(&self) {
        // Something may be left from the last time.
        let mut said = Some(Error::Gone);
        loop {
            let used = self.used.swap(false, Ordering::Relaxed);
            let problem = self.sync.refresh().await.err();
            // Once, and not every time.
            if problem != said
                && let Some(e) = &problem
            {
                eprintln!("Changes on the server can't be read: {e}");
            }
            if problem.is_none() {
                self.refreshed.fetch_add(1, Ordering::Relaxed);
            }
            if problem.is_none() && said.is_some() {
                self.sync.send_soon();
            }
            let problem_now = problem.as_ref().map(|e| if *e == Error::SignedOut { Problem::SignedOut } else { Problem::Unreachable });
            *self.problem.lock().expect("problem lock") = problem_now;
            said = problem;
            if problem_now == Some(Problem::Unreachable) || used && problem_now.is_none() {
                tokio::time::sleep(IN_USE).await;
            } else {
                let _ = tokio::time::timeout(IDLE, self.wake.notified()).await;
                // Whoever keeps looking must not make us ask all the time.
                tokio::time::sleep(Duration::from_secs(1)).await;
            }
        }
    }
}

/// By the name of the folder that shows them.
pub type Shown = Arc<RwLock<Vec<(String, Arc<Files>)>>>;

struct Agent {
    state: PathBuf,
    cache: PathBuf,
    rescue: PathBuf,
    cache_limit: u64,
    shown: Shown,
    /// Everybody who was signed in since the start.
    known: HashMap<String, Known>,
}

struct Known {
    index: u64,
    /// Nothing after signing out.
    running: Option<(String, Arc<Files>, AbortHandle)>,
}

pub async fn run(args: Args) -> Result<()> {
    let accounts = Accounts::open()?;
    let state = accounts::state_folder()?;
    let cache = accounts::xdg_folder("XDG_CACHE_HOME", ".cache")?;
    if args.unsent {
        return list_unsent(&accounts, &state);
    }
    accounts::create_private(&state)?;
    accounts::create_private(&cache)?;
    let Some(_lock) = status::lock()? else { bail!("platrium-agent runs already") };

    let mount = args.mount.map_or_else(|| Ok(accounts::home()?.join("Platrium")), anyhow::Ok)?;
    let shown = Shown::default();
    let mut agent = Agent {
        state: state.join("accounts"),
        cache: cache.join("accounts"),
        rescue: accounts::xdg_folder("XDG_DATA_HOME", ".local/share")?.join("unsent"),
        cache_limit: args.cache_gb * 1_000_000_000,
        shown: shown.clone(),
        known: HashMap::new(),
    };
    agent.update(accounts.all()?)?;
    let over = Arc::new(Notify::new());
    let _mounted = fuse::mount(&mount, state.clone(), shown, over.clone()).with_context(|| format!("{} can't be used", mount.display()))?;
    println!("Your files are in {}", mount.display());

    let (mut interrupt, mut terminate) = (signal(SignalKind::interrupt())?, signal(SignalKind::terminate())?);
    let mut tick = tokio::time::interval(ACCOUNTS);
    let mut written = None;
    loop {
        tokio::select! {
            _ = tick.tick() => {
                let update = accounts.all().and_then(|all| {
                    agent.update(all)?;
                    let status = agent.status(&mount)?;
                    if written.as_ref() != Some(&status) {
                        status::write(&status)?;
                        written = Some(status);
                    }
                    Ok(())
                });
                if let Err(e) = update {
                    eprintln!("{e:#}");
                }
            }
            _ = over.notified() => bail!("{} was unmounted", mount.display()),
            _ = interrupt.recv() => return Ok(()),
            _ = terminate.recv() => return Ok(()),
        }
    }
}

impl Agent {
    /// Starts and stops what is needed for these accounts, and deletes what is left of others.
    fn update(&mut self, accounts: Vec<Account>) -> Result<()> {
        let keys: Vec<String> = accounts.iter().map(Account::key).collect();
        for (key, known) in &mut self.known {
            if !keys.contains(key)
                && let Some((_, _, following)) = known.running.take()
            {
                following.abort();
            }
        }
        for (account, key) in accounts.iter().zip(&keys) {
            let next = self.known.len() as u64 + 1;
            let known = self.known.entry(key.clone()).or_insert(Known { index: next, running: None });
            if known.running.as_ref().is_some_and(|(token, ..)| *token == account.token) {
                continue;
            }
            if let Some((_, _, following)) = known.running.take() {
                following.abort();
            }
            let state = self.state.join(key);
            accounts::create_private(&state)?;
            let folders = Folders { state, cache: self.cache.join(key), rescue: self.rescue.clone() };
            let server = RemoteServer::new(&account.server, &account.token)?;
            let files = Arc::new(Files {
                index: known.index,
                sync: Sync::open(Arc::new(server), &folders, self.cache_limit, Timing::default())?,
                problem: Mutex::default(),
                used: AtomicBool::new(true),
                wake: Notify::new(),
                refreshed: AtomicU64::new(0),
                keeping: Keeping::default(),
                keeping_problem: Mutex::default(),
            });
            let followed = files.clone();
            let key = key.clone();
            let following = tokio::spawn(async move { tokio::join!(followed.follow(), followed.sync.send_all(), followed.keep(&key)) }).abort_handle();
            known.running = Some((account.token.clone(), files, following));
        }

        let files = |key: &String| self.known[key].running.as_ref().expect("it was started above").1.clone();
        *self.shown.write().expect("shown lock") = names(&accounts).into_iter().zip(keys.iter().map(files)).collect();
        // Last, when nothing shows them any more.
        delete_others(&self.state, &keys, |account| Ok(rescue_all(account, &self.rescue)?))?;
        delete_others(&self.cache, &keys, |_| Ok(()))
    }

    fn status(&self, mount: &Path) -> Result<Status> {
        let shown = self.shown.read().expect("shown lock").clone();
        let accounts = shown.into_iter().map(|(folder, files)| {
            let (key, _) = self.known.iter().find(|(_, known)| known.index == files.index).expect("it is known");
            let (waiting, unsent) = files.sync.waiting(NAMED)?;
            let problem = *files.problem.lock().expect("problem lock");
            let missing = files.keeping.missing.load(Ordering::Relaxed);
            let missing_because = files.keeping_problem.lock().expect("problem lock").clone().filter(|_| problem.is_none());
            Ok(AccountStatus { key: key.clone(), folder, problem, waiting, unsent, missing, missing_because })
        });
        Ok(Status { mount: mount.into(), accounts: accounts.collect::<Result<_>>()? })
    }
}

fn list_unsent(accounts: &Accounts, state: &Path) -> Result<()> {
    let accounts = accounts.all()?;
    for (account, name) in accounts.iter().zip(names(&accounts)) {
        let folder = state.join("accounts").join(account.key());
        if !folder.exists() {
            continue;
        }
        for change in unsent(&folder)? {
            let problem = change.problem.map(|why| format!(": {why}")).unwrap_or_default();
            println!("{name}/{}{problem}", change.path);
        }
    }
    Ok(())
}

/// What the accounts are called: by their address, and by their server too if that isn't enough.
fn names(accounts: &[Account]) -> Vec<String> {
    let mut taken = HashSet::new();
    let mut names = Vec::new();
    for account in accounts {
        let alone = taken.insert(&account.email);
        names.push(clean(&if alone { account.email.clone() } else { format!("{} ({})", account.email, account.host()) }));
    }
    names
}

fn delete_others(folder: &Path, keys: &[String], before: impl Fn(&Path) -> Result<()>) -> Result<()> {
    if !folder.exists() {
        return Ok(());
    }
    for account in fs::read_dir(folder)? {
        let account = account?;
        if !keys.iter().any(|key| account.file_name() == key.as_str()) {
            before(&account.path())?;
            fs::remove_dir_all(account.path())?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn accounts_have_names_of_their_own() {
        let account = |server: &str, email: &str| Account { server: server.into(), user_id: "1".into(), email: email.into(), token: String::new() };
        let accounts = [account("https://a.example", "ada@x"), account("https://b.example:8443", "ada@x"), account("https://b.example", "bob@x")];
        assert_eq!(names(&accounts), ["ada@x", "ada@x (b.example:8443)", "bob@x"]);
        assert_eq!(accounts[1].key(), "1@b.example_8443");
    }
}
