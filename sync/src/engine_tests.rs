//! Tests with a server in memory that has a feed like the real one. A test can change things
//! behind the client's back, and act in the middle of a request.

use std::collections::{BTreeMap, HashMap};
use std::sync::{Arc, Mutex};

use platrium_sdk::CHUNK_SIZE;
use tempfile::TempDir;

use super::server::{Change, Changes, Item, Page, Root, Server};
use super::{Error, Result, Sync};

#[derive(Default)]
struct World {
    items: BTreeMap<String, Known>,
    /// What was deleted for good, and when it last changed.
    purged: HashMap<String, u64>,
    contents: HashMap<String, Vec<u8>>,
    clock: u64,
    requests: Vec<String>,
    offline: bool,
    expired: bool,
    /// Pages of folders are this long.
    page: usize,
    /// How long each answer is on its way, one after the other. After that, a short time.
    delays: Vec<usize>,
    /// Runs once, after the server has read what it answers to a request.
    during: Option<(&'static str, Hook)>,
}

type Hook = Box<dyn FnOnce(&mut World) + Send>;

struct Known {
    item: Item,
    changed: u64,
    /// When it or its place last changed for everything in it.
    moved: u64,
    trashed: bool,
    /// The user may see the folder, but not what is in it.
    closed: bool,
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

    fn add(&mut self, id: &str, parent: &str, content: Option<&str>) {
        let parent = (!parent.is_empty()).then(|| parent.to_string());
        let item = Item { id: id.into(), parent, name: id.into(), file: None, created: self.clock as i64, updated: 0 };
        self.items.insert(id.into(), Known { item, changed: 0, moved: 0, trashed: false, closed: false });
        self.touch(id, true);
        if let Some(content) = content {
            self.save(id, content.as_bytes().to_vec());
        }
    }

    fn save(&mut self, id: &str, content: Vec<u8>) {
        let version = format!("v{}", self.clock);
        self.items.get_mut(id).unwrap().item.file = Some((version.clone(), content.len() as u64));
        self.contents.insert(version, content);
        self.touch(id, false);
    }

    fn rename(&mut self, id: &str, name: &str) {
        self.items.get_mut(id).unwrap().item.name = name.into();
        self.touch(id, false);
    }

    fn move_to(&mut self, id: &str, parent: &str) {
        self.items.get_mut(id).unwrap().item.parent = Some(parent.into());
        self.touch(id, true);
    }

    fn trash(&mut self, id: &str, trashed: bool) {
        self.items.get_mut(id).unwrap().trashed = trashed;
        self.touch(id, true);
    }

    fn close(&mut self, id: &str, closed: bool) {
        self.items.get_mut(id).unwrap().closed = closed;
        self.touch(id, true);
    }

    /// This is no change of its own in the feed, as on the real server.
    fn purge(&mut self, id: &str) {
        let inside: Vec<String> = self.items.keys().filter(|i| self.chain(i).contains(&id.to_string())).cloned().collect();
        for id in inside {
            let known = self.items.remove(&id).unwrap();
            self.purged.insert(id, known.changed);
        }
    }

    /// The item, and the folders it is in.
    fn chain(&self, id: &str) -> Vec<String> {
        let mut chain = vec![id.to_string()];
        while let Some(parent) = self.items.get(chain.last().unwrap()).and_then(|k| k.item.parent.clone()) {
            chain.push(parent);
        }
        chain
    }

    fn is_there(&self, id: &str) -> bool {
        self.chain(id).iter().all(|i| self.items.get(i).is_some_and(|k| !k.trashed && (i == id || !k.closed)))
    }

