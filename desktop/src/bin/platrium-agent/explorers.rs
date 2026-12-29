//! Shows the files of each account in Explorer, in a folder of its own.

use std::collections::HashMap;
use std::fs;
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use anyhow::Result;
use futures::FutureExt;
use futures::future::BoxFuture;
use platrium::explorer::changes::Theirs;
use platrium::explorer::{self, Contents, Explorer, Looked};
use platrium::kept;
use platrium_sync::{Entry, Staged, Unsent, Version};
use tokio::sync::Notify;
use tokio::task::AbortHandle;

use crate::agent::Files;

/// How often to look whether something is new, and to try again what didn't work.
const LOOK: Duration = Duration::from_secs(1);
const RETRY: u32 = 20;
/// Programs save in several steps, and only the result counts.
const SETTLE: Duration = Duration::from_secs(2);

struct Source {
    files: Arc<Files>,
    /// The key of the account.
    account: String,
}

impl Theirs for Source {
    fn epoch(&self) -> platrium_sync::Result<i64> {
        self.files.sync.epoch()
    }

    fn knows(&self, id: &str) -> bool {
        self.files.sync.knows(id)
    }

    fn stage(&self, from: &mut fs::File) -> platrium_sync::Result<Staged> {
        self.files.sync.stage(from)
    }

    fn add(&self, folder: &str, name: &str, content: Option<Staged>) -> platrium_sync::Result<Entry> {
        self.files.sync.add(folder, name, content)
    }

    fn save(&self, id: &str, base: Option<&str>, content: Staged) -> platrium_sync::Result<()> {
        self.files.sync.save(id, base, content)
    }

    fn arrange(&self, id: &str, folder: &str, name: Option<&str>) -> platrium_sync::Result<()> {
        self.files.sync.arrange(id, folder, name)
    }

    fn delete_all(&self, id: &str) -> platrium_sync::Result<()> {
        self.files.sync.delete_all(id)
    }
}

impl Contents for Source {
    fn children<'a>(&'a self, folder: Option<&'a str>) -> BoxFuture<'a, platrium_sync::Result<Vec<Entry>>> {
        self.files.sync.children_of(folder).boxed()
    }

    fn version(&self, id: &str, version: &str, size: u64) -> Version {
        self.files.sync.version(id, version, size)
    }

    fn above<'a>(&'a self, id: &'a str) -> BoxFuture<'a, platrium_sync::Result<Vec<String>>> {
        self.files.sync.above(id).boxed()
    }

    fn kept(&self) -> Result<Vec<String>> {
        kept::read(&self.account)
    }

    fn set_kept(&self, ids: &[String]) -> Result<()> {
        kept::write(&self.account, ids)
    }

    fn say_refused(&self, refused: Vec<Unsent>) {
        self.files.say_refused(refused);
    }

    fn say_missing(&self, files: usize, problem: Option<String>) {
        self.files.say_missing(files, problem);
    }
}

pub struct Explorers {
    mount: PathBuf,
    /// By the key of the account.
    running: HashMap<String, Running>,
    /// Why others can't be shown. That is only said once.
    failed: HashMap<String, String>,
}

struct Running {
    folder: String,
    files: Arc<Files>,
    explorer: Arc<Explorer>,
    following: AbortHandle,
}

/// What is on the disk, among what else we know about the account.
fn record(account: &Path) -> PathBuf {
    account.join("explorer.json")
}

/// Where it is on the disk. Windows has to be told also if the agent didn't run when somebody signed out.
fn place(account: &Path) -> PathBuf {
    account.join("folder.json")
}

