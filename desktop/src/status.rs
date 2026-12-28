//! What the agent is doing, in a file that other programs of the user can read.

use std::fs::{self, File, TryLockError};
use std::io::Write;
use std::path::PathBuf;
use std::time::Duration;

use anyhow::Result;
use platrium_sync::Unsent;
use serde::{Deserialize, Serialize};

use crate::accounts::state_folder;

#[derive(Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct Status {
    /// The folder with the files of all accounts.
    pub mount: PathBuf,
    pub accounts: Vec<AccountStatus>,
}

#[derive(Clone, PartialEq, Serialize, Deserialize)]
pub struct AccountStatus {
    pub key: String,
    /// The name of its folder.
    pub folder: String,
    pub problem: Option<Problem>,
    /// How many changes the server doesn't have yet.
    pub waiting: usize,
    /// Some of them. Those that the server refused come first.
    pub unsent: Vec<Unsent>,
    /// How many files are still to be downloaded, of those that the user wants to have here.
    pub missing: usize,
    /// Why they can't be.
    pub missing_because: Option<String>,
}

#[derive(Clone, Copy, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "kebab-case")]
pub enum Problem {
    SignedOut,
    Unreachable,
}

/// What only one agent at a time can have, as long as it keeps the file.
pub fn lock() -> Result<Option<File>> {
    let lock = File::create(state_folder()?.join("lock"))?;
    // `read` takes it for a moment, so one try is not enough.
    for _ in 0..5 {
        match lock.try_lock() {
            Err(TryLockError::WouldBlock) => std::thread::sleep(Duration::from_millis(50)),
            locked => return locked.map(|()| Some(lock)).map_err(Into::into),
        }
    }
    Ok(None)
}

pub fn write(status: &Status) -> Result<()> {
    let folder = state_folder()?;
    let mut new = tempfile::NamedTempFile::new_in(&folder)?;
    new.write_all(&serde_json::to_vec(status)?)?;
    new.persist(folder.join("status.json"))?;
    Ok(())
}

/// Nothing if the agent isn't running.
pub fn read() -> Option<Status> {
    let folder = state_folder().ok()?;
    let is_running = matches!(File::open(folder.join("lock")).ok()?.try_lock_shared(), Err(TryLockError::WouldBlock));
    is_running.then(|| serde_json::from_slice(&fs::read(folder.join("status.json")).ok()?).ok())?
}
