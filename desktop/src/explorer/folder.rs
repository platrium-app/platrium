//! Shows the files of an account in a folder. They can only be read.

use std::ffi::c_void;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use anyhow::{Context, Result};
use futures::future::BoxFuture;
use platrium_sync::{Entry, Error, Version};
use tokio::runtime::Handle;
use windows::Win32::Foundation::{
    NTSTATUS, STATUS_CLOUD_FILE_ACCESS_DENIED, STATUS_CLOUD_FILE_NETWORK_UNAVAILABLE, STATUS_CLOUD_FILE_UNSUCCESSFUL, STATUS_SUCCESS,
};
use windows::Win32::Storage::CloudFilters::*;

use super::cloud::{self, Callback, Identity, Question, Root};
use super::shown::{Shown, TOP, items_in};

/// How much is handed to Windows at once. Everything but the end of a file has to be a multiple of 4 KB.
const PART: u64 = 1024 * 1024;

/// Where the files come from.
pub trait Contents: Send + Sync {
    /// What is in a folder, or the drives.
    fn children<'a>(&'a self, folder: Option<&'a str>) -> BoxFuture<'a, platrium_sync::Result<Vec<Entry>>>;
    fn version(&self, id: &str, version: &str, size: u64) -> Version;
}

pub struct Explorer {
    inner: Arc<Inner>,
    /// Nothing once it stopped.
    connection: Mutex<Option<CF_CONNECTION_KEY>>,
}

struct Inner {
    root: PathBuf,
    /// The file that says what is on the disk.
    record: PathBuf,
    contents: Arc<dyn Contents>,
    shown: Arc<tokio::sync::Mutex<Shown>>,
    runtime: Handle,
    is_over: AtomicBool,
}

impl Explorer {
    /// Has to be called where Tokio runs. The folders that were opened before are there at once.
    pub fn start(root: &Path, record: &Path, contents: Arc<dyn Contents>) -> Result<Self> {
        fs::create_dir_all(root)?;
        let mut shown = Shown::read(record)?;
        // We always say what the drives are, and don't wait until Windows asks.
        shown.open.insert(TOP.into());
        let inner = Arc::new(Inner {
            root: root.into(),
            record: record.into(),
            contents,
            shown: Arc::new(shown.into()),
            runtime: Handle::current(),
            is_over: AtomicBool::new(false),
        });
        cloud::register(root).with_context(|| format!("Windows doesn't let us show files in {}", root.display()))?;
        let callbacks: [(_, Callback); 4] = [
            (CF_CALLBACK_TYPE_FETCH_DATA, fetch),
            (CF_CALLBACK_TYPE_FETCH_PLACEHOLDERS, list),
            (CF_CALLBACK_TYPE_NOTIFY_RENAME, rename),
            (CF_CALLBACK_TYPE_NOTIFY_DELETE, delete),
        ];
        let connection = cloud::connect(root, &callbacks, Arc::as_ptr(&inner) as *const c_void).context("Windows doesn't connect to us")?;
        Ok(Self { inner, connection: Mutex::new(Some(connection)) })
    }

    /// Brings the disk up to date with what is known. Returns what has to wait.
    pub async fn refresh(&self) -> Result<Vec<String>> {
        let mut shown = self.inner.shown.clone().lock_owned().await;
        let mut wanted = Vec::new();
        let mut folders = vec![TOP.to_string()];
        while let Some(folder) = folders.pop() {
            let entries = match self.inner.contents.children(Some(folder.as_str()).filter(|id| *id != TOP)).await {
                // It went away meanwhile, and the next time it isn't in its folder any more.
                Err(Error::Gone) => continue,
                // Nothing is deleted only because we don't know.
                entries => entries?,
            };
            let items = items_in(&folder, entries);
            folders.extend(items.iter().map(|(id, _)| id).filter(|id| shown.open.contains(*id)).cloned());
            wanted.extend(items);
        }
        if self.inner.is_over.load(Ordering::Relaxed) {
            return Ok(Vec::new());
        }
        let inner = self.inner.clone();
        tokio::task::spawn_blocking(move || {
            let before = shown.clone();
            let problems = shown.apply(&wanted, &Root(inner.root.clone()));
            if *shown != before {
                shown.write(&inner.record)?;
            }
            Ok(problems)
        })
        .await?
    }

    /// Lets go of the folder. What is in it stays.
    pub async fn stop(&self) {
        self.inner.is_over.store(true, Ordering::Relaxed);
        // So that nobody is changing something.
        let _shown = self.inner.shown.lock().await;
        self.disconnect();
    }

    fn disconnect(&self) {
        if let Some(connection) = self.connection.lock().expect("connection lock").take() {
            cloud::disconnect(connection);
        }
    }
}

impl Drop for Explorer {
    fn drop(&mut self) {
        // Before `inner` goes, which the callbacks use.
        self.disconnect();
    }
}

/// Takes the files of somebody who signed out off the disk. What the user put there stays.
pub fn remove(root: &Path, record: &Path) -> Result<()> {
    let mut shown = Shown::read(record)?;
    let disk = Root(root.into());
    let top: Vec<_> = shown.items.iter().filter(|(_, item)| item.parent == TOP).map(|(id, _)| id.clone()).collect();
    for id in top {
        if let Err(e) = shown.remove(&id, &disk) {
            eprintln!("Something in {} can't be deleted: {e}", root.display());
        }
    }
    if root.exists() {
        let _ = cloud::unregister(root);
        // Only if it is empty.
        let _ = fs::remove_dir(root);
    }
    Ok(())
}

