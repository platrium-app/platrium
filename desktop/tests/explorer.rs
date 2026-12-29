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
use std::time::Duration;

use futures::FutureExt;
use futures::future::BoxFuture;
use platrium::explorer::changes::Theirs;
use platrium::explorer::shown::{Disk, Item};
use platrium::explorer::{self, Contents, Explorer, Looked, Root};
use platrium_sync::{Entry, Error, Rights, Staged, Unsent, Version};
use tempfile::TempDir;

/// What Windows says about a file that has to be fetched.
const NOT_HERE: u32 = 0x0040_0000;

/// By their folder: what is in it. And the contents, by version.
#[derive(Default)]
struct Made {
    folders: Mutex<HashMap<String, Vec<Entry>>>,
    contents: Mutex<HashMap<String, Vec<u8>>>,
    fetched: Arc<AtomicU64>,
    next: AtomicU64,
    kept: Mutex<Vec<String>>,
    missing: AtomicU64,
    refused: Mutex<Vec<String>>,
    /// What was handed over to be sent.
    calls: Mutex<Vec<String>>,
    copies: Option<TempDir>,
}

impl Theirs for Made {
    fn epoch(&self) -> platrium_sync::Result<i64> {
        Ok(1)
    }

    fn knows(&self, id: &str) -> bool {
        self.folders.lock().unwrap().values().flatten().any(|entry| entry.id == id)
    }

    fn stage(&self, from: &mut fs::File) -> platrium_sync::Result<Staged> {
        let number = self.next.fetch_add(1, Ordering::SeqCst);
        Ok(Staged::copy(from, &self.copies.as_ref().unwrap().path().join(number.to_string()))?)
    }

    fn add(&self, folder: &str, name: &str, content: Option<Staged>) -> platrium_sync::Result<Entry> {
        let number = self.next.fetch_add(1, Ordering::SeqCst);
        let mut entry = Self::entry(&format!("local:{number}"), name, None);
        (entry.key, entry.is_unsent, entry.is_folder) = (number as i64, true, content.is_none());
        self.call(format!("add {name} to {folder}"));
        if let Some(content) = content {
            self.fill(&mut entry, &content);
        } else {
            self.folders.lock().unwrap().insert(entry.id.clone(), Vec::new());
        }
        self.folders.lock().unwrap().get_mut(folder).ok_or(Error::Gone)?.push(entry.clone());
        Ok(entry)
    }

    fn save(&self, id: &str, _: Option<&str>, content: Staged) -> platrium_sync::Result<()> {
        self.call(format!("save {id}"));
        let mut folders = self.folders.lock().unwrap();
        let entry = folders.values_mut().flatten().find(|entry| entry.id == id).ok_or(Error::Gone)?;
        self.fill(entry, &content);
        Ok(())
    }

    fn arrange(&self, id: &str, folder: &str, name: Option<&str>) -> platrium_sync::Result<()> {
        self.call(format!("arrange {id} in {folder} {}", name.unwrap_or("-")));
        let mut entry = self.take_out(id)?;
        entry.name = name.unwrap_or(&entry.name).into();
        self.folders.lock().unwrap().get_mut(folder).unwrap().push(entry);
        Ok(())
    }

    fn delete_all(&self, id: &str) -> platrium_sync::Result<()> {
        self.call(format!("delete {id}"));
        self.take_out(id).map(|_| ())
    }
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

    fn above<'a>(&'a self, id: &'a str) -> BoxFuture<'a, platrium_sync::Result<Vec<String>>> {
        let folders = self.folders.lock().unwrap();
        let folder_of = |id: &str| folders.iter().find(|(_, items)| items.iter().any(|item| item.id == id)).map(|(folder, _)| folder.clone());
        let mut above: Vec<_> = std::iter::successors(folder_of(id), |id| folder_of(id)).filter(|id| !id.is_empty()).collect();
        above.reverse();
        async move { Ok(above) }.boxed()
    }

    fn kept(&self) -> anyhow::Result<Vec<String>> {
        Ok(self.kept.lock().unwrap().clone())
    }

    fn set_kept(&self, ids: &[String]) -> anyhow::Result<()> {
        *self.kept.lock().unwrap() = ids.to_vec();
        Ok(())
    }

    fn say_refused(&self, refused: Vec<Unsent>) {
        *self.refused.lock().unwrap() = refused.into_iter().map(|unsent| unsent.path).collect();
    }

