//! Tests of the folder that Explorer shows, with the real Windows and files that are made up here.
#![cfg(windows)]

use std::collections::HashMap;
use std::fs;
use std::io::ErrorKind;
use std::os::windows::fs::MetadataExt;
use std::os::windows::process::CommandExt;
use std::path::Path;
use std::process::{Command, Output};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};

use futures::FutureExt;
use futures::future::BoxFuture;
use platrium::explorer::{self, Contents, Explorer};
use platrium_sync::{Entry, Error, Rights, Version};
use tempfile::TempDir;

/// What Windows says about a file that has to be fetched.
const NOT_HERE: u32 = 0x0040_0000;

/// By their folder: what is in it. And the contents, by version.
#[derive(Default)]
struct Made {
    folders: Mutex<HashMap<String, Vec<Entry>>>,
    contents: Mutex<HashMap<String, Vec<u8>>>,
    fetched: Arc<AtomicU64>,
}

impl Contents for Made {
    fn children<'a>(&'a self, folder: Option<&'a str>) -> BoxFuture<'a, platrium_sync::Result<Vec<Entry>>> {
        let found = self.folders.lock().unwrap().get(folder.unwrap_or_default()).cloned();
        async move { found.ok_or(Error::Gone) }.boxed()
    }

    fn version(&self, _: &str, version: &str, _: u64) -> Version {
        let content = self.contents.lock().unwrap().get(version).cloned();
        let fetched = self.fetched.clone();
        Arc::new(move |offset, length| {
            let part = content.as_ref().map(|c| c[offset as usize..c.len().min(offset as usize + length)].to_vec());
            fetched.fetch_add(part.as_ref().map_or(0, Vec::len) as u64, Ordering::SeqCst);
            async move { part.ok_or(Error::Failed("offline".into())) }.boxed()
        })
    }
}

impl Made {
    fn entry(id: &str, name: &str, version: Option<(&str, usize)>) -> Entry {
        Entry {
            number: 1,
            id: id.into(),
            name: name.into(),
            is_folder: version.is_none(),
            is_drive: false,
            version: version.map(|(version, _)| version.into()),
            size: version.map_or(0, |(_, size)| size as u64),
            created: 1_700_000_000_000,
            updated: 1_700_000_000_000 + version.map_or(0, |(_, size)| size as i64 * 1000),
            rights: Rights(0),
        }
    }

    fn has(&self, folder: &str, files: &[(&str, &str, &str, &[u8])], folders: &[(&str, &str)]) {
        let mut entries: Vec<_> = folders.iter().map(|(id, name)| Self::entry(id, name, None)).collect();
        for (id, name, version, content) in files {
            entries.push(Self::entry(id, name, Some((version, content.len()))));
            self.contents.lock().unwrap().insert(version.to_string(), content.to_vec());
        }
        self.folders.lock().unwrap().insert(folder.into(), entries);
        for (id, _) in folders {
            self.folders.lock().unwrap().entry(id.to_string()).or_default();
        }
    }
}

struct Test {
    home: TempDir,
    made: Arc<Made>,
    explorer: Option<Explorer>,
}

impl Test {
    fn start(made: Made) -> Self {
        let mut test = Self { home: tempfile::tempdir().unwrap(), made: Arc::new(made), explorer: None };
        test.connect();
        test
    }

    fn connect(&mut self) {
        self.explorer = None;
        self.explorer = Some(Explorer::start(&self.home.path().join("root"), &self.home.path().join("record"), self.made.clone()).unwrap());
    }

    async fn refresh(&self) -> Vec<String> {
        self.explorer.as_ref().unwrap().refresh().await.unwrap()
    }

    /// Runs something in another program, as we can't be the one who looks. `%R%` is the folder.
    async fn cmd(&self, command: &str) -> Output {
        let (root, command) = (self.home.path().join("root"), command.to_string());
        tokio::task::spawn_blocking(move || Command::new("cmd").raw_arg(format!("/d /c \"{command}\"")).env("R", root).output().unwrap()).await.unwrap()
    }

    async fn names(&self, folder: &str) -> Vec<String> {
        let output = self.cmd(&format!("dir /b /a \"%R%\\{folder}\"")).await;
        String::from_utf8(output.stdout).unwrap().lines().map(Into::into).collect()
    }

    async fn read(&self, file: &str) -> Vec<u8> {
        self.cmd(&format!("type \"%R%\\{file}\"")).await.stdout
    }

    fn is_here(&self, file: &str) -> bool {
        fs::symlink_metadata(self.home.path().join("root").join(file)).unwrap().file_attributes() & NOT_HERE == 0
    }
}

impl Drop for Test {
    fn drop(&mut self) {
        self.explorer = None;
        let _ = explorer::remove(&self.home.path().join("root"), &self.home.path().join("record"));
    }
}

fn plans() -> Made {
    let made = Made::default();
    made.has("", &[], &[("drive", "My Drive")]);
    made.has("drive", &[("1", "Ideas.txt", "v1", b"One idea")], &[("plans", "Plans"), ("empty", "Empty")]);
    made.has("plans", &[("2", "What?.txt", "w1", b"Something")], &[]);
    made
}

