//! Follows who is signed in, and keeps their files up to date.

use std::collections::{HashMap, HashSet};
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex, RwLock};
use std::time::Duration;

#[cfg(target_os = "linux")]
use anyhow::Context;
use anyhow::{Result, bail};
use clap::Parser;
use platrium::accounts::{self, Account, Accounts};
use platrium::explorer::shown::windows_name;
#[cfg(not(windows))]
use platrium::kept;
use platrium::status::{self, AccountStatus, Problem, Status};
use platrium_sync::{Error, Folders, Keeping, RemoteServer, Sync, Timing, Unsent, clean, rescue_all, unsent};
use tokio::sync::Notify;
use tokio::task::AbortHandle;

#[cfg(windows)]
use crate::explorers::Explorers;
#[cfg(target_os = "linux")]
use crate::fuse;

/// How often the list of accounts is looked at, and the status is written if it is new.
const ACCOUNTS: Duration = Duration::from_secs(1);
/// How many changes the status names for each account.
const NAMED: usize = 50;
/// How often the server is asked for changes while somebody uses the files, and while nobody does.
const IN_USE: Duration = Duration::from_secs(20);
const IDLE: Duration = Duration::from_secs(300);

/// Windows keeps the contents of files itself.
const CACHE_GB: u64 = if cfg!(windows) { 2 } else { 10 };

#[derive(Parser)]
#[command(name = "platrium-agent", version, about = "Shows your files in Platrium as a folder on this computer")]
pub struct Args {
    /// The folder to show them in [default: ~/Platrium]
    #[arg(long, env = "PLATRIUM_MOUNT")]
    mount: Option<PathBuf>,
    /// How many gigabytes of contents to keep on this computer, for each account
    #[arg(long, env = "PLATRIUM_CACHE_GB", default_value_t = CACHE_GB)]
    cache_gb: u64,
    /// List the changes that the server doesn't have yet, and end
    #[arg(long)]
    unsent: bool,
    /// Take all files off this computer and sign out everybody, before Platrium is uninstalled
    #[cfg(windows)]
    #[arg(long)]
    remove: bool,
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
    refused: Mutex<Vec<Unsent>>,
}

impl Files {
    /// Goes up each time that everything from the server is known.
    #[cfg(windows)]
    pub fn refreshed(&self) -> u64 {
        self.refreshed.load(Ordering::Relaxed)
    }

    /// Windows keeps files itself, and we only say how far that is.
    #[cfg(windows)]
    pub fn say_missing(&self, files: usize, problem: Option<String>) {
        self.keeping.missing.store(files, Ordering::Relaxed);
        *self.keeping_problem.lock().expect("problem lock") = problem;
    }

    /// What can't be sent at all.
    #[cfg(windows)]
    pub fn say_refused(&self, refused: Vec<Unsent>) {
        *self.refused.lock().expect("refused lock") = refused;
    }

    /// Somebody looks at them, so changes on the server matter now.
    pub fn touch(&self) {
        if !self.used.swap(true, Ordering::Relaxed) {
            self.wake.notify_one();
        }
    }

    /// Has everything here that the user wants to have here.
    #[cfg(not(windows))]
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
    #[cfg(windows)]
    explorers: Explorers,
}

struct Known {
    index: u64,
    /// Nothing after signing out.
    running: Option<(String, Arc<Files>, AbortHandle)>,
}

