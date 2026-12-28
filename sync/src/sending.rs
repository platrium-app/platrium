//! Tells the server what was changed here.
//!
//! There is no list of steps. What an item is here is compared with what the server has, and only
//! the difference is sent. So a file that was renamed five times is renamed once, and one that came
//! and went is never sent. Nothing is lost if it fails or the program ends in the middle: the
//! difference is still there. There are three ends:
//!
//! - It worked.
//! - The server can't be reached, or failed. It is tried again.
//! - The server refused. A new name or place, or a deletion, is put back. New contents never are:
//!   they stay here, and are tried again now and then. Either way `problem` says why.

use std::collections::HashSet;
use std::fs::File;
use std::future::pending;
use std::time::Duration;

use futures::StreamExt;
use futures::stream::FuturesUnordered;
use tokio::sync::watch;
use tokio::time::Instant;

use super::cache::Reader;
use super::engine::{State, Sync};
use super::files::Source;
use super::names::is_temporary;
use super::server::Server;
use super::store::{Known, NOWHERE};
use super::{Error, Result};

/// Changes sent at once.
const AT_ONCE: usize = 4;

/// What is known about an item's changes since the start.
pub(crate) struct Touched {
    /// Goes up with each change of the contents or the item.
    generation: watch::Sender<u64>,
    /// The generation whose contents the server has.
    sent: Option<u64>,
    /// Not before.
    due: Instant,
}

impl<S: Server> Sync<S> {
    /// Something was changed. It is sent when nothing else changes for a while.
    pub(crate) fn touch(&self, state: &mut State<S>, key: i64, wait: Duration) {
        self.wait(state, key, wait);
        state.touched[&key].generation.send_modify(|g| *g += 1);
    }

    pub(crate) fn wait(&self, state: &mut State<S>, key: i64, wait: Duration) {
        let due = Instant::now() + wait;
        let new = || Touched { generation: watch::Sender::new(0), sent: None, due };
        state.touched.entry(key).or_insert_with(new).due = due;
        self.changed.notify_one();
    }

    /// Tries at once what failed before, because the server can be reached again.
    fn retry(&self, state: &mut State<S>, key: i64) {
        if let Some(touched) = state.touched.get_mut(&key) {
            touched.due = Instant::now();
        }
    }

    /// Sends changes as they come, for as long as it runs.
    pub async fn send_all(&self) {
        loop {
            self.send().await;
            let next = self.state().next_due();
            let wait = async {
                match next {
                    Ok(Some(due)) => tokio::time::sleep_until(due).await,
                    _ => pending().await,
                }
            };
            tokio::select! {
                () = wait => {}
                () = self.changed.notified() => {}
            }
            // Many changes often come together.
            tokio::time::sleep(self.timing.settle / 10).await;
        }
    }

    /// Sends everything that is due.
    pub async fn send(&self) {
        let mut running = FuturesUnordered::new();
        let mut keys = HashSet::new();
        loop {
            if running.len() < AT_ONCE {
                let ready = self.state().ready(&keys).unwrap_or_else(|e| {
                    eprintln!("Changes can't be sent: {e}");
                    Vec::new()
                });
                for key in ready.into_iter().take(AT_ONCE - running.len()) {
                    keys.insert(key);
                    running.push(async move { (key, self.send_one(key).await) });
                }
            }
            if running.is_empty() {
                return;
            }
            tokio::select! {
                Some((key, sent)) = running.next() => {
                    keys.remove(&key);
                    let mut state = self.state();
                    match sent {
                        Ok(()) => {}
                        Err(Error::Refused(why)) => {
                            if let Err(e) = state.refuse(key, &why) {
                                eprintln!("Changes can't be sent: {e}");
                            }
                            self.wait(&mut state, key, self.timing.retry_refused);
                        }
                        Err(_) => self.wait(&mut state, key, self.timing.retry),
                    }
                }
                // Something else may be ready by now.
                () = tokio::time::sleep(Duration::from_secs(1)) => {}
            }
        }
    }