    fn contents(&self, folder: &str) -> Vec<Item> {
        let inside = self.items.values().filter(|k| k.item.parent.as_deref() == Some(folder) && self.is_there(&k.item.id));
        inside.map(|k| k.item.clone()).collect()
    }
}

#[derive(Default)]
struct Fake(Mutex<World>);

impl Fake {
    async fn answer<T>(&self, request: &str, answer: impl FnOnce(&World) -> Result<T>) -> Result<T> {
        tokio::task::yield_now().await;
        let (answer, delay) = {
            let mut world = self.0.lock().unwrap();
            world.requests.push(request.into());
            if world.offline {
                return Err(Error::Failed("offline".into()));
            }
            let answer = answer(&world);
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
}

struct Computer {
    server: Arc<Fake>,
    sync: Sync<Fake>,
    folder: TempDir,
}

impl Computer {
    /// With `drive/{a/{b/deep, one}, two}` on the server.
    fn new() -> Self {
        let server = Arc::new(Fake::default());
        let folder = tempfile::tempdir().unwrap();
        let sync = Sync::open(server.clone(), &folder.path().join("db")).unwrap();
        let computer = Self { server, sync, folder };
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

    fn server<T>(&self, act: impl FnOnce(&mut World) -> T) -> T {
        act(&mut self.server.0.lock().unwrap())
    }

    fn during(&self, request: &'static str, act: impl FnOnce(&mut World) + Send + 'static) {
        self.server(|w| w.during = Some((request, Box::new(act))));
    }

    fn requests(&self) -> Vec<String> {
        self.server(|w| std::mem::take(&mut w.requests))
    }

    async fn number(&self, path: &str) -> Result<Option<u64>> {
        let mut folder = None;
        for name in path.split('/').filter(|n| !n.is_empty()) {
            folder = Some(self.sync.child(folder, name).await?.number);
        }
        Ok(folder)
    }

    /// The names in a folder, or why there are none.
    async fn ls(&self, path: &str) -> Result<Vec<String>> {
        let mut names: Vec<_> = self.sync.children(self.number(path).await?).await?.into_iter().map(|e| e.name).collect();
        names.sort();
        Ok(names)
    }
}

#[tokio::test]
async fn a_folder_is_asked_for_once() {
    let c = Computer::new();
    assert_eq!(c.ls("").await.unwrap(), ["drive"]);
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "one"]);
    assert_eq!(c.requests(), ["drives", "contents", "contents"]);
    c.server(|w| w.offline = true);
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "one"], "what is known is there offline");
    assert!(matches!(c.ls("drive/a/b").await, Err(Error::Failed(_))), "what isn't known is not shown as empty");
    assert_eq!(c.requests(), ["contents"]);
    c.server(|w| w.offline = false);
    assert_eq!(c.ls("drive/a/b").await.unwrap(), ["deep"]);
}

#[tokio::test]
async fn nothing_changed_costs_one_request() {
    let c = Computer::new();
    c.ls("drive").await.unwrap();
    c.requests();
    c.sync.refresh().await.unwrap();
    assert_eq!(c.requests(), ["drives"]);
}

#[tokio::test]
async fn changes_arrive() {
    let c = Computer::new();
    c.ls("drive/a").await.unwrap();
    let two = c.number("drive/two").await.unwrap();
    c.server(|w| {
        w.rename("two", "deux");
        w.save("two", b"333".into());
        w.trash("one", true);
        w.add("new", "a", Some("n"));
        w.add("hidden", "b", Some("in a folder that nobody opened"));
    });
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "new"]);
    let deux = c.sync.child(c.number("drive").await.unwrap(), "deux").await.unwrap();
    assert_eq!(deux.size, 3);
    assert_ne!(Some(deux.number), two, "who has the old contents open keeps them");
    c.server(|w| w.rename("two", "two"));
    c.sync.refresh().await.unwrap();
    assert_eq!(c.number("drive/two").await.unwrap(), Some(deux.number), "a new name changes nothing else");
    assert_eq!(c.ls("drive/a/b").await.unwrap(), ["deep", "hidden"]);
}

#[tokio::test]
async fn moved_out_of_a_deleted_folder() {
    let c = Computer::new();
    c.ls("drive/a/b").await.unwrap();
    c.server(|w| {
        w.move_to("b", "drive");
        w.trash("a", true);
        w.purge("a");
    });
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive").await.unwrap(), ["b", "two"]);
    assert_eq!(c.ls("drive/b").await.unwrap(), ["deep"]);
}

#[tokio::test]
async fn moved_into_a_folder_that_nobody_opened_and_back_from_the_trash() {
    let c = Computer::new();
    c.ls("drive/a").await.unwrap();
    c.server(|w| w.move_to("two", "b"));
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive").await.unwrap(), ["a"]);
    assert_eq!(c.ls("drive/a/b").await.unwrap(), ["deep", "two"]);

    c.server(|w| w.trash("a", true));
    c.sync.refresh().await.unwrap();
    assert!(c.ls("drive").await.unwrap().is_empty());
    c.server(|w| w.trash("a", false));
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive/a/b").await.unwrap(), ["deep", "two"]);
}

