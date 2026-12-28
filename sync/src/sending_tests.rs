//! Tests of what is changed here, and how it gets to the server.

use std::collections::{HashMap, HashSet};

use super::store::unsent;
use super::testing::Computer;
use super::{Error, Result, Unsent};

impl Computer {
    async fn folder_of<'a>(&self, path: &'a str) -> Result<(u64, &'a str)> {
        let (folder, name) = path.rsplit_once('/').unwrap();
        Ok((self.number(folder).await?.unwrap(), name))
    }

    /// Saves a file as `echo >` does: it is made or emptied, and then written.
    async fn write(&self, path: &str, content: &str) -> Result<()> {
        let (folder, name) = self.folder_of(path).await?;
        let number = match self.sync.child(Some(folder), name).await {
            Ok(entry) => {
                self.sync.open_file(entry.number, true)?;
                self.sync.resize(entry.number, 0).await?;
                entry.number
            }
            Err(Error::Gone) => self.sync.create_file(folder, name).await?.number,
            Err(e) => return Err(e),
        };
        let written = self.sync.write(number, 0, content.as_bytes()).await;
        self.sync.close_file(number, true);
        written
    }

    pub async fn read(&self, path: &str) -> Result<String> {
        let number = self.number(path).await?.unwrap();
        self.sync.open_file(number, false)?;
        let mut buffer = vec![0; 1000];
        let read = self.sync.read(number, 0, &mut buffer).await;
        self.sync.close_file(number, false);
        buffer.truncate(read?);
        Ok(String::from_utf8(buffer).unwrap())
    }

    async fn mv(&self, from: &str, to: &str) -> Result<()> {
        self.sync.rename(self.folder_of(from).await?, self.folder_of(to).await?, true).await
    }

    async fn rm(&self, path: &str) -> Result<()> {
        let (folder, name) = self.folder_of(path).await?;
        self.sync.delete(folder, name).await
    }

    async fn mkdir(&self, path: &str) -> Result<()> {
        let (folder, name) = self.folder_of(path).await?;
        self.sync.create_folder(folder, name).await.map(|_| ())
    }

    async fn send(&self) {
        self.sync.send_soon();
        self.sync.send().await;
    }

    fn unsent(&self) -> Vec<Unsent> {
        unsent(&self.folder.path().join("state")).unwrap()
    }

    /// What the server has under a path: the ID, and the contents of a file.
    fn there(&self, path: &str) -> Option<(String, String)> {
        self.server(|w| {
            let mut names = path.split('/');
            let mut id = names.next().unwrap().to_string();
            for name in names {
                let mut same = w.contents(&id).into_iter().filter(|i| i.name == name);
                id = same.next()?.id;
                assert!(same.next().is_none(), "there are two {path}");
            }
            let content = w.items[&id].item.file.as_ref().map(|(version, _)| String::from_utf8(w.contents[version].clone()).unwrap());
            Some((id, content.unwrap_or_default()))
        })
    }

    fn has(&self, path: &str, id: &str, content: &str) {
        assert_eq!(self.there(path), Some((id.into(), content.into())), "{path}");
    }
}