fn status(e: &Error) -> NTSTATUS {
    match e {
        Error::SignedOut | Error::Refused(_) => STATUS_CLOUD_FILE_ACCESS_DENIED,
        Error::Failed(_) => STATUS_CLOUD_FILE_NETWORK_UNAVAILABLE,
        _ => STATUS_CLOUD_FILE_UNSUCCESSFUL,
    }
}

impl Inner {
    async fn fetch(&self, question: Question, of: Identity, size: u64, start: u64, end: u64) {
        let Some(version) = of.version else { return question.fail_content(start, end - start, STATUS_CLOUD_FILE_UNSUCCESSFUL) };
        let read = self.contents.version(&of.id, &version, size);
        let mut at = start;
        while at < end {
            let content = match read(at, PART.min(end - at) as usize).await {
                Ok(content) if !content.is_empty() => content,
                failed => {
                    let why = failed.err().unwrap_or(Error::Gone);
                    eprintln!("A file can't be downloaded: {why}");
                    return question.fail_content(at, end - at, status(&why));
                }
            };
            // Who asked may have given up.
            if question.send(at, &content).is_err() {
                return;
            }
            at += content.len() as u64;
        }
    }

    async fn list(&self, question: Question, folder: Identity) {
        let entries = match self.contents.children(Some(&folder.id)).await {
            Ok(entries) => entries,
            Err(e) => {
                eprintln!("A folder can't be listed: {e}");
                return question.fail_items(status(&e));
            }
        };
        let mut shown = self.shown.clone().lock_owned().await;
        if self.is_over.load(Ordering::Relaxed) {
            return question.fail_items(STATUS_CLOUD_FILE_UNSUCCESSFUL);
        }
        let (root, record) = (Root(self.root.clone()), self.record.clone());
        let done = tokio::task::spawn_blocking(move || -> Result<()> {
            let items = items_in(&folder.id, entries);
            let before = shown.clone();
            for (id, item) in &items {
                // It was moved here from a folder that is on the disk.
                if shown.items.get(id).is_some_and(|old| old.parent != folder.id) {
                    shown.remove(id, &root)?;
                }
                shown.items.insert(id.clone(), item.clone());
            }
            shown.open.insert(folder.id.clone());
            // Before Windows has it, because it doesn't ask twice.
            let sent = shown.write(&record).map_err(anyhow::Error::from).and_then(|()| {
                let items: Vec<_> = items.iter().map(|(id, item)| (id.as_str(), item)).collect();
                Ok(question.send_items(&items)?)
            });
            if sent.is_err() {
                *shown = before;
                shown.write(&record)?;
            }
            sent
        });
        if let Err(e) = done.await.map_err(anyhow::Error::from).flatten() {
            eprintln!("A folder can't be shown: {e:#}");
            question.fail_items(STATUS_CLOUD_FILE_UNSUCCESSFUL);
        }
    }
}

/// # Safety
/// `info` has to be from Windows, for a connection of ours.
unsafe fn inner(info: &CF_CALLBACK_INFO) -> Arc<Inner> {
    let inner = info.CallbackContext as *const Inner;
    // The callback only borrows it, and a task needs one of its own.
    unsafe {
        Arc::increment_strong_count(inner);
        Arc::from_raw(inner)
    }
}

/// # Safety
/// `info` has to be from Windows.
unsafe fn is_from_us(info: &CF_CALLBACK_INFO) -> bool {
    unsafe { info.ProcessInfo.as_ref() }.is_some_and(|process| process.ProcessId == std::process::id())
}

unsafe extern "system" fn fetch(info: *const CF_CALLBACK_INFO, parameters: *const CF_CALLBACK_PARAMETERS) {
    let (info, asked) = unsafe { (&*info, (*parameters).Anonymous.FetchData) };
    let (inner, question, size) = unsafe { (inner(info), Question::new(info), info.FileSize as u64) };
    let start = asked.RequiredFileOffset as u64;
    let end = size.min(start + asked.RequiredLength as u64);
    match unsafe { Identity::of(info) } {
        Some(of) => {
            inner.runtime.clone().spawn(async move { inner.fetch(question, of, size, start, end).await });
        }
        None => question.fail_content(start, end - start, STATUS_CLOUD_FILE_UNSUCCESSFUL),
    }
}

unsafe extern "system" fn list(info: *const CF_CALLBACK_INFO, _: *const CF_CALLBACK_PARAMETERS) {
    let info = unsafe { &*info };
    let (inner, question) = unsafe { (inner(info), Question::new(info)) };
    match unsafe { Identity::of(info) } {
        // We only look into a folder while we change it, and then `list` would wait for us.
        Some(folder) if !unsafe { is_from_us(info) } => {
            inner.runtime.clone().spawn(async move { inner.list(question, folder).await });
        }
        _ => question.fail_items(STATUS_CLOUD_FILE_UNSUCCESSFUL),
    }
}

/// What is on the server can't be changed here. Everything else in the folder belongs to the user.
unsafe fn may_change(info: &CF_CALLBACK_INFO) -> NTSTATUS {
    if unsafe { is_from_us(info) || Identity::of(info).is_none() } { STATUS_SUCCESS } else { STATUS_CLOUD_FILE_ACCESS_DENIED }
}

unsafe extern "system" fn rename(info: *const CF_CALLBACK_INFO, _: *const CF_CALLBACK_PARAMETERS) {
    let info = unsafe { &*info };
    Question::new(info).allow_rename(unsafe { may_change(info) });
}

unsafe extern "system" fn delete(info: *const CF_CALLBACK_INFO, _: *const CF_CALLBACK_PARAMETERS) {
    let info = unsafe { &*info };
    Question::new(info).allow_delete(unsafe { may_change(info) });
}