pub async fn run(args: Args) -> Result<()> {
    let accounts = Accounts::open()?;
    let state = accounts::state_folder()?;
    let cache = accounts::cache_folder()?;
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
        rescue: accounts::rescue_folder()?,
        cache_limit: args.cache_gb * 1_000_000_000,
        shown: shown.clone(),
        known: HashMap::new(),
        #[cfg(windows)]
        explorers: Explorers::new(&mount),
    };
    #[cfg(windows)]
    if args.remove {
        return agent.remove(&accounts).await;
    }
    agent.update(accounts.all()?).await?;
    let over = Arc::new(Notify::new());
    #[cfg(target_os = "linux")]
    let _mounted = fuse::mount(&mount, state.clone(), shown, over.clone()).with_context(|| format!("{} can't be used", mount.display()))?;
    println!("Your files are in {}", mount.display());

    let end = end();
    tokio::pin!(end);
    let mut tick = tokio::time::interval(ACCOUNTS);
    let mut written = None;
    loop {
        tokio::select! {
            _ = tick.tick() => {
                let update = async {
                    agent.update(accounts.all()?).await?;
                    let status = agent.status(&mount)?;
                    if written.as_ref() != Some(&status) {
                        status::write(&status)?;
                        written = Some(status);
                    }
                    anyhow::Ok(())
                };
                if let Err(e) = update.await {
                    eprintln!("{e:#}");
                }
            }
            _ = over.notified() => bail!("{} was unmounted", mount.display()),
            ended = &mut end => return ended,
        }
    }
}

/// Waits until somebody wants the agent to end.
async fn end() -> Result<()> {
    #[cfg(unix)]
    {
        use tokio::signal::unix::{SignalKind, signal};
        let mut terminate = signal(SignalKind::terminate())?;
        tokio::select! {
            _ = terminate.recv() => Ok(()),
            interrupted = tokio::signal::ctrl_c() => Ok(interrupted?),
        }
    }
    #[cfg(windows)]
    Ok(tokio::signal::ctrl_c().await?)
}

impl Agent {
    /// Starts and stops what is needed for these accounts, and deletes what is left of others.
    async fn update(&mut self, accounts: Vec<Account>) -> Result<()> {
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
                refused: Mutex::default(),
            });
            let followed = files.clone();
            #[cfg(not(windows))]
            let key = key.clone();
            let following = tokio::spawn(async move {
                #[cfg(not(windows))]
                tokio::join!(followed.follow(), followed.sync.send_all(), followed.keep(&key));
                #[cfg(windows)]
                tokio::join!(followed.follow(), followed.sync.send_all());
            })
            .abort_handle();
            known.running = Some((account.token.clone(), files, following));
        }

        let files = |key: &String| self.known[key].running.as_ref().expect("it was started above").1.clone();
        let shown: Vec<_> = names(&accounts).into_iter().zip(keys.iter().map(files)).collect();
        *self.shown.write().expect("shown lock") = shown.clone();
        #[cfg(windows)]
        self.explorers.update(&shown, &keys, &self.state).await;
        // Last, when nothing shows them any more.
        delete_others(&self.state, &keys, |account| {
            #[cfg(windows)]
            crate::explorers::remove(account)?;
            Ok(rescue_all(account, &self.rescue)?)
        })?;
        delete_others(&self.cache, &keys, |_| Ok(()))
    }

    /// Changes that weren't sent stay in the folder for them.
    #[cfg(windows)]
    async fn remove(&mut self, accounts: &Accounts) -> Result<()> {
        for account in accounts.all()? {
            // The server may be gone, and nobody wants to wait for it.
            let _ = tokio::time::timeout(Duration::from_secs(5), account.end_token()).await;
            accounts.remove(&account)?;
        }
        self.update(Vec::new()).await
    }

    fn status(&self, mount: &Path) -> Result<Status> {
        let shown = self.shown.read().expect("shown lock").clone();
        let accounts = shown.into_iter().map(|(folder, files)| {
            let (key, _) = self.known.iter().find(|(_, known)| known.index == files.index).expect("it is known");
            let (mut waiting, more) = files.sync.waiting(NAMED)?;
            let mut unsent = files.refused.lock().expect("refused lock").clone();
            waiting += unsent.len();
            unsent.extend(more);
            unsent.truncate(NAMED);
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
        let name = clean(&if alone { account.email.clone() } else { format!("{} ({})", account.email, account.host()) });
        names.push(if cfg!(windows) { windows_name(&name) } else { name });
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
        let second = if cfg!(windows) { "ada@x (b.example_8443)" } else { "ada@x (b.example:8443)" };
        assert_eq!(names(&accounts), ["ada@x", second, "bob@x"]);
        assert_eq!(accounts[1].key(), "1@b.example_8443");
    }
}
