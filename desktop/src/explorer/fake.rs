//! A disk and a server that are made up, for tests that run everywhere.

use std::cell::RefCell;
use std::collections::{BTreeMap, HashSet};
use std::fs::File;
use std::io::{self, ErrorKind, Read, Write};
use std::path::{Path, PathBuf};
use std::sync::Mutex;

use platrium_sync::{Entry, Error, Result, Rights, Staged};
use tempfile::TempDir;

use super::changes::{self, Found, Mark};
use super::shown::{self, Item, Removed, Seen, items_in};

#[derive(Clone, Default)]
struct Node {
    /// Nothing for what the user made.
    owner: Option<String>,
    is_folder: bool,
    version: Option<String>,
    content: String,
    is_synced: bool,
    time: i64,
}

#[derive(Default)]
pub struct Disk {
    files: RefCell<BTreeMap<PathBuf, Node>>,
    pub busy: RefCell<HashSet<PathBuf>>,
    unreadable: RefCell<HashSet<PathBuf>>,
    clock: RefCell<i64>,
}

impl Disk {
    pub fn all(&self) -> Vec<String> {
        self.files.borrow().iter().map(|(path, node)| format!("{} {}", path.to_str().unwrap().replace('\\', "/"), node.content).trim_end().into()).collect()
    }

    fn now(&self) -> i64 {
        *self.clock.borrow_mut() += 1;
        Seen::time_of(1_000_000 + *self.clock.borrow())
    }

    /// As a program does it.
    pub fn write(&self, path: &str, content: &str) {
        let time = self.now();
        let mut files = self.files.borrow_mut();
        let node = files.entry(path.into()).or_default();
        (node.content, node.is_synced, node.time) = (content.into(), false, time);
    }

    pub fn read(&self, path: &str) -> String {
        self.files.borrow()[Path::new(path)].content.clone()
    }

    pub fn mkdir(&self, path: &str) {
        self.files.borrow_mut().insert(path.into(), Node { is_folder: true, ..Default::default() });
    }

    pub fn delete(&self, path: &str) {
        self.files.borrow_mut().retain(|other, _| !other.starts_with(path));
    }

    pub fn rename(&self, from: &str, to: &str) {
        shown::Disk::rename(self, Path::new(from), Path::new(to)).unwrap();
    }

    pub fn copy(&self, from: &str, to: &str) {
        let node = Node { owner: None, is_synced: false, ..self.files.borrow()[Path::new(from)].clone() };
        self.files.borrow_mut().insert(to.into(), node);
    }

    pub fn unreadable(&self, path: &str) {
        self.unreadable.borrow_mut().insert(path.into());
    }

    pub fn is_synced(&self, path: &str) -> bool {
        self.files.borrow()[Path::new(path)].is_synced
    }

    fn check(&self, path: &Path) -> io::Result<()> {
        if self.busy.borrow().contains(path) {
            return Err(ErrorKind::PermissionDenied.into());
        }
        if self.files.borrow().contains_key(path) { Ok(()) } else { Err(ErrorKind::NotFound.into()) }
    }

    fn change<T>(&self, path: &Path, change: impl FnOnce(&mut Node) -> io::Result<T>) -> io::Result<T> {
        self.check(path)?;
        change(self.files.borrow_mut().get_mut(path).unwrap())
    }
}

fn seen(node: &Node) -> Seen {
    Seen { size: node.content.len() as u64, time: node.time }
}

impl shown::Disk for Disk {
    fn create(&self, path: &Path, id: &str, item: &Item) -> io::Result<()> {
        if self.files.borrow().contains_key(path) {
            return Err(ErrorKind::AlreadyExists.into());
        }
        let node = Node {
            owner: Some(id.into()),
            is_folder: item.is_folder,
            version: item.version.clone(),
            content: item.version.as_deref().map(content_of).unwrap_or_default(),
            is_synced: true,
            time: Seen::time_of(item.updated),
        };
        self.files.borrow_mut().insert(path.into(), node);
        Ok(())
    }

