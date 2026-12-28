//! Shows the files of an account in a folder. They can only be read.

use std::collections::{BTreeSet, HashSet};
use std::ffi::c_void;
use std::fs;
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use anyhow::{Context, Result, anyhow};
use futures::future::BoxFuture;
use futures::{StreamExt, stream};
use platrium_sync::{Entry, Error, Version};
use tokio::runtime::Handle;
use windows::Win32::Foundation::{
    NTSTATUS, STATUS_CLOUD_FILE_ACCESS_DENIED, STATUS_CLOUD_FILE_NETWORK_UNAVAILABLE, STATUS_CLOUD_FILE_UNSUCCESSFUL, STATUS_SUCCESS,
};
use windows::Win32::Storage::CloudFilters::*;

use super::cloud::{self, Callback, Identity, Question, Root, Wish};
use super::shown::{Disk, Shown, TOP, items_in};
use super::watch::Watch;

/// How much is handed to Windows at once. Everything but the end of a file has to be a multiple of 4 KB.
const PART: u64 = 1024 * 1024;

/// Where the files come from.
pub trait Contents: Send + Sync {
    /// What is in a folder, or the drives.
    fn children<'a>(&'a self, folder: Option<&'a str>) -> BoxFuture<'a, platrium_sync::Result<Vec<Entry>>>;
    fn version(&self, id: &str, version: &str, size: u64) -> Version;
    /// The folders that an item is in, from the drive on.
    fn above<'a>(&'a self, id: &'a str) -> BoxFuture<'a, platrium_sync::Result<Vec<String>>>;
    /// What the user wants to have on this computer always, by ID.
    fn kept(&self) -> Result<Vec<String>>;
    fn set_kept(&self, ids: &[String]) -> Result<()>;
    /// Hears how many files of those are still missing, and why.
    fn say_missing(&self, files: usize, problem: Option<String>);
}

/// Files that are fetched at once.
const AT_ONCE: usize = 4;

pub struct Explorer {
    inner: Arc<Inner>,
    /// Nothing once it stopped.
    watch: Mutex<Option<Watch>>,
    /// Files whose contents the user doesn't need here, while somebody still has them open.
    freeing: Mutex<BTreeSet<String>>,
    /// Nobody looked yet at what is on the disk.
    is_new: AtomicBool,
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
    /// `account` tells it apart from others, and `name` is what Explorer shows.
    pub fn start(root: &Path, record: &Path, contents: Arc<dyn Contents>, account: &str, name: &str) -> Result<Self> {
        fs::create_dir_all(root)?;
        let registered = cloud::register(root, account, name).or_else(|_| {
            // An earlier version of us did it in another way.
            remove(root, record, account).map_err(|_| windows::core::Error::empty())?;
            let _ = fs::remove_file(record);
            fs::create_dir_all(root)?;
            cloud::register(root, account, name)
        });
        if let Err(e) = registered {
            eprintln!("Explorer can't show the status of files: {e}");
            cloud::register_plain(root).with_context(|| format!("Windows doesn't let us show files in {}", root.display()))?;
        }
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
        let callbacks: [(_, Callback); 4] = [
            (CF_CALLBACK_TYPE_FETCH_DATA, fetch),
            (CF_CALLBACK_TYPE_FETCH_PLACEHOLDERS, list),
            (CF_CALLBACK_TYPE_NOTIFY_RENAME, rename),
            (CF_CALLBACK_TYPE_NOTIFY_DELETE, delete),
        ];
        let connection = cloud::connect(root, &callbacks, Arc::as_ptr(&inner) as *const c_void).context("Windows doesn't connect to us")?;
        let explorer = Self { inner, watch: Mutex::default(), freeing: Mutex::default(), is_new: AtomicBool::new(true), connection: Mutex::new(Some(connection)) };
        *explorer.watch.lock().expect("watch lock") = Some(Watch::start(root)?);
        Ok(explorer)
    }