#[tokio::test]
async fn everything_works_offline_and_arrives_later() {
    let mut c = Computer::new();
    c.ls("drive/a/b").await.unwrap();
    c.read("drive/a/one").await.unwrap();
    c.requests();
    c.server(|w| w.offline = true);
    c.mkdir("drive/new").await.unwrap();
    c.mkdir("drive/new/inner").await.unwrap();
    c.write("drive/new/inner/file", "hello").await.unwrap();
    c.write("drive/a/one", "changed").await.unwrap();
    c.mv("drive/two", "drive/new/deux").await.unwrap();
    c.rm("drive/a/b/deep").await.unwrap();
    c.rm("drive/a/b").await.unwrap();
    assert_eq!(c.ls("drive").await.unwrap(), ["a", "new"]);
    assert_eq!(c.ls("drive/new").await.unwrap(), ["deux", "inner"]);
    assert_eq!(c.read("drive/new/inner/file").await.unwrap(), "hello");
    c.send().await;
    assert_eq!(c.unsent().len(), 7);
    c.restart();
    c.send().await;
    assert_eq!((c.read("drive/a/one").await.unwrap(), c.unsent().len()), ("changed".into(), 7), "a restart loses nothing");

    c.server(|w| w.offline = false);
    let number = c.number("drive/new/inner/file").await.unwrap();
    c.requests();
    c.send().await;
    assert_eq!(c.unsent(), []);
    assert_eq!(c.there("drive/new/inner/file").unwrap().1, "hello");
    c.has("drive/a/one", "one", "changed");
    c.has("drive/new/deux", "two", "22");
    assert!(c.there("drive/a/b").is_none());
    assert_eq!(c.requests().iter().filter(|r| *r == "trash").count(), 1, "the folder goes with what is in it");
    c.sync.refresh().await.unwrap();
    assert_eq!(c.number("drive/new/inner/file").await.unwrap(), number, "it stays the same for who has it open");
    c.server(|w| w.offline = true);
    assert_eq!(c.read("drive/new/inner/file").await.unwrap(), "hello", "what was saved here needs no download");
}

#[tokio::test]
async fn a_file_keeps_its_identity_however_a_program_saves() {
    let c = Computer::new();
    // A new file over the old one.
    c.write("drive/a/one.new", "2").await.unwrap();
    c.mv("drive/a/one.new", "drive/a/one").await.unwrap();
    c.send().await;
    c.has("drive/a/one", "one", "2");
    // The old file out of the way, a new one, and the old one deleted.
    c.mv("drive/a/one", "drive/a/one~").await.unwrap();
    c.write("drive/a/one", "3").await.unwrap();
    c.rm("drive/a/one~").await.unwrap();
    c.send().await;
    c.has("drive/a/one", "one", "3");
    assert_eq!(c.server(|w| w.contents("a").len()), 2);
    // Something that programs only have while they work.
    c.write("drive/a/.one.swp", "x").await.unwrap();
    c.send().await;
    assert_eq!(c.server(|w| w.contents("a").len()), 2);
    assert_eq!((c.unsent(), c.read("drive/a/.one.swp").await.unwrap()), (vec![], "x".into()));
}

#[tokio::test]
async fn a_lost_answer_makes_no_twins() {
    let c = Computer::new();
    c.write("drive/a/new", "1").await.unwrap();
    c.mkdir("drive/a/folder").await.unwrap();
    c.server(|w| w.lose = 2);
    c.send().await;
    assert_eq!(c.unsent().len(), 2);
    // The feed may tell of them first.
    c.sync.refresh().await.unwrap();
    c.write("drive/a/new", "2").await.unwrap();
    c.send().await;
    assert_eq!(c.there("drive/a/new").unwrap().1, "2");
    assert!(c.there("drive/a/folder").is_some());
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "folder", "new", "one"]);

    // The same, but it was deleted here before that was known.
    c.write("drive/a/gone", "x").await.unwrap();
    c.server(|w| w.lose = 1);
    c.send().await;
    c.rm("drive/a/gone").await.unwrap();
    c.send().await;
    assert_eq!((c.there("drive/a/gone"), c.unsent()), (None, vec![]));
}

#[tokio::test]
async fn what_the_server_refuses_is_put_back_and_contents_stay() {
    let c = Computer::new();
    c.ls("drive/a").await.unwrap();
    c.server(|w| w.refuse = vec!["one".into(), "b".into(), "no".into()]);
    c.mv("drive/a/one", "drive/uno").await.unwrap();
    c.rm("drive/a/b").await.unwrap_err(); // it is not empty
    c.ls("drive/a/b").await.unwrap();
    c.mv("drive/a/b", "drive/a/c").await.unwrap();
    c.write("drive/no", "mine").await.unwrap();
    c.send().await;
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "one"]);
    assert_eq!(c.read("drive/no").await.unwrap(), "mine");
    assert!(c.unsent().iter().all(|u| u.problem.as_deref() == Some("not allowed")) && c.unsent().len() == 3);

    c.write("drive/a/one", "changed").await.unwrap();
    c.send().await;
    assert_eq!(c.read("drive/a/one").await.unwrap(), "changed");
    c.server(|w| w.refuse.clear());
    c.write("drive/a/one", "changed more").await.unwrap();
    c.write("drive/no", "mine too").await.unwrap();
    c.send().await;
    c.has("drive/a/one", "one", "changed more");
    assert_eq!(c.there("drive/no").unwrap().1, "mine too");
}

