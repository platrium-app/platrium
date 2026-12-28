//! Keeps what is known about an account up to date with the server's change feed.
//!
//! It follows the folders that were opened here. A drive that nobody opened costs nothing but its
//! line in the list of drives.
//!
//! Several requests run at once, and of two answers about an item that overlapped nobody can tell
//! which is newer. So the engine notes when it learned something about an item. An answer to a
//! question that was asked before that is thrown away, and the item is looked up again.

use std::collections::{HashMap, HashSet};
use std::path::PathBuf;
use std::sync::{Arc, Mutex, MutexGuard};
use std::time::Duration;

use futures::future::BoxFuture;
use futures::{FutureExt, StreamExt, TryStreamExt, stream};
use tokio::sync::Notify;

use super::cache::Cache;
use super::files::OpenFile;
use super::names::composed;
use super::sending::Touched;
use super::server::{Change, Item, Server};
use super::store::{Entry, Listed, Store, Unsent};
use super::{Error, Result};

/// Folders listed at once when a big one has to be listed again.
const AT_ONCE: usize = 6;

/// Where an account's files are on this computer.
pub struct Folders {
    /// What is known, and contents that the server doesn't have yet.
    pub state: PathBuf,
    /// Contents that can be downloaded again.
    pub cache: PathBuf,
    /// Contents that can't be saved on the server any more. The user looks here.
    pub rescue: PathBuf,
}

/// How long to wait before something is sent.
#[derive(Clone, Copy)]
pub struct Timing {
    /// After the last change to an item. Programs save in several steps, and only the result counts.
    pub settle: Duration,
    /// The same for a file that a program still has open.
    pub settle_open: Duration,
    /// After it failed.
    pub retry: Duration,
    /// After the server refused.
    pub retry_refused: Duration,
}

impl Default for Timing {
    fn default() -> Self {
        let seconds = Duration::from_secs;
        Self { settle: seconds(2), settle_open: seconds(30), retry: seconds(30), retry_refused: seconds(600) }
    }
}

pub struct Sync<S: Server> {
    pub(crate) server: Arc<S>,
    pub(crate) cache: Arc<Cache>,
    pub(crate) timing: Timing,
    state: Mutex<State<S>>,
    /// Only one at a time reads the feed.
    reading: tokio::sync::Mutex<()>,
    /// Told when something was changed here.
    pub(crate) changed: Notify,
}

pub(crate) struct State<S: Server> {
    pub store: Store,
    /// Goes up by one whenever something is learned about an item.
    pub clock: u64,
    learned: HashMap<String, u64>,
    /// How many are asking the server. `learned` is only needed meanwhile.
    asking: usize,
    /// By their number.
    pub open: HashMap<u64, OpenFile<S>>,
    /// What was changed here since the start, by the item's key.
    pub touched: HashMap<i64, Touched>,
}

impl<S: Server> State<S> {
    fn put(&mut self, item: &Item, drive: &str) -> Result<()> {
        self.learn(&item.id);
        self.store.together(|| self.store.put(item, drive))
    }

    fn remove(&mut self, id: &str) -> Result<()> {
        self.learn(id);
        self.store.together(|| self.store.remove(id))
    }

    pub fn learn(&mut self, id: &str) {
        self.clock += 1;
        self.learned.insert(id.into(), self.clock);
    }

    pub fn learned_since(&self, id: &str, began: u64) -> bool {
        self.learned.get(id).is_some_and(|at| *at > began)
    }
}

/// Around everything that asks the server and uses the answer.
pub(crate) struct Asking<'a, S: Server>(&'a Sync<S>);

impl<S: Server> Drop for Asking<'_, S> {
    fn drop(&mut self) {
        let mut state = self.0.state();
        state.asking -= 1;
        if state.asking == 0 {
            state.learned.clear();
        }
    }
}

impl<S: Server> Sync<S> {
    /// `cache_limit` is in bytes.
    pub fn open(server: Arc<S>, folders: &Folders, cache_limit: u64, timing: Timing) -> Result<Self> {
        let store = Store::open(&folders.state, &folders.rescue)?;
        let state = State { store, clock: 0, learned: HashMap::new(), asking: 0, open: HashMap::new(), touched: HashMap::new() };
        let cache = Arc::new(Cache::open(&folders.cache, cache_limit)?);
        Ok(Self { server, cache, timing, state: Mutex::new(state), reading: Default::default(), changed: Notify::new() })
    }