    /// Does what the user chose in Explorer since the last time. Returns whether there was something.
    pub async fn look(&self) -> Result<bool> {
        let mut all = self.is_new.swap(false, Ordering::Relaxed);
        let mut paths = HashSet::new();
        if let Some(watch) = &mut *self.watch.lock().expect("watch lock") {
            while let Ok(changes) = watch.changes.try_recv() {
                match changes {
                    Some(changes) => paths.extend(changes),
                    None => all = true,
                }
            }
        }
        let freeing = std::mem::take(&mut *self.freeing.lock().expect("freeing lock"));
        if !all && paths.is_empty() && freeing.is_empty() {
            return Ok(false);
        }
        let mut shown = self.inner.shown.clone().lock_owned().await;
        let inner = self.inner.clone();
        let (left, changed) = tokio::task::spawn_blocking(move || inner.follow_wishes(&mut shown, all, &paths, freeing)).await??;
        *self.freeing.lock().expect("freeing lock") = left;
        Ok(changed)
    }

    /// Fetches what is missing of the files that are always kept here.
    pub async fn fetch_kept(&self) -> Result<()> {
        let inner = &self.inner;
        let kept = inner.contents.kept()?;
        let files: Vec<PathBuf> = {
            let shown = inner.shown.lock().await;
            shown.kept(&kept).iter().filter(|id| !shown.items[*id].is_folder).filter_map(|id| shown.path(id)).collect()
        };
        let root = Root(inner.root.clone());
        let look = root.clone();
        let missing: Vec<_> = tokio::task::spawn_blocking(move || files.into_iter().filter(|path| look.is_here(path).is_ok_and(|here| !here)).collect()).await?;
        let mut left = missing.len();
        inner.contents.say_missing(left, None);
        let fetch = |path: PathBuf| {
            let root = root.clone();
            tokio::task::spawn_blocking(move || match root.fetch(&path) {
                Err(e) if e.kind() != ErrorKind::NotFound => Err(format!("{}: {e}", path.display())),
                _ => Ok(()),
            })
        };
        let mut problem = None;
        let mut fetching = stream::iter(missing).map(fetch).buffer_unordered(AT_ONCE);
        while let Some(done) = fetching.next().await {
            match done? {
                Ok(()) => left -= 1,
                Err(e) => problem = Some(e),
            }
            inner.contents.say_missing(left, problem.clone());
        }
        problem.map_or(Ok(()), |problem| Err(anyhow!(problem)))
    }