#[tokio::test]
async fn a_folder_goes_only_after_what_was_moved_out_of_it() {
    let c = Computer::new();
    c.ls("drive/a/b").await.unwrap();
    c.server(|w| w.refuse = vec!["deep".into()]);
    c.mv("drive/a/b/deep", "drive/deep").await.unwrap();
    c.rm("drive/a/b").await.unwrap();
    c.send().await;
    assert_eq!(c.ls("drive/a/b").await.unwrap(), ["deep"], "it could not leave, so the folder stays");
    c.has("drive/a/b/deep", "deep", "deep");

    c.server(|w| w.refuse.clear());
    c.rm("drive/a/b").await.unwrap_err();
    c.mv("drive/a/b/deep", "drive/deep").await.unwrap();
    c.rm("drive/a/b").await.unwrap();
    c.server(|w| w.delays = vec![50]); // the move takes longer than the deletion would
    c.send().await;
    c.has("drive/deep", "deep", "deep");
    assert!(c.there("drive/a/b").is_none());
}

#[tokio::test]
async fn an_old_answer_does_not_undo_what_the_feed_said() {
    let c = Computer::new();
    c.ls("drive/a").await.unwrap();
    c.mv("drive/a/one", "drive/a/mine").await.unwrap();
    // Somebody renames it right after, and the feed says so before our answer arrives.
    c.during("rename", |w| w.rename("one", "theirs"));
    c.server(|w| w.delays = vec![3, 3, 3, 100]);
    tokio::join!(c.send(), async {
        while c.server(|w| w.during.is_some()) {
            tokio::task::yield_now().await;
        }
        c.sync.refresh().await.unwrap();
    });
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "theirs"]);
}

#[tokio::test]
async fn both_change_a_file_and_the_last_one_counts() {
    let c = Computer::new();
    c.read("drive/a/one").await.unwrap();
    c.write("drive/a/one", "mine").await.unwrap();
    c.server(|w| w.save("one", b"theirs".into()));
    c.sync.refresh().await.unwrap();
    assert_eq!(c.read("drive/a/one").await.unwrap(), "mine");
    c.send().await;
    c.has("drive/a/one", "one", "mine");
    assert!(c.server(|w| w.contents.values().any(|v| v == b"theirs")), "the other one is in the history");

    // Somebody saves while a program has the file open and writes after that.
    let number = c.number("drive/a/one").await.unwrap().unwrap();
    c.sync.open_file(number, true).unwrap();
    c.server(|w| w.save("one", b"theirs again".into()));
    c.sync.refresh().await.unwrap();
    c.sync.write(number, 4, b" too").await.unwrap();
    c.sync.close_file(number, true);
    c.send().await;
    c.has("drive/a/one", "one", "mine too");
    assert_eq!(c.read("drive/a/one").await.unwrap(), "mine too");
}

#[tokio::test]
async fn a_change_survives_that_others_delete_the_file() {
    let c = Computer::new();
    c.write("drive/a/one", "mine").await.unwrap();
    c.write("drive/a/b/deep", "deeper").await.unwrap();
    c.write("drive/a/b/new", "new").await.unwrap();
    c.server(|w| {
        w.trash("one", true);
        w.trash("a", true);
        w.purge("b");
    });
    c.sync.refresh().await.unwrap();
    assert_eq!(c.ls("drive").await.unwrap(), ["deep", "new", "one", "two"]);
    c.send().await;
    c.has("drive/one", "one", "mine");
    assert_eq!(c.there("drive/deep").unwrap().1, "deeper");
    assert_eq!(c.there("drive/new").unwrap().1, "new");
    c.sync.refresh().await.unwrap();
    assert_eq!((c.ls("drive").await.unwrap().len(), c.unsent()), (4, vec![]));

    // Nothing is left to put it in.
    c.write("drive/two", "mine").await.unwrap();
    c.server(|w| w.purge("drive"));
    c.sync.refresh().await.unwrap();
    assert_eq!(std::fs::read_to_string(c.folder.path().join("rescue/two")).unwrap(), "mine");
}

