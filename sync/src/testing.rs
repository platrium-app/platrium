//! For tests: a server in memory that has a feed like the real one. A test can change things
//! behind the client's back, and act in the middle of a request.

use std::collections::{BTreeMap, HashMap};
use std::fs::File;
use std::io::Read;
use std::path::Path;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use tempfile::TempDir;

use super::server::{Change, Changes, Item, Page, Root, Server};
use super::{Error, Folders, Result, Rights, Sync, Timing};

#[derive(Default)]
pub struct World {
    pub items: BTreeMap<String, Known>,
    /// What was deleted for good, and when it last changed.
    pub purged: HashMap<String, u64>,
    /// By version. It has all that there ever were.
    pub contents: HashMap<String, Vec<u8>>,
    pub clock: u64,
    pub requests: Vec<String>,
    pub offline: bool,
    /// So many answers to changes don't arrive, although the server did what was asked.
    pub lose: usize,
    /// Changes of items with these names are refused.
    pub refuse: Vec<String>,
    pub expired: bool,
    /// Pages of folders are this long.
    pub page: usize,
    /// How long each answer is on its way, one after the other. After that, a short time.
    pub delays: Vec<usize>,
    /// Runs once, after the server has read what it answers to a request.
    pub during: Option<(&'static str, Hook)>,
}

pub type Hook = Box<dyn FnOnce(&mut World) + Send>;

pub struct Known {
    pub item: Item,
    pub changed: u64,
    /// When it or its place last changed for everything in it.
    pub moved: u64,
    pub trashed: bool,
    /// The user may see the folder, but not what is in it.
    pub closed: bool,
}

impl World {
    fn touch(&mut self, id: &str, moved: bool) {
        self.clock += 1;
        let known = self.items.get_mut(id).unwrap();
        known.changed = self.clock;
        known.item.updated = self.clock as i64;
        if moved {
            known.moved = self.clock;
        }
    }

    pub fn add(&mut self, id: &str, parent: &str, content: Option<&str>) {
        let parent = (!parent.is_empty()).then(|| parent.to_string());
        let item = Item { id: id.into(), parent, name: id.into(), file: None, created: self.clock as i64, updated: 0, rights: Rights::ALL };
        self.items.insert(id.into(), Known { item, changed: 0, moved: 0, trashed: false, closed: false });
        self.touch(id, true);
        if let Some(content) = content {
            self.save(id, content.as_bytes().to_vec());
        }
    }

    fn existing(&self, id: &str) -> Result<()> {
        if self.is_there(id) { Ok(()) } else { Err(Error::Gone) }
    }

    /// Makes something for a client, which doesn't choose the ID.
    fn make(&mut self, parent: &str, name: &str, content: Option<Vec<u8>>) -> Result<String> {
        self.existing(parent)?;
        let id = format!("new{}", self.clock);
        self.add(&id, parent, None);
        self.items.get_mut(&id).unwrap().item.name = name.into();
        if let Some(content) = content {
            self.save(&id, content);
        }
        Ok(id)
    }

    pub fn save(&mut self, id: &str, content: Vec<u8>) {
        let version = format!("v{}", self.clock);
        self.items.get_mut(id).unwrap().item.file = Some((version.clone(), content.len() as u64));
        self.contents.insert(version, content);
        self.touch(id, false);
    }

    pub fn rename(&mut self, id: &str, name: &str) {
        self.items.get_mut(id).unwrap().item.name = name.into();
        self.touch(id, false);
    }

    pub fn move_to(&mut self, id: &str, parent: &str) {
        self.items.get_mut(id).unwrap().item.parent = Some(parent.into());
        self.touch(id, true);
    }

    pub fn trash(&mut self, id: &str, trashed: bool) {
        self.items.get_mut(id).unwrap().trashed = trashed;
        self.touch(id, true);
    }

    pub fn close(&mut self, id: &str, closed: bool) {
        self.items.get_mut(id).unwrap().closed = closed;
        self.touch(id, true);
    }

    /// This is no change of its own in the feed, as on the real server.
    pub fn purge(&mut self, id: &str) {
        let inside: Vec<String> = self.items.keys().filter(|i| self.chain(i).contains(&id.to_string())).cloned().collect();
        for id in inside {
            let known = self.items.remove(&id).unwrap();
            self.purged.insert(id, known.changed);
        }
    }

    /// The item, and the folders it is in.
    pub fn chain(&self, id: &str) -> Vec<String> {
        let mut chain = vec![id.to_string()];
        while let Some(parent) = self.items.get(chain.last().unwrap()).and_then(|k| k.item.parent.clone()) {
            chain.push(parent);
        }
        chain
    }