    fn say_missing(&self, files: usize, _: Option<String>) {
        self.missing.store(files as u64, Ordering::SeqCst);
    }
}

impl Made {
    fn call(&self, call: String) {
        self.calls.lock().unwrap().push(call);
    }

    fn calls(&self) -> Vec<String> {
        std::mem::take(&mut self.calls.lock().unwrap())
    }

    fn fill(&self, entry: &mut Entry, content: &Staged) {
        let version = format!("s{}", self.next.fetch_add(1, Ordering::SeqCst));
        let modified = fs::metadata(content.path()).unwrap().modified().unwrap();
        let content = fs::read(content.path()).unwrap();
        (entry.is_unsent, entry.size) = (true, content.len() as u64);
        entry.updated = modified.duration_since(std::time::UNIX_EPOCH).unwrap().as_millis() as i64;
        self.contents.lock().unwrap().insert(version.clone(), content);
        entry.version = Some(version);
    }

    fn take_out(&self, id: &str) -> platrium_sync::Result<Entry> {
        for entries in self.folders.lock().unwrap().values_mut() {
            if let Some(at) = entries.iter().position(|entry| entry.id == id) {
                return Ok(entries.remove(at));
            }
        }
        Err(Error::Gone)
    }

    /// The server gets everything, and gives new items their IDs.
    fn send(&self) {
        let mut folders = self.folders.lock().unwrap();
        let mut new = Vec::new();
        for entry in folders.values_mut().flatten() {
            entry.is_unsent = false;
            if let Some(number) = entry.id.strip_prefix("local:").map(|number| format!("n{number}")) {
                new.push((std::mem::replace(&mut entry.id, number.clone()), number));
            }
        }
        for (old, id) in new {
            if let Some(inside) = folders.remove(&old) {
                folders.insert(id, inside);
            }
        }
    }