#[tokio::test]
async fn a_file_that_changes_while_it_is_sent_is_sent_again() {
    let c = Computer::new();
    c.write("drive/a/one", "a long text that takes a while").await.unwrap();
    let number = c.number("drive/a/one").await.unwrap().unwrap();
    c.sync.open_file(number, true).unwrap();
    tokio::join!(c.send(), async {
        for _ in 0..4 {
            tokio::task::yield_now().await;
        }
        c.sync.write(number, 0, b"A LONG TEXT THAT TAKES A WHILE").await.unwrap();
    });
    c.send().await;
    c.has("drive/a/one", "one", "A LONG TEXT THAT TAKES A WHILE");
    assert!(!c.server(|w| w.contents.values().any(|v| v.starts_with(b"a long") && !v.ends_with(b"while"))), "never a mix");
    assert_eq!(c.unsent().len(), 1, "it is still open");
    c.sync.close_file(number, true);
    c.send().await;
    assert_eq!(c.unsent(), []);
}

#[tokio::test]
async fn deleted_files_stay_for_who_has_them_open() {
    let c = Computer::new();
    c.ls("drive/a").await.unwrap();
    let number = c.number("drive/a/one").await.unwrap().unwrap();
    c.sync.open_file(number, true).unwrap();
    c.rm("drive/a/one").await.unwrap();
    c.sync.write(number, 1, b"23").await.unwrap();
    let mut buffer = [0; 3];
    c.sync.read(number, 0, &mut buffer).await.unwrap();
    assert_eq!((&buffer, c.sync.entry(number).unwrap().size), (b"123", 3));
    c.sync.close_file(number, true);
    c.send().await;
    assert!(c.there("drive/a/one").is_none() && c.sync.entry(number).is_err());
    assert_eq!(c.unsent(), []);
}

