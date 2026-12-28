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
use platrium::explorer::{self, Contents, Explorer};
use platrium_sync::{Entry, Version};
use tokio::task::AbortHandle;

use crate::agent::Files;

/// How often to look whether something is new, and to try again what didn't work.
const LOOK: Duration = Duration::from_secs(1);
const RETRY: u32 = 20;

impl Contents for Files {
    fn children<'a>(&'a self, folder: Option<&'a str>) -> BoxFuture<'a, platrium_sync::Result<Vec<Entry>>> {
        self.sync.children_of(folder).boxed()
    }

    fn version(&self, id: &str, version: &str, size: u64) -> Version {
        self.sync.version(id, version, size)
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

async fn follow(files: Arc<Files>, explorer: Arc<Explorer>) {
    let (mut done, mut said) = (None, Vec::<String>::new());
    let mut waited = 0;
    loop {
        // Windows doesn't say when somebody looks at a folder that is on the disk.
        files.touch();
        let refreshed = Some(files.refreshed());
        waited += 1;
        if refreshed != done || !said.is_empty() && waited >= RETRY {
            waited = 0;
            let problems = explorer.refresh().await.unwrap_or_else(|e| vec![format!("{e:#}")]);
            // Once, and not every time.
            for problem in problems.iter().filter(|p| !said.contains(p)) {
                eprintln!("{problem}");
            }
            (done, said) = (refreshed, problems);
        }
        tokio::time::sleep(LOOK).await;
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
        // It was somewhere else the last time.
        if saved_place(account)?.is_some_and(|before| before != root) {
            remove(account)?;
        }
        fs::write(place(account), serde_json::to_vec(&root)?)?;
        let explorer = Arc::new(Explorer::start(&root, &record(account), files.clone())?);
        let following = tokio::spawn(follow(files.clone(), explorer.clone())).abort_handle();
        Ok(Running { folder: folder.into(), files: files.clone(), explorer, following })
    }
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
        explorer::remove(&root, &record(account))?;
        for file in [record(account), place(account)] {
            match fs::remove_file(file) {
                Err(e) if e.kind() == ErrorKind::NotFound => {}
                removed => removed?,
            }
        }
    }
    Ok(())
}
