//! Keeps what is known about an account up to date with the server's change feed.
//!
//! It follows the folders that were opened here. A drive that nobody opened costs nothing but its
//! line in the list of drives.
//!
//! Several requests run at once, and of two answers about an item that overlapped nobody can tell
//! which is newer. So the engine notes when it learned something about an item. An answer to a
//! question that was asked before that is thrown away, and the item is looked up again.

use std::collections::{HashMap, HashSet};
use std::path::Path;
use std::sync::{Arc, Mutex, MutexGuard};

use futures::future::BoxFuture;
use futures::{FutureExt, StreamExt, TryStreamExt, stream};

use super::server::{Change, Item, Server};
use super::store::{Entry, Listed, Store};
use super::{Error, Result};

/// Folders listed at once when a big one has to be listed again.
const AT_ONCE: usize = 6;

pub struct Sync<S: Server> {
    server: Arc<S>,
    known: Mutex<Known>,
    /// Only one at a time reads the feed.
    reading: tokio::sync::Mutex<()>,
}

struct Known {
    store: Store,
    /// Goes up by one whenever something is learned about an item.
    clock: u64,
    learned: HashMap<String, u64>,
    /// How many are asking the server. `learned` is only needed meanwhile.
    asking: usize,
}

impl Known {
    fn put(&mut self, item: &Item, drive: &str) -> Result<()> {
        self.learn(&item.id);
        self.store.put(item, drive)
    }

    fn remove(&mut self, id: &str) -> Result<()> {
        self.learn(id);
        self.store.remove(id)
    }

    fn learn(&mut self, id: &str) {
        self.clock += 1;
        self.learned.insert(id.into(), self.clock);
    }

    fn learned_since(&self, id: &str, began: u64) -> bool {
        self.learned.get(id).is_some_and(|at| *at > began)
    }
}

/// Around everything that asks the server and uses the answer.
struct Asking<'a, S: Server>(&'a Sync<S>);

impl<S: Server> Drop for Asking<'_, S> {
    fn drop(&mut self) {
        let mut known = self.0.known();
        known.asking -= 1;
        if known.asking == 0 {
            known.learned.clear();
        }
    }
}

impl<S: Server> Sync<S> {
    pub fn open(server: Arc<S>, database: &Path) -> Result<Self> {
        let known = Known { store: Store::open(database)?, clock: 0, learned: HashMap::new(), asking: 0 };
        Ok(Self { server, known: Mutex::new(known), reading: Default::default() })
    }