    fn is_ours(&self, path: &Path, id: &str) -> bool {
        self.files.borrow().get(path).is_some_and(|node| node.owner.as_deref() == Some(id))
    }

    fn update(&self, path: &Path, _: &str, item: &Item, was: Option<Seen>) -> io::Result<()> {
        self.change(path, |node| {
            if was.map_or(!node.is_synced, |was| was != seen(node)) {
                return Err(ErrorKind::WouldBlock.into());
            }
            (node.content, node.is_synced) = (item.version.as_deref().map(content_of).unwrap_or_default(), true);
            node.time = Seen::time_of(item.updated);
            node.version.clone_from(&item.version);
            Ok(())
        })
    }

    fn settle(&self, path: &Path, _: &str, item: &Item, was: Seen) -> io::Result<()> {
        self.change(path, |node| {
            if seen(node) != was {
                return Err(ErrorKind::WouldBlock.into());
            }
            node.is_synced = true;
            node.version.clone_from(&item.version);
            Ok(())
        })
    }

    fn adopt(&self, path: &Path, id: &str, item: &Item) -> io::Result<()> {
        self.change(path, |node| {
            node.owner = Some(id.into());
            node.version.clone_from(&item.version);
            Ok(())
        })
    }

    fn rename(&self, from: &Path, to: &Path) -> io::Result<()> {
        self.check(from)?;
        let mut files = self.files.borrow_mut();
        if files.contains_key(to) {
            return Err(ErrorKind::AlreadyExists.into());
        }
        let moved: Vec<_> = files.keys().filter(|path| path.starts_with(from)).cloned().collect();
        for path in moved {
            let file = files.remove(&path).unwrap();
            let rest = path.strip_prefix(from).unwrap();
            files.insert(if rest == Path::new("") { to.into() } else { to.join(rest) }, file);
        }
        Ok(())
    }

    fn remove(&self, path: &Path, is_folder: bool) -> io::Result<Removed> {
        self.check(path)?;
        let mut files = self.files.borrow_mut();
        let has_more = is_folder && files.keys().any(|other| other != path && other.starts_with(path));
        if has_more || !is_folder && !files[path].is_synced {
            return Ok(Removed::Kept);
        }
        files.remove(path);
        Ok(Removed::Yes)
    }

    fn list(&self, path: &Path) -> io::Result<Vec<Found>> {
        if self.unreadable.borrow().contains(path) {
            return Err(ErrorKind::PermissionDenied.into());
        }
        let files = self.files.borrow();
        let inside = files.iter().filter(|(other, _)| other.parent() == Some(path));
        Ok(inside.map(|(path, node)| Found { name: path.file_name().unwrap().to_str().unwrap().into(), is_folder: node.is_folder, seen: seen(node) }).collect())
    }

    fn mark(&self, path: &Path) -> Option<Mark> {
        let node = self.files.borrow().get(path)?.clone();
        node.owner.map(|id| Mark { id, is_synced: node.is_synced, version: node.version, size: None })
    }

    fn stage(&self, path: &Path, theirs: &dyn changes::Theirs) -> io::Result<(Seen, Staged)> {
        let node = self.files.borrow().get(path).ok_or(ErrorKind::NotFound)?.clone();
        let mut file = tempfile::tempfile()?;
        file.write_all(node.content.as_bytes())?;
        io::Seek::rewind(&mut file)?;
        Ok((seen(&node), theirs.stage(&mut file).map_err(io::Error::other)?))
    }

    fn lock(&self, _: &Path, _: bool) -> io::Result<()> {
        Ok(())
    }
}

/// The version is made of a number and the contents.
fn content_of(version: &str) -> String {
    version.split_once(':').map_or(version, |(_, content)| content).into()
}

pub fn folder(id: &str, parent: &str, name: &str) -> (String, Item) {
    (id.into(), Item::new(parent, &entry(id, name, None, Rights::ALL)))
}