#[tokio::test]
async fn access_to_what_is_in_a_folder_ends_and_returns() {
    let c = Computer::new();
    c.ls("drive/a/b").await.unwrap();
    c.server(|w| w.close("a", true));
    c.sync.refresh().await.unwrap();
    assert!(c.ls("drive/a").await.unwrap().is_empty());
    c.server(|w| w.close("a", false));
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "one"]);
    assert_eq!(c.ls("drive/a/b").await.unwrap(), ["deep"]);
}

#[tokio::test]
async fn drives_come_and_go() {
    let c = Computer::new();
    c.ls("drive/a").await.unwrap();
    c.server(|w| {
        w.purge("drive");
        w.add("other", "", None);
    });
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("").await.unwrap(), ["other"]);
    assert!(c.ls("other").await.unwrap().is_empty());
}

#[tokio::test]
async fn an_expired_token_lists_what_was_opened() {
    let c = Computer::new();
    c.ls("drive/a").await.unwrap();
    c.server(|w| {
        w.expired = true;
        w.purge("one");
        w.add("new", "a", Some("n"));
    });
    c.requests();
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "new"]);
    assert_eq!(c.requests().iter().filter(|r| *r == "contents").count(), 2, "only those two folders");
}

#[tokio::test]
async fn a_failed_run_is_repeated_and_a_restart_goes_on() {
    let mut c = Computer::new();
    c.ls("drive/a").await.unwrap();
    c.server(|w| w.rename("one", "uno"));
    c.during("drives", |w| w.offline = true);
    assert!(c.sync.refresh().await.is_err());
    c.server(|w| w.offline = false);
    c.sync = Sync::open(c.server.clone(), &c.folder.path().join("db")).unwrap();
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "uno"]);
}

#[tokio::test]
async fn a_folder_that_was_listed_only_in_part_is_listed_again() {
    let c = Computer::new();
    c.server(|w| w.page = 1);
    let a = c.number("drive/a").await.unwrap();
    c.during("contents", |w| w.offline = true);
    assert!(c.sync.children(a).await.is_err());
    c.server(|w| w.offline = false);
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "one"]);
}

#[tokio::test]
async fn an_old_listing_does_not_undo_a_newer_answer() {
    let c = Arc::new(Computer::new());
    c.ls("drive").await.unwrap();
    // While the folder is listed, the file is renamed, and the feed says so first.
    let a = c.number("drive/a").await.unwrap();
    let (server, sync) = (c.server.clone(), &c.sync);
    c.during("contents", |w| w.rename("one", "uno"));
    c.server(|w| w.delays = vec![3, 3, 3, 100]); // the last one is for the listing
    let (listed, refreshed) = tokio::join!(sync.children(a), async {
        while server.0.lock().unwrap().during.is_some() {
            tokio::task::yield_now().await;
        }
        sync.refresh().await
    });
    listed.unwrap();
    refreshed.unwrap();
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "uno"]);
}