    pub fn is_there(&self, id: &str) -> bool {
        self.chain(id).iter().all(|i| self.items.get(i).is_some_and(|k| !k.trashed && (i == id || !k.closed)))
    }

    pub fn contents(&self, folder: &str) -> Vec<Item> {
        let inside = self.items.values().filter(|k| k.item.parent.as_deref() == Some(folder) && self.is_there(&k.item.id));
        inside.map(|k| k.item.clone()).collect()
    }
}

#[derive(Default)]
pub struct Fake(pub Mutex<World>);

impl Fake {
    async fn answer<T>(&self, request: &str, answer: impl FnOnce(&mut World) -> Result<T>) -> Result<T> {
        tokio::task::yield_now().await;
        let (answer, delay) = {
            let mut world = self.0.lock().unwrap();
            world.requests.push(request.into());
            if world.offline {
                return Err(Error::Failed("offline".into()));
            }
            let answer = answer(&mut world);
            if let Some((_, hook)) = world.during.take_if(|(during, _)| *during == request) {
                hook(&mut world);
            }
            (answer, world.delays.pop().unwrap_or(3))
        };
        for _ in 0..delay {
            tokio::task::yield_now().await;
        }
        answer
    }
}

impl Fake {
    /// Reads a file slowly, so that it can change meanwhile.
    async fn upload(&self, mut file: File) -> Vec<u8> {
        let (mut content, mut part) = (Vec::new(), [0; 4]);
        while let read @ 1.. = file.read(&mut part).unwrap() {
            content.extend_from_slice(&part[..read]);
            tokio::task::yield_now().await;
        }
        content
    }

    async fn change<T>(&self, request: &str, item: &str, change: impl FnOnce(&mut World) -> Result<T>) -> Result<T> {
        self.answer(request, |w| {
            if w.refuse.iter().any(|r| r == item) {
                return Err(Error::Refused("not allowed".into()));
            }
            let done = change(w);
            if w.lose > 0 {
                w.lose -= 1;
                return Err(Error::Failed("the answer got lost".into()));
            }
            done
        })
        .await
    }
}

impl Server for Fake {
    type File = Vec<u8>;

    async fn drives(&self) -> Result<Vec<Root>> {
        self.answer("drives", |w| {
            let drives = w.items.values().filter(|k| k.item.parent.is_none());
            Ok(drives.map(|k| Root { item: k.item.clone(), token: w.clock.to_string() }).collect())
        })
        .await
    }

    async fn changes(&self, drive: &str, since: &str) -> Result<Changes> {
        let since: u64 = since.parse().unwrap();
        self.answer("changes", |w| {
            if w.expired {
                return Err(Error::Expired);
            }
            if !w.is_there(drive) {
                return Err(Error::Gone);
            }
            let mut changes = Vec::new();
            for (id, known) in w.items.iter().filter(|(id, k)| k.changed > since && w.chain(id).contains(&drive.to_string())) {
                let item = w.is_there(id).then(|| known.item.clone());
                changes.push(Change { id: id.clone(), item, relist: known.moved > since });
            }
            let purged = w.purged.iter().filter(|(_, changed)| **changed > since);
            changes.extend(purged.map(|(id, _)| Change { id: id.clone(), item: None, relist: false }));
            Ok(Changes { changes, next: w.clock.to_string(), more: false })
        })
        .await
    }

    async fn contents(&self, folder: &str, after: Option<String>) -> Result<Page> {
        self.answer("contents", |w| {
            if !w.is_there(folder) {
                return Err(Error::Gone);
            }
            let mut items = w.contents(folder);
            items.retain(|i| after.as_ref().is_none_or(|after| i.id > *after));
            let next = (w.page > 0 && items.len() > w.page).then(|| items[w.page - 1].id.clone());
            items.truncate(if next.is_some() { w.page } else { items.len() });
            Ok(Page { items, next })
        })
        .await
    }

    async fn item(&self, id: &str) -> Result<Item> {
        self.answer("item", |w| if w.is_there(id) { Ok(w.items[id].item.clone()) } else { Err(Error::Gone) }).await
    }

    async fn open(&self, _id: &str, version: &str) -> Result<Vec<u8>> {
        self.answer("open", |w| w.contents.get(version).cloned().ok_or(Error::Gone)).await
    }

    async fn read(&self, file: &Vec<u8>, start: u64, end: u64) -> Result<Vec<u8>> {
        self.answer("read", |_| Ok(file[start as usize..=end as usize].to_vec())).await
    }