pub fn file(id: &str, parent: &str, name: &str, version: &str) -> (String, Item) {
    (id.into(), Item::new(parent, &entry(id, name, Some(version), Rights::ALL)))
}

fn entry(id: &str, name: &str, version: Option<&str>, rights: Rights) -> Entry {
    Entry {
        number: 1,
        id: id.into(),
        name: name.into(),
        is_folder: version.is_none(),
        is_drive: false,
        version: version.map(Into::into),
        size: version.map_or(0, |version| content_of(version).len() as u64),
        created: 0,
        updated: 0,
        rights,
        key: 0,
        is_unsent: false,
    }
}

struct Known {
    parent: String,
    entry: Entry,
}

/// What we know of the server, and the server, which has everything after `send`.
pub struct Theirs {
    items: Mutex<Vec<Known>>,
    calls: Mutex<Vec<String>>,
    copies: TempDir,
}

impl Default for Theirs {
    fn default() -> Self {
        let known = |parent: &str, entry: Entry| Known { parent: parent.into(), entry };
        let items = vec![
            known("", Entry { is_drive: true, ..entry("d", "D", None, Rights::ALL) }),
            known("d", entry("a", "A", None, Rights::ALL)),
            known("a", entry("1", "One", Some("v1:1"), Rights::ALL)),
            known("d", entry("2", "Two", Some("v1:2"), Rights::ALL)),
            known("d", entry("v", "V", None, Rights(0))),
            known("v", entry("s", "Seen", Some("v1:s"), Rights(0))),
        ];
        Self { items: items.into(), calls: Mutex::default(), copies: tempfile::tempdir().unwrap() }
    }
}

fn refuse<T>() -> Result<T> {
    Err(Error::Refused("no".into()))
}

impl Theirs {
    pub fn calls(&self) -> Vec<String> {
        std::mem::take(&mut self.calls.lock().unwrap())
    }

    fn call(&self, call: String) {
        self.calls.lock().unwrap().push(call);
    }

    /// Returns the old and new IDs of what is there now.
    pub fn send(&self) -> Vec<(String, String)> {
        let mut items = self.items.lock().unwrap();
        let mut new = Vec::new();
        for item in items.iter_mut() {
            item.entry.is_unsent = false;
            if let Some(id) = item.entry.id.strip_prefix("local:") {
                let id = id.to_string();
                new.push((std::mem::replace(&mut item.entry.id, id.clone()), id));
            }
        }
        for item in items.iter_mut() {
            if let Some((_, id)) = new.iter().find(|(old, _)| *old == item.parent) {
                item.parent.clone_from(id);
            }
        }
        new
    }

    pub fn server_saves(&self, id: &str, content: &str) {
        let mut items = self.items.lock().unwrap();
        let entry = &mut items.iter_mut().find(|k| k.entry.id == id).unwrap().entry;
        (entry.version, entry.size, entry.updated) = (Some(format!("s:{content}")), content.len() as u64, entry.updated + 77);
    }

    pub fn server_deletes(&self, id: &str) {
        let mut items = self.items.lock().unwrap();
        let mut gone = vec![id.to_string()];
        while let Some(id) = gone.pop() {
            gone.extend(items.iter().filter(|k| k.parent == id).map(|k| k.entry.id.clone()));
            items.retain(|k| k.entry.id != id);
        }
    }

    /// Everything, with a folder before what is in it.
    pub fn wanted(&self) -> Vec<(String, Item)> {
        let items = self.items.lock().unwrap();
        let (mut wanted, mut folders) = (Vec::new(), vec![String::new()]);
        while let Some(folder) = folders.pop() {
            let inside = items_in(&folder, items.iter().filter(|k| k.parent == folder).map(|k| k.entry.clone()).collect());
            folders.extend(inside.iter().filter(|(_, item)| item.is_folder).map(|(id, _)| id.clone()));
            wanted.extend(inside);
        }
        wanted
    }