async fn follow(account: String, files: Arc<Files>, explorer: Arc<Explorer>, is_new: Arc<Notify>) {
    let (mut done, mut said) = (None, Vec::<String>::new());
    let mut waited = 0;
    loop {
        // Windows doesn't say when somebody looks at a folder that is on the disk.
        files.touch();
        let looked = explorer.look(SETTLE).await.unwrap_or_else(|e| {
            eprintln!("What was changed in Explorer can't be read: {e:#}");
            Looked::Busy
        });
        let refreshed = Some((files.refreshed(), files.sync.clock(), kept::read(&account).unwrap_or_default()));
        waited += 1;
        // Not while somebody moves things around.
        if looked == Looked::Busy {
            tokio::time::sleep(LOOK).await;
            continue;
        }
        if refreshed != done || looked == Looked::Taken || !said.is_empty() && waited >= RETRY {
            waited = 0;
            let problems = explorer.refresh().await.unwrap_or_else(|e| vec![format!("{e:#}")]);
            // Once, and not every time.
            for problem in problems.iter().filter(|p| !said.contains(p)) {
                eprintln!("{problem}");
            }
            (done, said) = (refreshed, problems);
            is_new.notify_one();
        }
        tokio::time::sleep(LOOK).await;
    }
}

/// Has everything here that the user wants to have here.
async fn fetch_kept(explorer: Arc<Explorer>, is_new: Arc<Notify>) {
    loop {
        is_new.notified().await;
        while explorer.fetch_kept().await.is_err() {
            // The window shows why.
            tokio::time::sleep(LOOK * RETRY).await;
        }
    }
}

impl Explorers {
    pub fn new(mount: &Path) -> Self {
        Self { mount: mount.into(), running: HashMap::new(), failed: HashMap::new() }
    }

    /// Shows these accounts, and no others.
    pub async fn update(&mut self, shown: &[(String, Arc<Files>)], keys: &[String], state: &Path) {
        let is_same = |key: &String, running: &Running| {
            keys.iter().zip(shown).any(|(k, (folder, files))| k == key && *folder == running.folder && Arc::ptr_eq(files, &running.files))
        };
        let over: Vec<_> = self.running.iter().filter(|(key, running)| !is_same(key, running)).map(|(key, _)| key.clone()).collect();
        for key in over {
            let running = self.running.remove(&key).expect("it was found there");
            running.explorer.stop().await;
            running.following.abort();
        }
        for (key, (folder, files)) in keys.iter().zip(shown) {
            if self.running.contains_key(key) {
                continue;
            }
            match self.start(&state.join(key), folder, files) {
                Ok(running) => {
                    self.running.insert(key.clone(), running);
                    self.failed.remove(key);
                }
                Err(e) => {
                    let why = format!("{folder} can't be shown: {e:#}");
                    if self.failed.get(key) != Some(&why) {
                        eprintln!("{why}");
                        self.failed.insert(key.clone(), why);
                    }
                }
            }
        }
    }

    fn start(&self, account: &Path, folder: &str, files: &Arc<Files>) -> Result<Running> {
        let root = self.mount.join(folder);
        // It was somewhere else the last time. If we can't tell, it is most likely the same.
        if saved_place(account).ok().flatten().is_some_and(|before| before != root) {
            remove(account)?;
        }
        fs::write(place(account), serde_json::to_vec(&root)?)?;
        let key = key_of(account);
        let source = Arc::new(Source { files: files.clone(), account: key.clone() });
        let explorer = Arc::new(Explorer::start(&root, &record(account), source, &key, &format!("Platrium - {folder}"))?);
        let following = {
            let is_new = Arc::new(Notify::new());
            let follow = follow(key, files.clone(), explorer.clone(), is_new.clone());
            let fetch = fetch_kept(explorer.clone(), is_new);
            tokio::spawn(async move { tokio::join!(follow, fetch) }).abort_handle()
        };
        Ok(Running { folder: folder.into(), files: files.clone(), explorer, following })
    }
}

/// The folder with what we know about an account is called like its key.
fn key_of(account: &Path) -> String {
    account.file_name().unwrap_or_default().to_string_lossy().into_owned()
}

fn saved_place(account: &Path) -> Result<Option<PathBuf>> {
    match fs::read(place(account)) {
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(None),
        place => Ok(Some(serde_json::from_slice(&place?)?)),
    }
}

/// Takes the files of an account off the disk, which has this folder with what we know about it.
pub fn remove(account: &Path) -> Result<()> {
    if let Some(root) = saved_place(account)? {
        explorer::remove(&root, &record(account), &key_of(account))?;
        for file in [record(account), place(account)] {
            match fs::remove_file(file) {
                Err(e) if e.kind() == ErrorKind::NotFound => {}
                removed => removed?,
            }
        }
    }
    Ok(())
}