    pub(crate) fn state(&self) -> MutexGuard<'_, State<S>> {
        self.state.lock().expect("state lock")
    }

    pub(crate) fn asking(&self) -> Asking<'_, S> {
        self.state().asking += 1;
        Asking(self)
    }

    // For the system. Folders and files go by their number, and `None` is where the drives are.

    pub fn waiting(&self, limit: usize) -> Result<(usize, Vec<Unsent>)> {
        self.state().store.waiting(limit)
    }

    pub fn parent(&self, number: u64) -> Result<Option<u64>> {
        self.state().store.parent(number)
    }

    /// What is in a folder. Only the first time, the server is asked.
    pub async fn children(&self, folder: Option<u64>) -> Result<Vec<Entry>> {
        let id = self.listed(folder).await?;
        self.state().store.children(id.as_deref())
    }

    /// The folders that an item is in, from the drive on.
    pub async fn above(&self, id: &str) -> Result<Vec<String>> {
        if !self.state().store.is_known(id)? {
            let _asking = self.asking();
            self.look_up(id).await?;
        }
        let store = &self.state().store;
        let mut at = store.by_id(id)?.ok_or(Error::Gone)?.number;
        let mut above = Vec::new();
        while let Some(folder) = store.parent(at)? {
            above.push(store.entry(folder)?.id);
            at = folder;
        }
        above.reverse();
        Ok(above)
    }

    /// The same for a folder that is known by its ID.
    pub async fn children_of(&self, id: Option<&str>) -> Result<Vec<Entry>> {
        let number = match id {
            Some(id) => Some(self.state().store.by_id(id)?.ok_or(Error::Gone)?.number),
            None => None,
        };
        self.children(number).await
    }

    pub async fn child(&self, folder: Option<u64>, name: &str) -> Result<Entry> {
        let id = self.listed(folder).await?;
        self.state().store.child(id.as_deref(), &composed(name))?.ok_or(Error::Gone)
    }

    /// Makes sure that everything in a folder is known, and returns its ID.
    pub(crate) async fn listed(&self, folder: Option<u64>) -> Result<Option<String>> {
        let Some(number) = folder else {
            if self.state().store.children(None)?.is_empty() {
                self.refresh().await?;
            }
            return Ok(None);
        };
        let id = self.state().store.entry(number)?.id;
        let listed = self.state().store.listed(&id)?;
        if listed != Listed::Fully {
            // Without a token for the drive, changes from now on would be missed.
            let drive = self.state().store.drive_of(&id)?.ok_or(Error::Gone)?;
            let followed = self.state().store.token(&drive)?.is_some();
            if !followed {
                self.refresh().await?;
            }
            let _asking = self.asking();
            self.list(&id).await?;
        }
        Ok(Some(id))
    }

    /// Learns about everything that changed on the server. If it fails, the next time starts from
    /// the same place.
    pub async fn refresh(&self) -> Result<()> {
        // Whoever asks during a run needs one of their own, because the current one may have gone
        // past what they want to know.
        let _one = self.reading.lock().await;
        let _asking = self.asking();
        let began = self.state().clock;
        let drives = self.server.drives().await?;
        let mut gone: HashSet<String> = self.state().store.children(None)?.into_iter().map(|e| e.id).collect();
        for drive in drives {
            let id = drive.item.id.clone();
            gone.remove(&id);
            self.apply(drive.item, began).await?;
            let token = self.state().store.token(&id)?;
            match token {
                Some(token) if token == drive.token => {}
                Some(token) => self.read_changes(&id, token, drive.token).await?,
                // Nothing in it was listed yet, so there is nothing to catch up with.
                None => self.state().store.set_token(&id, &drive.token)?,
            }
        }
        // Drives don't move: one that isn't there any more is gone for this user.
        let mut state = self.state();
        for id in gone {
            if !state.learned_since(&id, began) {
                state.remove(&id)?;
            }
        }
        Ok(())
    }

    async fn read_changes(&self, drive: &str, mut token: String, latest: String) -> Result<()> {
        let mut changes: HashMap<String, (Change, u64)> = HashMap::new();
        let mut expired = false;
        loop {
            let began = self.state().clock;
            match self.server.changes(drive, &token).await {
                Ok(page) => {
                    // The last one about an item counts.
                    changes.extend(page.changes.into_iter().map(|c| (c.id.clone(), (c, began))));
                    token = page.next;
                    if !page.more {
                        break;
                    }
                }
                Err(Error::Expired) => {
                    // Look at everything again. `latest` is from before that.
                    changes.clear();
                    expired = true;
                    token = latest;
                    break;
                }
                // It went away since the drives were listed. The next run removes it.
                Err(Error::Gone) => return Ok(()),
                Err(e) => return Err(e),
            }
        }

        // First what is there, then what is gone with everything in it by then, and then the
        // folders to list again. Any other order gets moves wrong.
        let (mut gone, mut relist) = (Vec::new(), Vec::new());
        for (id, (change, began)) in changes {
            let Some(item) = change.item else {
                gone.push((id, began));
                continue;
            };
            if change.relist && item.file.is_none() {
                relist.push(id);
            }
            if self.matters(&item)? {
                self.apply(item, began).await?;
            }
        }
        for (id, began) in gone {
            let newer = {
                let mut state = self.state();
                let newer = state.learned_since(&id, began);
                if !newer {
                    state.remove(&id)?;
                }
                newer
            };
            if newer {
                self.look_up(&id).await?;
            }
        }
        if expired {
            relist = vec![drive.into()];
        }
        for folder in relist {
            let followed = self.state().store.followed_in(&folder)?;
            let list = |id: String| async move {
                match self.list(&id).await {
                    Err(Error::Gone) => self.look_up(&id).await,
                    listed => listed,
                }
            };
            stream::iter(followed).map(list).buffer_unordered(AT_ONCE).try_collect::<()>().await?;
            let unlisted = self.state().store.unlisted_in(&folder)?;
            self.look_up_all(unlisted).await?;
        }
        let mut state = self.state();
        for id in state.store.unreachable()? {
            state.remove(&id)?;
        }
        // Last. If anything failed, the next run starts from the old token.
        state.store.set_token(drive, &token)
    }

    /// Whether an item has to be known here: it is already, or its folder is followed.
    fn matters(&self, item: &Item) -> Result<bool> {
        let store = &self.state().store;
        let Some(parent) = &item.parent else { return Ok(true) };
        Ok(store.is_known(&item.id)? || store.listed(parent)? > Listed::No)
    }

    /// Lists a whole folder and compares.
    pub(crate) async fn list(&self, folder: &str) -> Result<()> {
        // Before its contents are read, so that no change is missed.
        self.state().store.set_listed(folder, Listed::Followed)?;
        let mut missing: HashSet<String> = self.state().store.children_there(folder)?.into_iter().collect();
        let mut after = None;
        loop {
            let began = self.state().clock;
            let page = self.server.contents(folder, after).await?;
            for item in page.items {
                missing.remove(&item.id);
                self.apply(item, began).await?;
            }
            after = page.next;
            if after.is_none() {
                break;
            }
        }
        // Each was deleted or moved, or came up between two pages.
        self.look_up_all(missing).await?;
        self.state().store.set_listed(folder, Listed::Fully)
    }

    /// Remembers what the server said to a question that was asked at `began`.
    fn apply(&self, item: Item, began: u64) -> BoxFuture<'_, Result<()>> {
        async move {
            // The folder it is in comes first.
            if let Some(parent) = &item.parent {
                let unknown = !self.state().store.is_known(parent)?;
                if unknown {
                    self.look_up(parent).await?;
                }
            }
            {
                let mut state = self.state();
                if !state.learned_since(&item.id, began) {
                    let drive = match &item.parent {
                        None => Some(item.id.clone()),
                        Some(parent) => state.store.drive_of(parent)?,
                    };
                    return match drive {
                        Some(drive) => state.put(&item, &drive),
                        None => state.remove(&item.id),
                    };
                }
            }
            self.look_up(&item.id).await
        }
        .boxed()
    }

    /// Asks for an item by itself and remembers the answer.
    pub(crate) async fn look_up(&self, id: &str) -> Result<()> {
        loop {
            let began = self.state().clock;
            let item = match self.server.item(id).await {
                Err(Error::Gone) => None,
                item => Some(item?),
            };
            {
                let mut state = self.state();
                if state.learned_since(id, began) {
                    continue;
                }
                if item.is_none() {
                    return state.remove(id);
                }
            }
            if let Some(item) = item {
                return self.apply(item, began).await;
            }
        }
    }

    async fn look_up_all(&self, ids: impl IntoIterator<Item = String>) -> Result<()> {
        for id in ids {
            self.look_up(&id).await?;
        }
        Ok(())
    }
}