    /// Everything that waits because it failed is due now.
    pub fn send_soon(&self) {
        let mut state = self.state();
        let waiting: Vec<i64> = state.store.unsent().unwrap_or_default().into_iter().filter(|k| k.problem.is_none()).map(|k| k.key).collect();
        for key in waiting {
            if state.touched.get(&key).is_some_and(|t| t.due > Instant::now() + self.timing.settle) && state.writers(key) == 0 {
                self.retry(&mut state, key);
            }
        }
        self.changed.notify_one();
    }

    /// Does what is missing on the server for one item.
    async fn send_one(&self, key: i64) -> Result<()> {
        let _asking = self.asking();
        let Some(item) = self.state().store.by_key(key)? else { return Ok(()) };
        if item.is_deleted() {
            return self.send_deletion(&item).await;
        }
        if item.is_local() {
            return self.send_new(&item).await;
        }
        if item.is_lost() {
            // Somebody deleted it while it was changed here. The change wins.
            return match self.server.restore(&item.id).await {
                Ok(()) => {
                    self.look_up(&item.id).await?;
                    let state = self.state();
                    // It is back, but not for this user.
                    state.store.by_key(key)?.filter(Known::is_lost).map_or(Ok(()), |item| state.store.set_new(&item))
                }
                Err(Error::Gone | Error::Refused(_)) => self.state().store.set_new(&item),
                Err(e) => Err(e),
            };
        }

        let mut now = (item.there_parent.clone(), item.there_name.clone());
        if item.renamed {
            let began = self.state().clock;
            self.server.rename(&item.id, &item.name).await?;
            now.1.clone_from(&item.name);
            // The place is still to be sent.
            let sent = Known { parent: None, ..item.clone() };
            self.arrived(&sent, began, |s| s.store.set_there(&item, now.0.as_deref(), &now.1)).await?;
        }
        if item.moved {
            let began = self.state().clock;
            self.server.move_to(&item.id, item.parent.as_deref().unwrap_or_default()).await?;
            now.0.clone_from(&item.parent);
            self.arrived(&item, began, |s| s.store.set_there(&item, now.0.as_deref(), &now.1)).await?;
        }
        if item.content.is_some() { self.send_content(&item).await } else { Ok(()) }
    }

    /// Takes note of what the server did, unless the feed said something about the item meanwhile.
    async fn arrived(&self, item: &Known, began: u64, note: impl FnOnce(&State<S>) -> Result<()>) -> Result<()> {
        {
            let mut state = self.state();
            if !state.learned_since(&item.id, began) {
                state.learn(&item.id);
                return state.store.together(|| note(&state));
            }
            state.store.together(|| state.store.set_overtaken(item))?;
        }
        self.look_up(&item.id).await
    }

    async fn send_deletion(&self, item: &Known) -> Result<()> {
        let id = match &item.tried {
            Some((parent, name)) => self.find(item, parent, name).await?,
            None => Some(item.id.clone()),
        };
        if let Some(id) = &id {
            match self.server.trash(id).await {
                Ok(()) | Err(Error::Gone) => {}
                Err(e) => return Err(e),
            }
        }
        let mut state = self.state();
        for id in id.iter().chain([&item.id]) {
            state.learn(id);
            state.store.together(|| state.store.remove(id))?;
        }
        Ok(())
    }

    async fn send_new(&self, item: &Known) -> Result<()> {
        let parent = item.parent.clone().unwrap_or_default();
        // One from an earlier try, whose answer never arrived.
        let mut existing = None;
        if let Some((parent, name)) = &item.tried {
            existing = self.find(item, parent, name).await?;
        }
        let content = self.contents(item)?;
        let size = content.as_ref().map_or(Ok(0), |(file, _)| file.metadata().map(|m| m.len()))?;
        if existing.is_none() {
            self.state().store.set_tried(item, size)?;
        }
        let Some((file, mut generation)) = content else {
            let id = match existing {
                Some(id) => id,
                None => self.server.create_folder(&parent, &item.name).await?,
            };
            self.made(item, &id, None)?;
            // What others added since then would be missed otherwise.
            return self.list(&id).await;
        };
        if let Some(id) = existing {
            // The next turn saves the contents.
            return self.made(item, &id, None);
        }
        let sent = *generation.borrow_and_update();
        let (id, version) = tokio::select! {
            made = self.server.create_file(&parent, &item.name, file) => made?,
            _ = generation.changed() => return Ok(()),
        };
        self.made(item, &id, Some(&version))?;
        self.saved(item, &version, sent).await
    }