#[tokio::test(flavor = "multi_thread")]
async fn files_come_when_somebody_opens_them() {
    let test = Test::start(plans());
    assert!(test.refresh().await.is_empty());
    assert_eq!(test.names("").await, ["My Drive"]);
    assert_eq!(test.names("My Drive").await, ["Empty", "Ideas.txt", "Plans"]);
    assert_eq!(test.names("My Drive\\Plans").await, ["What_.txt"]);
    assert!(test.names("My Drive\\Empty").await.is_empty());
    assert!(!test.is_here("My Drive/Ideas.txt"));
    assert_eq!(test.made.fetched.load(Ordering::SeqCst), 0);

    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"One idea");
    assert!(test.is_here("My Drive/Ideas.txt"));
    let fetched = test.made.fetched.load(Ordering::SeqCst);
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"One idea");
    assert_eq!(test.made.fetched.load(Ordering::SeqCst), fetched);
}

#[tokio::test(flavor = "multi_thread")]
async fn a_large_file_is_complete() {
    let made = plans();
    let large: Vec<u8> = (0..5_000_123u32).map(|i| (i.wrapping_mul(2_654_435_761) >> 24) as u8).collect();
    made.has("drive", &[("3", "Large.bin", "l1", &large)], &[]);
    let test = Test::start(made);
    test.refresh().await;
    test.names("My Drive").await;
    let copy = test.home.path().join("copy");
    assert!(test.cmd(&format!("copy /b \"%R%\\My Drive\\Large.bin\" \"{}\"", copy.display())).await.status.success());
    assert!(fs::read(copy).unwrap() == large);
}

#[tokio::test(flavor = "multi_thread")]
async fn changes_on_the_server_arrive_also_after_a_restart() {
    let mut test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.names("My Drive\\Plans").await;
    test.read("My Drive\\Ideas.txt").await;

    // One has a new version, the folder has a new name, and there is a new file in it.
    test.made.has("drive", &[("1", "Ideas.txt", "v2", b"Two ideas now")], &[("plans", "Old plans")]);
    test.made.has("plans", &[("2", "What?.txt", "w1", b"Something"), ("4", "New.txt", "n1", b"New")], &[]);
    test.connect();
    assert_eq!(test.refresh().await, Vec::<String>::new());
    assert_eq!(test.names("My Drive").await, ["Ideas.txt", "Old plans"]);
    assert_eq!(test.names("My Drive\\Old plans").await, ["New.txt", "What_.txt"]);
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"Two ideas now");
    assert_eq!(test.read("My Drive\\Old plans\\New.txt").await, b"New");

    test.made.has("drive", &[], &[]);
    assert_eq!(test.refresh().await, Vec::<String>::new());
    assert!(test.names("My Drive").await.is_empty());
}

#[tokio::test(flavor = "multi_thread")]
async fn files_from_the_server_can_only_be_read() {
    let test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.cmd("echo more>>\"%R%\\My Drive\\Ideas.txt\"").await;
    test.cmd("del /f \"%R%\\My Drive\\Ideas.txt\"").await;
    test.cmd("ren \"%R%\\My Drive\\Ideas.txt\" Other.txt").await;
    test.cmd("rd /s /q \"%R%\\My Drive\\Plans\"").await;
    assert_eq!(test.names("My Drive").await, ["Empty", "Ideas.txt", "Plans"]);
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"One idea");
}

#[tokio::test(flavor = "multi_thread")]
async fn files_of_the_user_stay() {
    let mut test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.names("My Drive\\Plans").await;
    test.cmd("echo mine>\"%R%\\My Drive\\Plans\\Notes.txt\"").await;
    test.made.has("drive", &[], &[]);
    test.refresh().await;
    assert_eq!(test.names("My Drive\\Plans").await, ["Notes.txt"]);

    // The same when somebody signs out.
    test.explorer = None;
    let root = test.home.path().join("root");
    explorer::remove(&root, &test.home.path().join("record")).unwrap();
    assert_eq!(fs::read(root.join("My Drive/Plans/Notes.txt")).unwrap(), b"mine\r\n");
}

#[tokio::test(flavor = "multi_thread")]
async fn nothing_is_left_after_signing_out() {
    let mut test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.read("My Drive\\Ideas.txt").await;
    test.explorer = None;
    let root = test.home.path().join("root");
    explorer::remove(&root, &test.home.path().join("record")).unwrap();
    assert_eq!(fs::metadata(root).unwrap_err().kind(), ErrorKind::NotFound);
}

#[tokio::test(flavor = "multi_thread")]
async fn a_file_that_can_not_be_downloaded_gives_an_error() {
    let test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.made.contents.lock().unwrap().clear();
    let output = test.cmd("type \"%R%\\My Drive\\Ideas.txt\"").await;
    assert!(output.stdout.is_empty() && !output.stderr.is_empty());
    assert!(Path::new(&test.home.path().join("root/My Drive/Ideas.txt")).exists());
}