    /// Takes the rights away from everything with these IDs.
    fn only_to_read(&self, ids: &[&str]) {
        for entry in self.folders.lock().unwrap().values_mut().flatten().filter(|entry| ids.contains(&entry.id.as_str())) {
            entry.rights = Rights(0);
        }
    }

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
            rights: Rights::ALL,
            key: 0,
            is_unsent: false,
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
        self.explorer = Some(Explorer::start(&self.home.path().join("root"), &self.home.path().join("record"), self.made.clone(), &self.account(), "Platrium test").unwrap());
    }

    fn account(&self) -> String {
        self.home.path().file_name().unwrap().to_str().unwrap().into()
    }

    fn remove(&mut self) {
        self.explorer = None;
        explorer::remove(&self.home.path().join("root"), &self.home.path().join("record"), &self.account()).unwrap();
    }

    /// Does what was chosen in Explorer, after it had the time to say so.
    async fn look(&self) {
        tokio::time::sleep(Duration::from_millis(300)).await;
        let explorer = self.explorer.as_ref().unwrap();
        for _ in 0..5 {
            assert_ne!(explorer.look(Duration::ZERO).await.unwrap(), Looked::Busy);
        }
        assert_eq!(self.refresh().await, Vec::<String>::new());
        explorer.fetch_kept().await.unwrap();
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

    /// Windows may still be busy with the end of a file when somebody has read all of it.
    async fn arrives(&self, file: &str) -> bool {
        for _ in 0..50 {
            if self.is_here(file) {
                return true;
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        false
    }

    fn is_here(&self, file: &str) -> bool {
        fs::symlink_metadata(self.home.path().join("root").join(file)).unwrap().file_attributes() & NOT_HERE == 0
    }
}

impl Test {
    /// What was noted about the files, with the state on the disk.
    fn record(&self) -> String {
        let root = Root(self.home.path().join("root"));
        let seen: Vec<_> = root.list(Path::new("My Drive")).unwrap().into_iter().map(|found| (found.name, found.seen)).collect();
        format!("{} {seen:?}", fs::read_to_string(self.home.path().join("record")).unwrap_or_default())
    }

    /// What Explorer shows as the status. Nothing for files that we have nothing to do with.
    fn is_synced(&self, file: &str) -> Option<bool> {
        Disk::mark(&Root(self.home.path().join("root")), Path::new(file)).map(|mark| mark.is_synced)
    }
}

impl Drop for Test {
    fn drop(&mut self) {
        self.explorer = None;
        let _ = explorer::remove(&self.home.path().join("root"), &self.home.path().join("record"), &self.account());
    }
}

fn plans() -> Made {
    let made = Made { next: 100.into(), copies: Some(tempfile::tempdir().unwrap()), ..Default::default() };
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
    assert!(test.arrives("My Drive/Ideas.txt").await);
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
async fn a_damaged_record_is_made_again() {
    let mut test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.names("My Drive\\Plans").await;
    test.look().await;
    test.explorer = None;
    fs::write(test.home.path().join("record"), "{").unwrap();
    test.made.has("plans", &[("2", "What?.txt", "w1", b"Something"), ("4", "New.txt", "n1", b"New")], &[]);
    test.connect();
    test.cmd("echo mine>\"%R%\\My Drive\\Plans\\Notes.txt\"").await;
    test.look().await;
    assert_eq!(test.made.calls(), ["add Notes.txt to plans"]);
    assert_eq!(test.names("My Drive").await, ["Empty", "Ideas.txt", "Plans"]);
    assert_eq!(test.names("My Drive\\Plans").await, ["New.txt", "Notes.txt", "What_.txt"]);
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"One idea");
    // The one that nobody opened before.
    test.made.has("empty", &[("5", "Late.txt", "l1", b"Late")], &[]);
    assert_eq!(test.names("My Drive\\Empty").await, ["Late.txt"]);

    // Signing out works without it too.
    test.explorer = None;
    fs::write(test.home.path().join("record"), "").unwrap();
    test.made.calls();
    test.remove();
    assert!(!test.home.path().join("root/My Drive/Ideas.txt").exists());
}

/// Only what the user may do on the server can be done here, and never something with the drives.
#[tokio::test(flavor = "multi_thread")]
async fn what_is_not_allowed_can_not_be_done() {
    let made = plans();
    made.only_to_read(&["1", "plans", "2"]);
    let test = Test::start(made);
    test.refresh().await;
    test.names("My Drive").await;
    test.names("My Drive\\Plans").await;
    test.look().await;
    for command in [
        "echo more>>\"%R%\\My Drive\\Ideas.txt\"",
        "del /f \"%R%\\My Drive\\Ideas.txt\"",
        "ren \"%R%\\My Drive\\Ideas.txt\" Other.txt",
        "move \"%R%\\My Drive\\Ideas.txt\" \"%R%\\My Drive\\Empty\"",
        "move \"%R%\\My Drive\\Ideas.txt\" \"%R%\\..\\Ideas.txt\"",
        "echo new>\"%R%\\My Drive\\Plans\\New.txt\"",
        "md \"%R%\\My Drive\\Plans\\New\"",
        "rd /s /q \"%R%\\My Drive\\Plans\"",
        "echo new>\"%R%\\New.txt\"",
        "md \"%R%\\New\"",
        "ren \"%R%\\My Drive\" \"Your Drive\"",
        "move \"%R%\\My Drive\" \"%R%\\..\\Drive\"",
    ] {
        test.cmd(command).await;
    }
    test.look().await;
    assert_eq!(test.names("").await, ["My Drive"]);
    assert_eq!(test.names("My Drive").await, ["Empty", "Ideas.txt", "Plans"]);
    assert_eq!(test.names("My Drive\\Plans").await, ["What_.txt"]);
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"One idea");
    assert_eq!(test.made.calls(), Vec::<String>::new());

    // What comes from the server still can.
    test.made.has("plans", &[("2", "What?.txt", "w1", b"Something"), ("4", "Later.txt", "n1", b"New")], &[]);
    test.look().await;
    assert_eq!(test.names("My Drive\\Plans").await, ["Later.txt", "What_.txt"]);
    test.cmd("echo new>\"%R%\\My Drive\\Plans\\New.txt\"").await;
    assert_eq!(test.names("My Drive\\Plans").await, ["Later.txt", "What_.txt"]);
}

#[tokio::test(flavor = "multi_thread")]
async fn a_change_is_sent() {
    let mut test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.look().await;
    // Nobody had it open before.
    test.cmd("echo  and more>>\"%R%\\My Drive\\Ideas.txt\"").await;
    test.look().await;
    assert_eq!(test.made.calls(), ["save 1"]);
    assert_eq!(test.is_synced("My Drive/Ideas.txt"), Some(false));
    test.made.send();
    test.look().await;
    assert_eq!(test.is_synced("My Drive/Ideas.txt"), Some(true), "{:?} {}", test.made.calls(), test.record());
    assert_eq!(test.made.contents.lock().unwrap().values().filter(|content| *content == b"One idea and more\r\n").count(), 1);

    // Its contents can go now, and come back.
    test.cmd("attrib +u \"%R%\\My Drive\\Ideas.txt\"").await;
    test.look().await;
    assert!(!test.is_here("My Drive/Ideas.txt"));
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"One idea and more\r\n");

    // It is also found if it happened while we didn't run.
    test.explorer = None;
    test.cmd("echo again>\"%R%\\My Drive\\Ideas.txt\"").await;
    test.connect();
    test.look().await;
    assert_eq!(test.made.calls(), ["save 1"]);
    test.look().await;
    assert_eq!(test.made.calls(), Vec::<String>::new());
}