    fn known(&self) -> MutexGuard<'_, Known> {
        self.known.lock().expect("known lock")
    }

    fn asking(&self) -> Asking<'_, S> {
        self.known().asking += 1;
        Asking(self)
    }

    // For the system. Folders and files go by their number, and `None` is where the drives are.

    pub fn entry(&self, number: u64) -> Result<Entry> {
        self.known().store.entry(number)
    }

    pub fn parent(&self, number: u64) -> Result<Option<u64>> {
        self.known().store.parent(number)
    }

    /// What is in a folder. Only the first time, the server is asked.
    pub async fn children(&self, folder: Option<u64>) -> Result<Vec<Entry>> {
        let id = self.listed(folder).await?;
        self.known().store.children(id.as_deref())
    }

    pub async fn child(&self, folder: Option<u64>, name: &str) -> Result<Entry> {
        let id = self.listed(folder).await?;
        self.known().store.child(id.as_deref(), name)?.ok_or(Error::Gone)
    }

    /// Makes sure that everything in a folder is known, and returns its ID.
    async fn listed(&self, folder: Option<u64>) -> Result<Option<String>> {
        let Some(number) = folder else {
            if self.known().store.children(None)?.is_empty() {
                self.refresh().await?;
            }
            return Ok(None);
        };
        let id = self.entry(number)?.id;
        let listed = self.known().store.listed(&id)?;
        if listed != Listed::Fully {
            // Without a token for the drive, changes from now on would be missed.
            let drive = self.known().store.drive_of(&id)?.ok_or(Error::Gone)?;
            let followed = self.known().store.token(&drive)?.is_some();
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
        let began = self.known().clock;
        let drives = self.server.drives().await?;
        let mut gone: HashSet<String> = self.known().store.children(None)?.into_iter().map(|e| e.id).collect();
        for drive in drives {
            let id = drive.item.id.clone();
            gone.remove(&id);
            self.apply(drive.item, began).await?;
            let token = self.known().store.token(&id)?;
            match token {
                Some(token) if token == drive.token => {}
                Some(token) => self.read_changes(&id, token, drive.token).await?,
                // Nothing in it was listed yet, so there is nothing to catch up with.
                None => self.known().store.set_token(&id, &drive.token)?,
            }
        }
        // Drives don't move: one that isn't there any more is gone for this user.
        let mut known = self.known();
        for id in gone {
            if !known.learned_since(&id, began) {
                known.remove(&id)?;
            }
        }
        Ok(())
    }

    async fn read_changes(&self, drive: &str, mut token: String, latest: String) -> Result<()> {
        let mut changes: HashMap<String, (Change, u64)> = HashMap::new();
        let mut expired = false;
        loop {
            let began = self.known().clock;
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
                let mut known = self.known();
                let newer = known.learned_since(&id, began);
                if !newer {
                    known.remove(&id)?;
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
            let followed = self.known().store.followed_in(&folder)?;
            let list = |id: String| async move {
                match self.list(&id).await {
                    Err(Error::Gone) => self.look_up(&id).await,
                    listed => listed,
                }
            };
            stream::iter(followed).map(list).buffer_unordered(AT_ONCE).try_collect::<()>().await?;
            let unlisted = self.known().store.unlisted_in(&folder)?;
            self.look_up_all(unlisted).await?;
        }
        let known = self.known();
        known.store.remove_unreachable()?;
        // Last. If anything failed, the next run starts from the old token.
        known.store.set_token(drive, &token)
    }

    /// Whether an item has to be known here: it is already, or its folder is followed.
    fn matters(&self, item: &Item) -> Result<bool> {
        let store = &self.known().store;
        let Some(parent) = &item.parent else { return Ok(true) };
        Ok(store.number(&item.id)?.is_some() || store.listed(parent)? > Listed::No)
    }

    /// Lists a whole folder and compares.
    async fn list(&self, folder: &str) -> Result<()> {
        // Before its contents are read, so that no change is missed.
        self.known().store.set_listed(folder, Listed::Followed)?;
        let mut missing: HashSet<String> = self.known().store.children(Some(folder))?.into_iter().map(|e| e.id).collect();
        let mut after = None;
        loop {
            let began = self.known().clock;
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
        self.known().store.set_listed(folder, Listed::Fully)
    }

    /// Remembers what the server said to a question that was asked at `began`.
    fn apply(&self, item: Item, began: u64) -> BoxFuture<'_, Result<()>> {
        async move {
            // The folder it is in comes first.
            if let Some(parent) = &item.parent {
                let unknown = self.known().store.number(parent)?.is_none();
                if unknown {
                    self.look_up(parent).await?;
                }
            }
            {
                let mut known = self.known();
                if !known.learned_since(&item.id, began) {
                    let drive = match &item.parent {
                        None => Some(item.id.clone()),
                        Some(parent) => known.store.drive_of(parent)?,
                    };
                    return match drive {
                        Some(drive) => known.put(&item, &drive),
                        None => known.remove(&item.id),
                    };
                }
            }
            self.look_up(&item.id).await
        }
        .boxed()
    }

    /// Asks for an item by itself and remembers the answer.
    async fn look_up(&self, id: &str) -> Result<()> {
        loop {
            let began = self.known().clock;
            let item = match self.server.item(id).await {
                Err(Error::Gone) => None,
                item => Some(item?),
            };
            {
                let mut known = self.known();
                if known.learned_since(id, began) {
                    continue;
                }
                if item.is_none() {
                    return known.remove(id);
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

    #[cfg_attr(windows, allow(dead_code))]
    pub(crate) fn server(&self) -> &Arc<S> {
        &self.server
    }
}