    fn made(&self, item: &Known, id: &str, version: Option<&str>) -> Result<()> {
        let mut state = self.state();
        state.learn(id);
        state.store.together(|| state.store.set_made(item.key, id, version))?;
        // Reading goes on with the ID that the server knows.
        for file in state.open.values_mut().filter(|f| f.key == Some(item.key)) {
            file.entry.id = id.into();
        }
        Ok(())
    }

    /// Something like the item that the server has in a folder.
    async fn find(&self, item: &Known, parent: &str, name: &str) -> Result<Option<String>> {
        let mut after = None;
        loop {
            let page = match self.server.contents(parent, after).await {
                Err(Error::Gone) => return Ok(None),
                page => page?,
            };
            let same = |size: Option<u64>| if item.is_folder { size.is_none() } else { size == Some(item.size) };
            for found in page.items.into_iter().filter(|i| i.name == name && same(i.file.as_ref().map(|(_, size)| *size))) {
                // Not if somebody has changed that one here.
                if self.state().store.by_id(&found.id)?.is_none_or(|k| k.content.is_none()) {
                    return Ok(Some(found.id));
                }
            }
            after = page.next;
            if after.is_none() {
                return Ok(None);
            }
        }
    }

    async fn send_content(&self, item: &Known) -> Result<()> {
        let Some((file, mut generation)) = self.contents(item)? else { return Ok(()) };
        let sent = *generation.borrow_and_update();
        if self.state().touched.get(&item.key).is_some_and(|t| t.sent == Some(sent)) {
            // The last program that wrote to it has closed it.
            return self.saved(item, item.version.as_deref().unwrap_or_default(), sent).await;
        }
        let began = self.state().clock;
        let saved = tokio::select! {
            saved = self.server.save(&item.id, item.base.clone(), file) => saved,
            _ = generation.changed() => return Ok(()),
        };
        let version = match saved {
            // The feed says so later. Then it counts as lost, and is brought back.
            Err(Error::Gone) => return self.look_up(&item.id).await,
            version => version?,
        };
        let newer = self.state().learned_since(&item.id, began);
        self.state().learn(&item.id);
        self.state().store.set_saved(item, &version)?;
        self.saved(item, &version, sent).await?;
        // Somebody may have saved right after.
        if newer { self.look_up(&item.id).await } else { Ok(()) }
    }

    /// The contents to send, and how to notice that they change.
    fn contents(&self, item: &Known) -> Result<Option<(File, watch::Receiver<u64>)>> {
        let Some(content) = &item.content else { return Ok(None) };
        let mut state = self.state();
        if !state.touched.contains_key(&item.key) {
            self.wait(&mut state, item.key, Duration::ZERO);
        }
        let file = File::open(state.store.content(content))?;
        Ok(Some((file, state.touched[&item.key].generation.subscribe())))
    }

    /// The server has these contents as this version, so they needn't stay here as something to send.
    async fn saved(&self, item: &Known, version: &str, sent: u64) -> Result<()> {
        let unchanged = |state: &State<S>| -> Result<Option<Known>> {
            let now = state.store.by_key(item.key)?;
            let same = state.touched.get(&item.key).is_some_and(|t| *t.generation.borrow() == sent);
            Ok(now.filter(|now| same && now.content == item.content && !now.is_local() && !now.is_lost()))
        };
        let content = {
            let mut state = self.state();
            let Some(now) = unchanged(&state)? else { return Ok(()) };
            state.touched.get_mut(&item.key).expect("it was changed").sent = Some(sent);
            if state.writers(item.key) > 0 {
                return Ok(());
            }
            File::open(state.store.content(now.content.as_deref().unwrap_or_default()))?
        };
        let (cache, kept) = (self.cache.clone(), version.to_string());
        let kept = tokio::task::spawn_blocking(move || cache.keep(&kept, content)).await;
        if !matches!(kept, Ok(Ok(()))) {
            self.cache.drop_version(version);
        }

        let mut state = self.state();
        let now = unchanged(&state)?.filter(|_| state.writers(item.key) == 0);
        // What was kept may be half of the next version.
        let Some(now) = now else {
            self.cache.drop_version(version);
            return Ok(());
        };
        state.store.together(|| state.store.drop_content(&now))?;
        state.clock += 1;
        state.touched.remove(&item.key);
        if state.open.contains_key(&now.number) {
            let entry = state.store.entry(now.number)?;
            let reader = Reader::new(&self.server, &self.cache, &entry.id, version, entry.size);
            let file = state.open.get_mut(&now.number).expect("it is open");
            (file.entry, file.source) = (entry, Source::There(reader));
        }
        Ok(())
    }
}