#[tokio::test(flavor = "multi_thread")]
async fn new_files_and_folders_are_sent() {
    let test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.cmd("md \"%R%\\My Drive\\New\\Deep\"").await;
    test.cmd("echo hello>\"%R%\\My Drive\\New\\Deep\\File.txt\"").await;
    test.cmd("echo mine>\"%R%\\My Drive\\~$File.txt\"").await;
    test.look().await;
    assert_eq!(test.made.calls().len(), 3);
    assert_eq!(test.is_synced("My Drive/New/Deep/File.txt"), Some(false));
    test.made.send();
    test.look().await;
    assert_eq!(test.is_synced("My Drive/New/Deep/File.txt"), Some(true));
    assert_eq!(test.is_synced("My Drive/~$File.txt"), None);
    assert_eq!(test.names("My Drive\\New\\Deep").await, ["File.txt"]);

    // Then they are as any other.
    test.cmd("move \"%R%\\My Drive\\New\\Deep\\File.txt\" \"%R%\\My Drive\\Empty\\Moved.txt\"").await;
    test.cmd("rd /s /q \"%R%\\My Drive\\New\"").await;
    test.look().await;
    let calls = test.made.calls();
    assert!(calls.len() == 2 && calls[0].ends_with("in empty Moved.txt") && calls[1].starts_with("delete n"), "{calls:?}");
    assert_eq!(test.names("My Drive").await, ["Empty", "Ideas.txt", "Plans", "~$File.txt"]);
    assert_eq!(test.names("My Drive\\Empty").await, ["Moved.txt"]);
}

#[tokio::test(flavor = "multi_thread")]
async fn files_can_be_renamed_replaced_and_deleted() {
    let test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.names("My Drive\\Plans").await;
    test.cmd("ren \"%R%\\My Drive\\Ideas.txt\" Better.txt").await;
    test.cmd("ren \"%R%\\My Drive\\Plans\" Done").await;
    test.look().await;
    let mut calls = test.made.calls();
    calls.sort();
    assert_eq!(calls, ["arrange 1 in drive Better.txt", "arrange plans in drive Done"]);
    // Nothing had to be fetched for that.
    assert!(!test.is_here("My Drive/Better.txt"));

    // As many programs save.
    test.cmd("echo new>\"%R%\\My Drive\\save.tmp\"").await;
    test.cmd("move /y \"%R%\\My Drive\\save.tmp\" \"%R%\\My Drive\\Better.txt\"").await;
    test.look().await;
    assert_eq!(test.made.calls(), ["save 1"]);
    test.made.send();
    test.look().await;
    assert_eq!(test.is_synced("My Drive/Better.txt"), Some(true));
    assert_eq!(test.read("My Drive\\Better.txt").await, b"new\r\n");

    test.cmd("del \"%R%\\My Drive\\Better.txt\"").await;
    test.cmd("rd /s /q \"%R%\\My Drive\\Done\"").await;
    test.look().await;
    let mut calls = test.made.calls();
    calls.sort();
    assert_eq!(calls, ["delete 1", "delete plans"]);
    assert_eq!(test.names("My Drive").await, ["Empty"]);
}