    /// Brings the disk up to date with what is known. Returns what has to wait.
    pub async fn refresh(&self) -> Result<Vec<String>> {
        let mut shown = self.inner.shown.clone().lock_owned().await;
        let kept = self.inner.contents.kept()?;
        // What is kept has to be on the disk, also if nobody looked there yet.
        let mut on_the_way = HashSet::new();
        for id in kept.iter().filter(|id| !shown.items.contains_key(*id)) {
            match self.inner.contents.above(id).await {
                Err(Error::Gone) => {}
                above => on_the_way.extend(above?),
            }
        }
        let (mut wanted, mut listed) = (Vec::new(), Vec::new());
        let mut folders = vec![(TOP.to_string(), false)];
        while let Some((folder, is_kept)) = folders.pop() {
            let entries = match self.inner.contents.children(Some(folder.as_str()).filter(|id| *id != TOP)).await {
                // It went away meanwhile, and the next time it isn't in its folder any more.
                Err(Error::Gone) => continue,
                // Nothing is deleted only because we don't know.
                entries => entries?,
            };
            let items = items_in(&folder, entries);
            for (id, _) in items.iter().filter(|(_, item)| item.is_folder) {
                let is_kept = is_kept || kept.contains(id);
                if is_kept || shown.open.contains(id) || on_the_way.contains(id) {
                    folders.push((id.clone(), is_kept));
                }
            }
            wanted.extend(items);
            listed.push(folder);
        }
        if self.inner.is_over.load(Ordering::Relaxed) {
            return Ok(Vec::new());
        }
        let inner = self.inner.clone();
        tokio::task::spawn_blocking(move || {
            let before = shown.clone();
            let root = Root(inner.root.clone());
            let mut problems = shown.apply(&wanted, &root);
            for folder in listed {
                if !shown.open.contains(&folder)
                    && let Some(path) = shown.path(&folder)
                {
                    match root.set_listed(&path) {
                        Ok(()) => drop(shown.open.insert(folder)),
                        Err(e) => problems.push(format!("{} can't be opened: {e}", path.display())),
                    }
                }
            }
            // Windows changes the wish for what moves to another folder.
            for id in before.items.keys() {
                match shown.path(id) {
                    Some(path) if Some(&path) == before.path(id).as_ref() => {}
                    Some(path) if root.wish(&path).is_ok_and(|wish| wish == Wish::Keep) => drop(shown.pinned.insert(id.clone())),
                    _ => drop(shown.pinned.remove(id)),
                }
            }
            let kept = shown.kept(&kept);
            for id in kept.symmetric_difference(&shown.pinned.clone()) {
                let Some(path) = shown.path(id) else { continue };
                let keep = kept.contains(id);
                match root.set_kept(&path, keep) {
                    Ok(()) if keep => drop(shown.pinned.insert(id.clone())),
                    Ok(()) => drop(shown.pinned.remove(id)),
                    Err(e) => problems.push(format!("{} can't be marked: {e}", path.display())),
                }
            }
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
        drop(self.watch.lock().expect("watch lock").take());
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
pub fn remove(root: &Path, record: &Path, account: &str) -> Result<()> {
    let mut shown = Shown::read(record)?;
    let disk = Root(root.into());
    let top: Vec<_> = shown.items.iter().filter(|(_, item)| item.parent == TOP).map(|(id, _)| id.clone()).collect();
    for id in top {
        if let Err(e) = shown.remove(&id, &disk) {
            eprintln!("Something in {} can't be deleted: {e}", root.display());
        }
    }
    if root.exists() {
        cloud::unregister(root, account);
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
    /// Compares what Windows has noted with what we know. Returns the files that somebody has open
    /// and that have to go later, and whether other files are to be kept now.
    fn follow_wishes(&self, shown: &mut Shown, all: bool, paths: &HashSet<PathBuf>, freeing: BTreeSet<String>) -> Result<(BTreeSet<String>, bool)> {
        let root = Root(self.root.clone());
        let lower = |path: &Path| path.to_string_lossy().to_lowercase();
        let paths: HashSet<String> = paths.iter().map(|path| lower(path)).collect();
        let before = self.contents.kept()?;
        let (mut kept, mut left) = (before.clone(), BTreeSet::new());
        let was_pinned = shown.pinned.clone();
        for id in shown.items.keys().cloned().collect::<Vec<_>>() {
            let Some(path) = shown.path(&id) else { continue };
            if !all && !freeing.contains(&id) && !paths.contains(&lower(&path)) {
                continue;
            }
            let Ok(wish) = root.wish(&path) else { continue };
            match wish {
                Wish::Keep if shown.pinned.insert(id.clone()) => shown.set_kept(&mut kept, &id, true),
                Wish::Keep => {}
                Wish::Free => {
                    shown.pinned.remove(&id);
                    shown.set_kept(&mut kept, &id, false);
                    let is_free = shown.items[&id].is_folder || root.free(&path).is_ok();
                    // So that we hear of it when the user wants it again.
                    if !is_free || root.set_kept(&path, false).is_err() {
                        left.insert(id);
                    }
                }
                Wish::Nothing if shown.pinned.remove(&id) => shown.set_kept(&mut kept, &id, false),
                Wish::Nothing => {}
            }
        }
        if kept != before {
            self.contents.set_kept(&kept)?;
        }
        if shown.pinned != was_pinned {
            shown.write(&self.record)?;
        }
        Ok((left, kept != before))
    }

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
                let is_there = |id: &str| shown.path(id).is_some_and(|path| root.is_ours(&path, id));
                let items: Vec<_> = items.iter().filter(|(id, _)| !is_there(id)).map(|(id, item)| (id.as_str(), item)).collect();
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
        Some(_) => question.fail_items(STATUS_CLOUD_FILE_UNSUCCESSFUL),
        // The folder of the account, where we put the drives without being asked, or one that the user made.
        None => drop(question.send_items(&[])),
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