impl<S: Server> State<S> {
    fn writers(&self, key: i64) -> usize {
        self.open.values().filter(|f| f.key == Some(key)).map(|f| f.writers).sum()
    }

    /// The items that can be sent if they were due.
    fn waiting(&self) -> Result<Vec<i64>> {
        let unsent = self.store.unsent()?;
        let deleted: HashSet<&str> = unsent.iter().filter(|i| i.is_deleted()).map(|i| i.id.as_str()).collect();
        // Folders on the server that something still has to leave before they are deleted.
        let mut left = HashSet::new();
        // Whether the server deletes it together with its folder.
        let mut covered = HashSet::new();
        for item in unsent.iter().filter(|i| !deleted.is_empty() && !i.is_local() && !i.is_lost()) {
            let mut above = item.there_parent.clone();
            while let Some(folder) = above {
                if deleted.contains(folder.as_str()) {
                    if item.is_deleted() { covered.insert(item.key) } else { left.insert(folder.clone()) };
                }
                above = self.store.by_id(&folder)?.and_then(|f| f.there_parent);
            }
        }
        let can_go = |item: &&Known| -> bool {
            if item.is_deleted() {
                return !left.contains(&item.id) && !covered.contains(&item.key);
            }
            let is_sent = || self.touched.get(&item.key).is_some_and(|t| t.sent == Some(*t.generation.borrow()));
            // Its folder has to be there first.
            let has_place = item.parent.as_deref().is_none_or(|p| p != NOWHERE && !p.starts_with("local:"));
            let stays_here = item.is_local() && is_temporary(&item.name);
            has_place
                && !stays_here
                && (item.is_local() || item.is_lost() || item.moved || item.renamed || !is_sent() || self.writers(item.key) == 0)
        };
        Ok(unsent.iter().filter(can_go).map(|i| i.key).collect())
    }

    fn ready(&self, running: &HashSet<i64>) -> Result<Vec<i64>> {
        let now = Instant::now();
        let mut ready = self.waiting()?;
        ready.retain(|key| !running.contains(key) && self.touched.get(key).is_none_or(|t| t.due <= now));
        Ok(ready)
    }

    fn next_due(&self) -> Result<Option<Instant>> {
        Ok(self.waiting()?.iter().map(|key| self.touched.get(key).map_or_else(Instant::now, |t| t.due)).min())
    }

    fn refuse(&mut self, key: i64, why: &str) -> Result<()> {
        let Some(item) = self.store.by_key(key)? else { return Ok(()) };
        self.clock += 1;
        eprintln!("The server refused a change of \"{}\": {why}", item.name);
        self.store.together(|| {
            self.store.set_problem(&item, why)?;
            if item.is_local() || item.is_lost() {
                return Ok(());
            }
            self.store.put_back(&item)?;
            // It is still in its folder, so that can't go either.
            let mut above = item.there_parent;
            while let Some(folder) = above.and_then(|id| self.store.by_id(&id).transpose()).transpose()? {
                if folder.is_deleted() {
                    self.store.set_problem(&folder, why)?;
                    self.store.put_back(&folder)?;
                }
                above = folder.there_parent;
            }
            Ok(())
        })
    }
}