/// Windows has more trouble with them than any other system.
#[tokio::test(flavor = "multi_thread")]
async fn difficult_names_work() {
    let made = plans();
    let long = "a long name ".repeat(7).trim().to_string();
    made.has("drive", &[("1", "con", "v1", b"1"), ("5", "a.txt", "v5", b"5"), ("6", "A.txt", "v6", b"6"), ("7", "Dr.", "v7", b"7")], &[("f1", &long)]);
    for number in 1..4 {
        made.has(&format!("f{number}"), &[], &[(&format!("f{}", number + 1), &long)]);
    }
    made.has("f4", &[("8", "Deep.txt", "v8", b"8")], &[]);
    let test = Test::start(made);
    test.refresh().await;
    let names = test.names("My Drive").await;
    let mut sorted = names.clone();
    sorted.sort();
    assert_eq!(sorted, ["A (2).txt", "Dr_", "_con", "a long name", "a.txt"].map(|name| name.replace("a long name", &long)));
    assert_eq!(test.read("My Drive\\_con").await, b"1");

    // More than 260 characters.
    let mut path = "My Drive".to_string();
    for _ in 0..4 {
        path = format!("{path}\\{long}");
        test.cmd(&format!("dir \"\\\\?\\%R%\\{path}\"")).await;
    }
    test.look().await;
    test.made.has("f4", &[("8", "Deeper.txt", "v8", b"8"), ("9", "New.txt", "v9", b"9")], &[]);
    test.look().await;
    let output = test.cmd(&format!("dir /b \"\\\\?\\%R%\\{path}\"")).await;
    assert_eq!(String::from_utf8(output.stdout).unwrap(), "Deeper.txt\r\nNew.txt\r\n");
    test.cmd(&format!("echo changed>\"\\\\?\\%R%\\{path}\\New.txt\"")).await;
    test.look().await;
    // The names that Windows needed are not sent.
    assert_eq!(test.made.calls(), ["save 9"]);
}

/// That is why we change names: Windows doesn't do it for us.
#[tokio::test(flavor = "multi_thread")]
async fn windows_does_not_change_names() {
    let test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    let root = Root(test.home.path().join("root"));
    let mut found = Vec::new();
    for name in ["What?.txt", "a:b", "con", "Dr.", "end ", "COM1.txt"] {
        let item = Item { name: name.into(), ..Item::new("drive", &Made::entry("x", name, Some(("v1", 1)))) };
        let is_made = root.create(&Path::new("My Drive").join(name), "x", &item).is_ok();
        let names = fs::read_dir(root.0.join("My Drive")).unwrap().map(|entry| entry.unwrap().file_name().into_string().unwrap());
        let new: Vec<_> = names.filter(|name| !["Empty", "Ideas.txt", "Plans"].contains(&name.as_str())).collect();
        for name in &new {
            // With this in front, Windows takes the name as it is.
            fs::remove_file(format!(r"\\?\{}\My Drive\{name}", root.0.display())).unwrap();
        }
        found.push(format!("{name}|{is_made}|{}", new.join(",")));
    }
    assert_eq!(found, ["What?.txt|false|", "a:b|false|", "con|true|con", "Dr.|true|Dr.", "end |true|end ", "COM1.txt|true|COM1.txt"]);
}

/// Nobody looked into the folder before.
#[tokio::test(flavor = "multi_thread")]
async fn files_can_go_into_a_closed_folder() {
    let test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.cmd("move \"%R%\\My Drive\\Ideas.txt\" \"%R%\\My Drive\\Plans\"").await;
    test.cmd("echo new>\"%R%\\My Drive\\Plans\\New.txt\"").await;
    for _ in 0..3 {
        test.look().await;
    }
    let mut calls = test.made.calls();
    calls.sort();
    assert_eq!(calls, ["add New.txt to plans", "arrange 1 in plans -"]);
    assert_eq!(test.names("My Drive\\Plans").await, ["Ideas.txt", "New.txt", "What_.txt"]);
}

#[tokio::test(flavor = "multi_thread")]
async fn a_change_here_and_on_the_server_are_both_kept() {
    let test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.cmd("echo mine>\"%R%\\My Drive\\Ideas.txt\"").await;
    // The new version comes before the change was found.
    test.made.has("drive", &[("1", "Ideas.txt", "v2", b"Two ideas now")], &[("plans", "Plans"), ("empty", "Empty")]);
    test.refresh().await;
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"mine\r\n");
    test.look().await;
    assert_eq!(test.made.calls(), ["save 1"]);
    test.made.send();
    test.look().await;
    // And the next one replaces it here.
    test.made.has("drive", &[("1", "Ideas.txt", "v3", b"Three")], &[("plans", "Plans"), ("empty", "Empty")]);
    test.look().await;
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"Three");
}