/// Everything at once. In the end, each folder that was opened is as on the server.
#[tokio::test]
async fn random_changes() {
    for seed in 1..=150u64 {
        let c = Computer::new();
        let mut state = seed.wrapping_mul(0x9E37_79B9_7F4A_7C15);
        let mut random = move |n: usize| {
            state ^= state << 13;
            state ^= state >> 7;
            state ^= state << 17;
            (state % n as u64) as usize
        };
        c.server(|w| {
            w.page = 2;
            w.delays = (0..10_000).map(|_| [0, 3, 40][random(3)]).collect();
        });
        let mut other = random;
        let elsewhere = async {
            for step in 0..60 {
                c.server(|w| {
                    let ids: Vec<String> = w.items.keys().cloned().collect();
                    let id = ids[random(ids.len())].clone();
                    let folders: Vec<&String> = ids.iter().filter(|i| w.items[*i].item.file.is_none() && w.is_there(i)).collect();
                    let folder = folders[random(folders.len())].clone();
                    match random(10) {
                        0 => w.add(&format!("folder{step}"), &folder, None),
                        1 => w.add(&format!("file{step}"), &folder, Some("x")),
                        _ if id == "drive" => {}
                        2 => w.rename(&id, ["same", "other"][random(2)]),
                        3 | 4 if w.is_there(&id) && !w.chain(&folder).contains(&id) => w.move_to(&id, &folder),
                        5 => w.trash(&id, true),
                        6 => w.trash(&id, false),
                        7 if w.items[&id].trashed => w.purge(&id),
                        8 if w.items[&id].item.file.is_none() => w.close(&id, true),
                        9 if w.items[&id].item.file.is_none() => w.close(&id, false),
                        _ => {}
                    }
                });
                for _ in 0..random(12) {
                    tokio::task::yield_now().await;
                }
            }
        };
        let here = async {
            for _ in 0..40 {
                let mut folder = None;
                for _ in 0..other(5) {
                    let Ok(inside) = c.sync.children(folder).await else { break };
                    let folders: Vec<_> = inside.into_iter().filter(|e| e.is_folder()).collect();
                    if folders.is_empty() {
                        break;
                    }
                    folder = Some(folders[other(folders.len())].number);
                }
                if other(3) == 0 {
                    c.sync.refresh().await.unwrap();
                }
            }
        };
        let feed = async {
            for _ in 0..30 {
                c.sync.refresh().await.unwrap();
            }
        };
        tokio::join!(elsewhere, here, feed);
        c.sync.refresh().await.unwrap();

        c.requests();
        let mut open = vec![(None, None)];
        while let Some((number, id)) = open.pop() {
            let mut shown = std::collections::HashSet::new();
            let mut known = Vec::new();
            for entry in c.sync.children(number).await.unwrap() {
                assert!(shown.insert(entry.name.clone()), "seed {seed}: two are called {}", entry.name);
                known.push((entry.id.clone(), entry.version.clone(), entry.updated));
                if entry.is_folder() {
                    open.push((Some(entry.number), Some(entry.id)));
                }
            }
            known.sort();
            let there: Vec<_> = match &id {
                Some(id) => c.server(|w| w.contents(id)),
                None => c.server(|w| vec![w.items["drive"].item.clone()]),
            };
            let there: Vec<_> = there.into_iter().map(|i| (i.id, i.file.map(|f| f.0), i.updated)).collect();
            assert_eq!(known, there, "seed {seed}, folder {id:?}");
        }
        assert!(!c.requests().contains(&"item".to_string()), "seed {seed}: all was known");
    }
}

#[cfg(unix)]
#[tokio::test]
async fn contents_are_cached_in_pieces() {
    use super::Cache;
    let c = Computer::new();
    let size = 3 * CHUNK_SIZE as usize + 10;
    let content: Vec<u8> = (0..size).map(|i| (i * 7 + i / 1000) as u8).collect();
    let content_there = content.clone();
    c.server(|w| w.save("two", content_there));
    let cache = Arc::new(Cache::open(&c.folder.path().join("cache"), 100 * CHUNK_SIZE).unwrap());
    let two = || async { c.sync.entry(c.number("drive/two").await.unwrap().unwrap()).unwrap() };
    let entry = two().await;
    let reader = c.sync.reader(&cache, entry.clone()).unwrap();

    // Across a border, and past the end.
    let mut buffer = vec![0; 100];
    let border = CHUNK_SIZE - 50;
    assert_eq!(reader.read(border, &mut buffer).await.unwrap(), 100);
    assert_eq!(buffer, content[border as usize..border as usize + 100]);
    assert_eq!(reader.read(size as u64 - 5, &mut buffer).await.unwrap(), 5);
    assert_eq!(buffer[..5], content[size - 5..]);
    assert_eq!(reader.read(size as u64 + 5, &mut buffer).await.unwrap(), 0);

    // Somebody saves. An open file stays as it was, and a new one has the new contents.
    c.server(|w| w.save("two", b"new".into()));
    c.sync.refresh().await.unwrap();
    let mut whole = vec![0; size];
    assert_eq!(reader.read(0, &mut whole).await.unwrap(), size);
    assert!(whole == content);
    let new = c.sync.reader(&cache, two().await).unwrap();
    assert_eq!(new.read(0, &mut buffer).await.unwrap(), 3);

    // Offline, what was read is there.
    c.server(|w| w.offline = true);
    let again = c.sync.reader(&cache, entry).unwrap();
    assert_eq!(again.read(0, &mut whole).await.unwrap(), size);

    // A small cache keeps what was used last.
    drop(cache);
    let small = Cache::open(&c.folder.path().join("cache"), CHUNK_SIZE).unwrap();
    drop(small);
    let mut left = 0;
    for version in std::fs::read_dir(c.folder.path().join("cache")).unwrap() {
        left += std::fs::read_dir(version.unwrap().path()).unwrap().map(|p| p.unwrap().metadata().unwrap().len()).sum::<u64>();
    }
    assert!(left <= CHUNK_SIZE);
}