    pub fn paths(&self) -> Vec<String> {
        let items = self.items.lock().unwrap();
        let path = |item: &Known| {
            let mut names = vec![item.entry.name.clone()];
            let mut parent = &item.parent;
            while let Some(folder) = items.iter().find(|k| k.entry.id == *parent) {
                names.push(folder.entry.name.clone());
                parent = &folder.parent;
            }
            names.reverse();
            format!("{} {}", names.join("/"), item.entry.version.as_deref().map(content_of).unwrap_or_default()).trim_end().to_string()
        };
        let mut paths: Vec<_> = items.iter().map(path).collect();
        paths.sort();
        paths
    }

    /// The contents and their time in milliseconds.
    fn read(content: &Staged) -> (String, i64) {
        let mut text = String::new();
        let mut file = File::open(content.path()).unwrap();
        file.read_to_string(&mut text).unwrap();
        (text, 0)
    }
}

impl changes::Theirs for Theirs {
    fn epoch(&self) -> Result<i64> {
        Ok(1)
    }

    fn knows(&self, id: &str) -> bool {
        self.items.lock().unwrap().iter().any(|k| k.entry.id == id)
    }

    fn stage(&self, from: &mut File) -> Result<Staged> {
        let name = std::fs::read_dir(self.copies.path())?.count();
        Ok(Staged::copy(from, &self.copies.path().join(name.to_string()))?)
    }

    fn add(&self, folder: &str, name: &str, content: Option<Staged>) -> Result<Entry> {
        let content = content.map(|content| Self::read(&content).0);
        let mut items = self.items.lock().unwrap();
        if !items.iter().any(|k| k.entry.id == folder) {
            return Err(Error::Gone);
        }
        self.call(format!("add {folder} {name} {}", content.as_deref().unwrap_or("-")));
        if let Some(same) = items.iter().find(|k| k.parent == folder && k.entry.name == name && k.entry.id.starts_with("local:")) {
            return Ok(same.entry.clone());
        }
        let id = format!("local:{}", 100 + items.len());
        let version = content.map(|content| format!("n:{content}"));
        let entry = Entry { is_unsent: true, ..entry(&id, name, version.as_deref(), Rights::ALL) };
        items.push(Known { parent: folder.into(), entry: entry.clone() });
        Ok(entry)
    }

    fn save(&self, id: &str, base: Option<&str>, content: Staged) -> Result<()> {
        let content = Self::read(&content).0;
        let mut items = self.items.lock().unwrap();
        let entry = &mut items.iter_mut().find(|k| k.entry.id == id).ok_or(Error::Gone)?.entry;
        let base = base.unwrap_or("-").split(':').next().unwrap();
        self.call(format!("save {id} {base} {content}"));
        let number: u32 = base.trim_start_matches(|c: char| !c.is_ascii_digit()).parse().unwrap_or(0);
        (entry.version, entry.size, entry.is_unsent) = (Some(format!("v{}:{content}", number + 1)), content.len() as u64, true);
        Ok(())
    }

    fn arrange(&self, id: &str, folder: &str, name: Option<&str>) -> Result<()> {
        let mut items = self.items.lock().unwrap();
        let rights = |id: &str| items.iter().find(|k| k.entry.id == id).map_or(Rights(0), |k| k.entry.rights);
        let to = rights(folder);
        let item = items.iter_mut().find(|k| k.entry.id == id).ok_or(Error::Gone)?;
        if item.entry.is_drive || item.entry.rights == Rights(0) || item.parent != folder && to == Rights(0) {
            return refuse();
        }
        self.call(format!("arrange {id} {folder} {}", name.unwrap_or("-")));
        item.parent = folder.into();
        if let Some(name) = name {
            item.entry.name = name.into();
        }
        Ok(())
    }

    fn delete_all(&self, id: &str) -> Result<()> {
        let rights = self.items.lock().unwrap().iter().find(|k| k.entry.id == id).ok_or(Error::Gone)?.entry.rights;
        if rights == Rights(0) {
            return refuse();
        }
        self.call(format!("delete {id}"));
        self.server_deletes(id);
        Ok(())
    }
}