/// A file that the server doesn't have yet stays when somebody signs out.
#[tokio::test(flavor = "multi_thread")]
async fn files_of_the_user_stay() {
    let mut test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.names("My Drive\\Plans").await;
    test.cmd("echo mine>\"%R%\\My Drive\\Plans\\Notes.txt\"").await;
    test.look().await;
    test.remove();
    let root = test.home.path().join("root");
    assert_eq!(fs::read(root.join("My Drive/Plans/Notes.txt")).unwrap(), b"mine\r\n");
    assert!(!root.join("My Drive/Ideas.txt").exists());
}

#[tokio::test(flavor = "multi_thread")]
async fn nothing_is_left_after_signing_out() {
    let mut test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.read("My Drive\\Ideas.txt").await;
    test.remove();
    let root = test.home.path().join("root");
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

/// Whether Explorer has the folder, which it needs for the status of files.
#[tokio::test(flavor = "multi_thread")]
async fn explorer_knows_the_folder() {
    let test = Test::start(plans());
    // Windows doesn't list the folders of programs that aren't from the Store, but notes them here.
    let output = test.cmd("reg query HKLM\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Explorer\\SyncRootManager /s").await;
    let output = String::from_utf8_lossy(&output.stdout).into_owned();
    let is_ours = |line: &str| line.contains(r"SyncRootManager\Platrium!S-1-") && line.ends_with(&test.account());
    assert!(output.lines().any(is_ours) && output.contains("Platrium test"), "{output}");
}

/// `attrib` does what the menu of Explorer does.
#[tokio::test(flavor = "multi_thread")]
async fn files_can_be_kept_and_freed_in_explorer() {
    let test = Test::start(plans());
    test.refresh().await;
    test.names("My Drive").await;
    test.names("My Drive\\Plans").await;
    test.look().await;

    test.cmd("attrib +p -u \"%R%\\My Drive\\Ideas.txt\"").await;
    test.look().await;
    assert_eq!(test.made.kept().unwrap(), ["1"]);
    assert!(test.is_here("My Drive/Ideas.txt") && !test.is_here("My Drive/Plans/What_.txt"));

    // A new version is fetched by itself.
    test.made.has("drive", &[("1", "Ideas.txt", "v2", b"Two ideas now")], &[("plans", "Plans"), ("empty", "Empty")]);
    test.look().await;
    assert!(test.arrives("My Drive/Ideas.txt").await);
    assert_eq!(test.read("My Drive\\Ideas.txt").await, b"Two ideas now");

    for _ in 0..2 {
        test.cmd("attrib -p +u \"%R%\\My Drive\\Ideas.txt\"").await;
        test.look().await;
        assert!(test.made.kept().unwrap().is_empty());
        assert!(!test.is_here("My Drive/Ideas.txt"));
        assert_eq!(test.read("My Drive\\Ideas.txt").await, b"Two ideas now");
    }
}

#[tokio::test(flavor = "multi_thread")]
async fn a_folder_that_is_kept_in_the_app_comes_with_everything() {
    let test = Test::start(plans());
    test.made.set_kept(&["plans".into()]).unwrap();
    // Nobody looked into it.
    test.look().await;
    assert!(test.is_here("My Drive/Plans/What_.txt") && !test.is_here("My Drive/Ideas.txt"));
    assert_eq!(test.made.missing.load(Ordering::SeqCst), 0);

    // What comes later too.
    test.made.has("plans", &[("2", "What?.txt", "w1", b"Something"), ("4", "New.txt", "n1", b"New")], &[]);
    test.look().await;
    assert!(test.arrives("My Drive/Plans/New.txt").await);
    assert_eq!(test.names("My Drive\\Plans").await, ["New.txt", "What_.txt"]);

    // One of them can go.
    test.cmd("attrib -p +u \"%R%\\My Drive\\Plans\\New.txt\"").await;
    test.look().await;
    assert_eq!(test.made.kept().unwrap(), ["2"]);
    assert!(!test.is_here("My Drive/Plans/New.txt") && test.is_here("My Drive/Plans/What_.txt"));
}