/// Two sides change everything, and the connection is bad. In the end, both have the same, and
/// nothing that was written here is lost.
#[tokio::test]
async fn random_changes_on_both_sides() {
    for seed in 1..=150u64 {
        let c = Computer::new();
        let mut state = seed.wrapping_mul(0x9E37_79B9_7F4A_7C15);
        let mut random = move |n: usize| {
            state ^= state << 13;
            state ^= state >> 7;
            state ^= state << 17;
            (state % n as u64) as usize
        };
        c.server(|w| w.delays = (0..10_000).map(|_| [0, 3, 40][random(3)]).collect());
        let (mut other, mut third) = (random, random);
        // What was written last to each file that wasn't deleted here.
        let mut written: HashMap<u64, String> = HashMap::new();
        let here = async {
            for step in 0..60 {
                // A random folder, and something in it.
                let Ok(mut inside) = c.sync.children(None).await else { continue };
                let mut folder = inside.pop().unwrap().number;
                for _ in 0..random(4) {
                    let Ok(inside) = c.sync.children(Some(folder)).await else { break };
                    let folders: Vec<_> = inside.iter().filter(|e| e.is_folder).collect();
                    if !folders.is_empty() {
                        folder = folders[random(folders.len())].number;
                    }
                }
                let Ok(inside) = c.sync.children(Some(folder)).await else { continue };
                let some = (!inside.is_empty()).then(|| inside[random(inside.len())].clone());
                let content = format!("text {step}");
                // Each may fail, because the other side is at it too.
                match (random(8), some) {
                    (0, _) => drop(c.sync.create_folder(folder, &format!("mine{step}")).await),
                    (1 | 2, _) => {
                        if let Ok(new) = c.sync.create_file(folder, ["same", "new", "x"][random(3)]).await {
                            c.sync.write(new.number, 0, content.as_bytes()).await.unwrap();
                            c.sync.close_file(new.number, true);
                            written.insert(new.number, content);
                        }
                    }
                    (3 | 4, Some(file)) if !file.is_folder && c.sync.open_file(file.number, true).is_ok() => {
                        if c.sync.resize(file.number, 0).await.is_ok() && c.sync.write(file.number, 0, content.as_bytes()).await.is_ok() {
                            written.insert(file.number, content);
                        }
                        c.sync.close_file(file.number, true);
                    }
                    (5, Some(item)) => {
                        if c.sync.delete(folder, &item.name).await.is_ok() {
                            written.remove(&item.number);
                        }
                    }
                    (6 | 7, Some(item)) => {
                        let Ok(drives) = c.sync.children(None).await else { continue };
                        let to = if random(2) == 0 { folder } else { drives[0].number };
                        let name = [item.name.as_str(), "same", "moved"][random(3)];
                        let replaced = c.sync.child(Some(to), name).await.ok().filter(|r| r.number != item.number);
                        if item.number != to && c.sync.rename((folder, &item.name), (to, name), true).await.is_ok() && let Some(replaced) = replaced {
                            written.remove(&replaced.number);
                        }
                    }
                    _ => {}
                }
                for _ in 0..random(12) {
                    tokio::task::yield_now().await;
                }
            }
            written
        };
        let elsewhere = async {
            for step in 0..50 {
                c.server(|w| {
                    w.offline = step < 45 && other(5) == 0;
                    w.lose = usize::from(other(6) == 0);
                    let ids: Vec<String> = w.items.keys().cloned().collect();
                    let id = ids[other(ids.len())].clone();
                    let folders: Vec<&String> = ids.iter().filter(|i| w.items[*i].item.file.is_none() && w.is_there(i)).collect();
                    let folder = folders[other(folders.len())].clone();
                    match other(9) {
                        0 => w.add(&format!("folder{step}"), &folder, None),
                        1 => w.add(&format!("file{step}"), &folder, Some("x")),
                        _ if id == "drive" => {}
                        2 => w.rename(&id, ["same", "other"][other(2)]),
                        3 | 4 if w.is_there(&id) && !w.chain(&folder).contains(&id) => w.move_to(&id, &folder),
                        5 => w.trash(&id, true),
                        6 => w.trash(&id, false),
                        7 if w.items[&id].trashed => w.purge(&id),
                        8 if w.items[&id].item.file.is_some() => w.save(&id, format!("theirs {step}").into()),
                        _ => {}
                    }
                });
                for _ in 0..other(30) {
                    tokio::task::yield_now().await;
                }
            }
        };
        let sync = async {
            for _ in 0..30 {
                let _ = c.sync.refresh().await;
                c.send().await;
                for _ in 0..third(10) {
                    tokio::task::yield_now().await;
                }
            }
        };
        let (written, (), ()) = tokio::join!(here, elsewhere, sync);
        c.server(|w| (w.offline, w.lose) = (false, 0));
        for _ in 0..4 {
            c.sync.refresh().await.unwrap();
            c.send().await;
        }
        assert_eq!(c.unsent(), [], "seed {seed}");

        let saved: HashSet<String> = c.server(|w| w.contents.values().map(|v| String::from_utf8(v.clone()).unwrap()).collect());
        for content in written.values() {
            assert!(saved.contains(content), "seed {seed}: {content} is lost");
        }
        let mut open = vec![(None, None)];
        while let Some((number, id)) = open.pop() {
            let mut shown = HashSet::new();
            let mut known = Vec::new();
            for entry in c.sync.children(number).await.unwrap() {
                assert!(shown.insert(entry.name.clone()), "seed {seed}: two are called {}", entry.name);
                known.push((entry.id.clone(), entry.version.clone()));
                if entry.is_folder {
                    open.push((Some(entry.number), Some(entry.id)));
                }
            }
            known.sort();
            let mut there: Vec<_> = match &id {
                Some(id) => c.server(|w| w.contents(id)),
                None => c.server(|w| vec![w.items["drive"].item.clone()]),
            };
            there.sort_by(|a, b| a.id.cmp(&b.id));
            let there: Vec<_> = there.into_iter().map(|i| (i.id, i.file.map(|f| f.0))).collect();
            assert_eq!(known, there, "seed {seed}, folder {id:?}");
        }
    }
}
