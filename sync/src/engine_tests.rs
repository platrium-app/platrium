//! Tests of what is shown, while things change on the server.

use std::sync::Arc;

use platrium_sdk::CHUNK_SIZE;

use super::Error;
use super::cache::Cache;
use super::keeping::Keeping;
use super::testing::Computer;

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
    c.restart();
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
                    let folders: Vec<_> = inside.into_iter().filter(|e| e.is_folder).collect();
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
                if entry.is_folder {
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

#[tokio::test]
async fn contents_are_cached_in_pieces() {
    let c = Computer::new();
    let size = 3 * CHUNK_SIZE as usize + 10;
    let content: Vec<u8> = (0..size).map(|i| (i * 7 + i / 1000) as u8).collect();
    let content_there = content.clone();
    c.server(|w| w.save("two", content_there));
    let old = c.number("drive/two").await.unwrap().unwrap();
    c.sync.open_file(old, false).unwrap();

    // Across a border, and past the end.
    let mut buffer = vec![0; 100];
    let border = CHUNK_SIZE - 50;
    assert_eq!(c.sync.read(old, border, &mut buffer).await.unwrap(), 100);
    assert_eq!(buffer, content[border as usize..border as usize + 100]);
    assert_eq!(c.sync.read(old, size as u64 - 5, &mut buffer).await.unwrap(), 5);
    assert_eq!(buffer[..5], content[size - 5..]);
    assert_eq!(c.sync.read(old, size as u64 + 5, &mut buffer).await.unwrap(), 0);

    // Somebody saves. An open file stays as it was, and a new one has the new contents.
    c.server(|w| w.save("two", b"new".into()));
    c.sync.refresh().await.unwrap();
    let mut whole = vec![0; size];
    assert_eq!(c.sync.read(old, 0, &mut whole).await.unwrap(), size);
    assert!(whole == content);
    assert_eq!(c.sync.entry(old).unwrap().size, size as u64);
    let new = c.number("drive/two").await.unwrap().unwrap();
    c.sync.open_file(new, false).unwrap();
    assert_eq!(c.sync.read(new, 0, &mut buffer).await.unwrap(), 3);
    c.sync.close_file(new, false);

    // Offline, what was read is there.
    c.server(|w| w.offline = true);
    c.sync.open_file(new, false).unwrap();
    assert_eq!(c.sync.read(new, 0, &mut buffer).await.unwrap(), 3);
    c.sync.close_file(old, false);
    assert_eq!(c.sync.entry(old), Err(Error::Gone));

    // A small cache keeps what was used last.
    drop(Cache::open(&c.folder.path().join("cache"), CHUNK_SIZE).unwrap());
    let mut left = 0;
    for version in std::fs::read_dir(c.folder.path().join("cache")).unwrap() {
        left += std::fs::read_dir(version.unwrap().path()).unwrap().map(|p| p.unwrap().metadata().unwrap().len()).sum::<u64>();
    }
    assert!(left <= CHUNK_SIZE);
}

#[tokio::test]
async fn what_is_kept_is_all_there_offline() {
    let c = Computer::new();
    let (ids, progress) = (["a".to_string()], Keeping::default());
    c.sync.keep(&ids, &progress).await.unwrap();
    c.server(|w| w.offline = true);
    assert_eq!(c.ls("drive/a/b").await.unwrap(), ["deep"], "also what nobody opened");
    c.read("drive/a/one").await.unwrap();
    assert!(c.read("drive/two").await.is_err());

    c.server(|w| {
        w.offline = false;
        w.save("one", b"newer".into());
    });
    c.sync.refresh().await.unwrap();
    c.sync.keep(&ids, &progress).await.unwrap();
    c.server(|w| w.offline = true);
    assert_eq!(c.read("drive/a/one").await.unwrap(), "newer");
    assert_eq!(progress.missing.load(std::sync::atomic::Ordering::Relaxed), 0);
}

#[test]
fn what_is_kept_does_not_make_room() {
    let folder = tempfile::tempdir().unwrap();
    let cache = Cache::open(folder.path(), 10).unwrap();
    cache.set_kept(&["kept"].into()).unwrap();
    let piece = |version: &str| folder.path().join(version).join("0");
    std::fs::write(piece("kept"), [0; 100]).unwrap();
    let cache = Cache::open(folder.path(), 10).unwrap();
    assert!(piece("kept").exists());
    assert!(cache.missing("kept", 100).is_empty());
    assert_eq!(cache.missing("kept", CHUNK_SIZE + 1), [1]);
    cache.set_kept(&[].into()).unwrap();
    assert!(!piece("kept").exists());
}