    async fn create_folder(&self, parent: &str, name: &str) -> Result<String> {
        self.change("create", name, |w| w.make(parent, name, None)).await
    }

    async fn create_file(&self, parent: &str, name: &str, content: File) -> Result<(String, String)> {
        let content = self.upload(content).await;
        self.change("create", name, |w| {
            let id = w.make(parent, name, Some(content))?;
            let version = w.items[&id].item.file.clone().unwrap().0;
            Ok((id, version))
        })
        .await
    }

    async fn save(&self, id: &str, _base: Option<String>, content: File) -> Result<String> {
        let content = self.upload(content).await;
        self.change("save", id, |w| {
            w.existing(id)?;
            let (version, _) = w.items[id].item.file.clone().unwrap();
            if w.contents[&version] == content {
                return Ok(version);
            }
            w.save(id, content);
            Ok(w.items[id].item.file.clone().unwrap().0)
        })
        .await
    }

    async fn rename(&self, id: &str, name: &str) -> Result<()> {
        self.change("rename", id, |w| w.existing(id).map(|()| w.rename(id, name))).await
    }

    async fn move_to(&self, id: &str, parent: &str) -> Result<()> {
        self.change("move", id, |w| {
            w.existing(id)?;
            w.existing(parent)?;
            if w.chain(parent).contains(&id.to_string()) {
                return Err(Error::Refused("into itself".into()));
            }
            w.move_to(id, parent);
            Ok(())
        })
        .await
    }

    async fn trash(&self, id: &str) -> Result<()> {
        self.change("trash", id, |w| w.existing(id).map(|()| w.trash(id, true))).await
    }

    async fn restore(&self, id: &str) -> Result<()> {
        self.change("restore", id, |w| {
            if !w.items.get(id).is_some_and(|k| k.trashed) {
                return Err(Error::Gone);
            }
            while let Some(parent) = w.items[id].item.parent.clone().filter(|p| !w.is_there(p)) {
                let above = w.items[&parent].item.parent.clone().unwrap();
                w.move_to(id, &above);
            }
            w.trash(id, false);
            Ok(())
        })
        .await
    }
}

fn folders(place: &Path) -> Folders {
    Folders { state: place.join("state"), cache: place.join("cache"), rescue: place.join("rescue") }
}

fn open(server: &Arc<Fake>, place: &Path) -> Sync<Fake> {
    // What failed is only tried again when a test says so.
    let timing = Timing { settle: Duration::ZERO, settle_open: Duration::ZERO, retry: Duration::from_secs(3600), retry_refused: Duration::from_secs(3600) };
    Sync::open(server.clone(), &folders(place), 100 * platrium_sdk::CHUNK_SIZE, timing).unwrap()
}

pub struct Computer {
    pub server: Arc<Fake>,
    pub sync: Sync<Fake>,
    pub folder: TempDir,
}

impl Computer {
    /// With `drive/{a/{b/deep, one}, two}` on the server.
    pub fn new() -> Self {
        let server = Arc::new(Fake::default());
        let folder = tempfile::tempdir().unwrap();
        let computer = Self { sync: open(&server, folder.path()), server, folder };
        computer.server(|w| {
            w.add("drive", "", None);
            w.add("a", "drive", None);
            w.add("b", "a", None);
            w.add("deep", "b", Some("deep"));
            w.add("one", "a", Some("1"));
            w.add("two", "drive", Some("22"));
        });
        computer
    }

    pub fn restart(&mut self) {
        self.sync = open(&self.server, self.folder.path());
    }

    pub fn server<T>(&self, act: impl FnOnce(&mut World) -> T) -> T {
        act(&mut self.server.0.lock().unwrap())
    }

    pub fn during(&self, request: &'static str, act: impl FnOnce(&mut World) + Send + 'static) {
        self.server(|w| w.during = Some((request, Box::new(act))));
    }

    pub fn requests(&self) -> Vec<String> {
        self.server(|w| std::mem::take(&mut w.requests))
    }

    pub async fn number(&self, path: &str) -> Result<Option<u64>> {
        let mut folder = None;
        for name in path.split('/').filter(|n| !n.is_empty()) {
            folder = Some(self.sync.child(folder, name).await?.number);
        }
        Ok(folder)
    }

    /// The names in a folder, or why there are none.
    pub async fn ls(&self, path: &str) -> Result<Vec<String>> {
        let mut names: Vec<_> = self.sync.children(self.number(path).await?).await?.into_iter().map(|e| e.name).collect();
        names.sort();
        Ok(names)
    }
}
