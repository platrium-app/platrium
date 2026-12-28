//! Tests of changes that a system tells of afterwards, because it keeps files on its own disk.

use std::fs::File;
use std::io::Write;

use super::testing::Computer;
use super::{Entry, Error, Rights, Staged};

impl Computer {
    fn staged(&self, content: &str) -> Staged {
        let path = self.folder.path().join("changed");
        File::create(&path).unwrap().write_all(content.as_bytes()).unwrap();
        self.sync.stage(&mut File::open(path).unwrap()).unwrap()
    }

    async fn entry(&self, folder: &str, name: &str) -> Entry {
        self.sync.children_of(Some(folder)).await.unwrap().into_iter().find(|e| e.name == name).unwrap()
    }

    async fn send_now(&self) {
        self.sync.send_soon();
        self.sync.send().await;
    }

    fn contents_waiting(&self) -> usize {
        std::fs::read_dir(self.folder.path().join("state/contents")).unwrap().count()
    }
}

#[tokio::test]
async fn new_folders_and_files_get_their_ids_later() {
    let c = Computer::new();
    c.ls("drive").await.unwrap();
    let folder = c.sync.add("drive", "new", None).unwrap();
    let file = c.sync.add(&folder.id, "file", Some(c.staged("hello"))).unwrap();
    assert!(folder.is_unsent && file.is_unsent && file.version.is_none());
    // The same again, after it was interrupted.
    assert_eq!(c.sync.add(&folder.id, "file", Some(c.staged("hello!"))).unwrap().id, file.id);
    let clock = c.sync.clock();
    c.send_now().await;
    c.send_now().await;
    assert!(c.sync.clock() > clock);
    let sent = c.entry("drive", "new").await;
    assert_eq!((sent.key, sent.is_unsent), (folder.key, false));
    let sent_file = c.entry(&sent.id, "file").await;
    assert_eq!((sent_file.key, sent_file.is_unsent, sent_file.size), (file.key, false, 6));
    assert!(sent_file.id != file.id && !c.sync.knows(&file.id));
    assert_eq!(sent_file.updated, file.updated.max(sent_file.updated));
    assert_eq!(c.read("drive/new/file").await.unwrap(), "hello!");
    assert_eq!(c.contents_waiting(), 0);
}

#[tokio::test]
async fn a_file_can_be_saved_moved_and_renamed_at_once() {
    let c = Computer::new();
    c.ls("drive/a/b").await.unwrap();
    let version = c.entry("drive", "two").await.version;
    c.sync.save("two", version.as_deref(), c.staged("two!")).unwrap();
    // Something else has that name for a moment.
    c.sync.arrange("two", "a", Some("one")).unwrap();
    c.sync.delete_all("one").unwrap();
    assert_eq!(c.ls("drive/a").await.unwrap(), ["b", "one"]);
    c.send_now().await;
    let sent = c.entry("a", "one").await;
    assert_eq!((sent.id.as_str(), sent.is_unsent), ("two", false));
    assert_ne!(sent.version, version);
    assert_eq!(c.server(|w| (w.contents("a").len(), w.contents("drive").len())), (2, 1));
}

#[tokio::test]
async fn a_folder_goes_with_everything_in_it() {
    let c = Computer::new();
    // Nobody looked into b.
    c.ls("drive/a").await.unwrap();
    c.sync.add("a", "new", Some(c.staged("new"))).unwrap();
    c.sync.arrange("one", "drive", None).unwrap();
    c.sync.delete_all("a").unwrap();
    assert_eq!(c.ls("drive").await.unwrap(), ["one", "two"]);
    c.send_now().await;
    c.send_now().await;
    assert_eq!(c.ls("drive").await.unwrap(), ["one", "two"]);
    assert_eq!(c.server(|w| (w.is_there("a"), w.is_there("deep"), w.is_there("one"))), (false, false, true));
    assert_eq!(c.contents_waiting(), 0);
}

#[tokio::test]
async fn what_is_not_allowed_is_refused_at_once() {
    let c = Computer::new();
    c.server(|w| w.items.get_mut("a").unwrap().item.rights = Rights(0));
    c.server(|w| w.items.get_mut("one").unwrap().item.rights = Rights(0));
    c.ls("drive/a/b").await.unwrap();
    let is_refused = |result: super::Result<()>| assert!(matches!(result, Err(Error::Refused(_))), "{result:?}");
    is_refused(c.sync.add("a", "new", None).map(|_| ()));
    is_refused(c.sync.save("one", None, c.staged("no")));
    is_refused(c.sync.arrange("two", "a", None));
    is_refused(c.sync.arrange("one", "a", Some("uno")));
    is_refused(c.sync.delete_all("one"));
    is_refused(c.sync.arrange("drive", "drive", Some("Mine")));
    is_refused(c.sync.delete_all("drive"));
    // A folder can't end up in itself.
    is_refused(c.sync.arrange("b", "b", None));
    assert_eq!(c.sync.save("nothing", None, c.staged("no")), Err(Error::Gone));
    assert_eq!(c.contents_waiting(), 0);
}
