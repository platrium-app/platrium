//! What was put on the disk, and what has to change there after something changed on the server.
//! Nothing in it is about Windows' own functions, so its tests run everywhere.

use std::collections::{BTreeMap, BTreeSet, HashSet, VecDeque};
use std::fs;
use std::io::{self, ErrorKind, Write};
use std::path::{Path, PathBuf};

use platrium_sync::{Entry, numbered};
use serde::{Deserialize, Serialize};

/// Stands for the folder with the drives, which has no ID.
pub const TOP: &str = "";

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Item {
    pub parent: String,
    /// As it is on the disk.
    pub name: String,
    pub is_folder: bool,
    pub version: Option<String>,
    pub size: u64,
    /// In milliseconds since 1970.
    pub created: i64,
    pub updated: i64,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Shown {
    /// The folders whose contents are on the disk. The system asks for those of others.
    pub open: BTreeSet<String>,
    /// By their ID.
    pub items: BTreeMap<String, Item>,
    /// Those that Windows always keeps on this computer.
    #[serde(default)]
    pub pinned: BTreeSet<String>,
}

/// What became of something that had to go.
#[derive(Debug, PartialEq)]
pub enum Removed {
    Yes,
    /// It has something in it that only this computer has.
    Kept,
}

/// The folder on the disk. Paths start there.
pub trait Disk {
    /// Fails if something has that name already.
    fn create(&self, path: &Path, id: &str, item: &Item) -> io::Result<()>;
    /// Whether this is what we put there for that item.
    fn is_ours(&self, path: &Path, id: &str) -> bool;
    /// Gives a file the contents and times of another version.
    fn update(&self, path: &Path, id: &str, item: &Item) -> io::Result<()>;
    /// Fails if something has the new name already.
    fn rename(&self, from: &Path, to: &Path) -> io::Result<()>;
    /// Only takes a folder that is empty.
    fn remove(&self, path: &Path, is_folder: bool) -> io::Result<Removed>;
}

/// The name of an item as Windows takes it.
pub fn windows_name(name: &str) -> String {
    let mut name = name.replace(|c: char| c.is_control() || r#"<>:"/\|?*"#.contains(c), "_");
    if name.ends_with(['.', ' ']) {
        name.pop();
        name.push('_');
    }
    let stem = name.split('.').next().unwrap_or_default().trim_end().to_uppercase();
    let is_port = |start: &str| stem.strip_prefix(start).is_some_and(|n| n.chars().count() == 1 && n.chars().all(|c| "123456789¹²³".contains(c)));
    if ["CON", "PRN", "AUX", "NUL"].contains(&stem.as_str()) || is_port("COM") || is_port("LPT") {
        name.insert(0, '_');
    }
    name
}

/// What is in a folder, with a name of its own for each. Windows doesn't tell "a" from "A".
pub fn items_in(folder: &str, mut entries: Vec<Entry>) -> Vec<(String, Item)> {
    // The older one keeps its name.
    entries.sort_by(|a, b| (a.created, &a.id).cmp(&(b.created, &b.id)));
    let mut taken = HashSet::new();
    let mut items = Vec::new();
    // The server doesn't have the others yet.
    for entry in entries.into_iter().filter(|e| e.is_folder || e.version.is_some()) {
        let wanted = windows_name(&entry.name);
        let mut name = wanted.clone();
        let mut number = 2;
        while !taken.insert(name.to_lowercase()) {
            name = numbered(&wanted, Some(number));
            number += 1;
        }
        let Entry { id, is_folder, version, size, created, updated, .. } = entry;
        items.push((id, Item { parent: folder.into(), name, is_folder, version, size, created, updated }));
    }
    items
}

impl Shown {
    pub fn read(file: &Path) -> io::Result<Self> {
        match fs::read(file) {
            Err(e) if e.kind() == ErrorKind::NotFound => Ok(Self::default()),
            content => Ok(serde_json::from_slice(&content?)?),
        }
    }

    pub fn write(&self, file: &Path) -> io::Result<()> {
        let mut new = tempfile::NamedTempFile::new_in(file.parent().ok_or(ErrorKind::InvalidInput)?)?;
        new.write_all(&serde_json::to_vec(self)?)?;
        new.as_file().sync_all()?;
        new.persist(file)?;
        Ok(())
    }

    /// Nothing if it isn't on the disk.
    pub fn path(&self, id: &str) -> Option<PathBuf> {
        let mut names = Vec::new();
        let mut at = id;
        while at != TOP {
            let item = self.items.get(at)?;
            names.push(item.name.as_str());
            at = &item.parent;
        }
        Some(names.into_iter().rev().collect())
    }

    /// The item and everything in it, with what is deepest first.
    fn with_contents(&self, id: &str) -> Vec<String> {
        let mut found = VecDeque::from([id.to_string()]);
        let mut all = Vec::new();
        while let Some(id) = found.pop_front() {
            found.extend(self.items.iter().filter(|(_, item)| item.parent == id).map(|(id, _)| id.clone()));
            all.push(id);
        }
        all.reverse();
        all
    }

    fn forget(&mut self, id: &str) {
        for id in self.with_contents(id) {
            self.items.remove(&id);
            self.open.remove(&id);
            self.pinned.remove(&id);
        }
    }

    /// Everything that `kept` is about, which also has all that is in those folders.
    pub fn kept(&self, kept: &[String]) -> BTreeSet<String> {
        let is_kept = |id: &String| self.way_up(id).any(|id| kept.iter().any(|kept| kept == id));
        self.items.keys().filter(|id| is_kept(id)).cloned().collect()
    }

    /// The item, its folder, and so on.
    fn way_up<'a>(&'a self, id: &'a str) -> impl Iterator<Item = &'a str> {
        std::iter::successors(Some(id), |id| self.items.get(*id).map(|item| item.parent.as_str())).filter(|id| *id != TOP)
    }

    /// Adds an item to those that the user wants to have here, or takes it out.
    pub fn set_kept(&self, kept: &mut Vec<String>, id: &str, keep: bool) {
        let inside = self.with_contents(id);
        kept.retain(|id| !inside.contains(id));
        let above: Vec<&str> = self.way_up(id).skip(1).collect();
        let Some(folder) = above.iter().position(|id| kept.iter().any(|kept| kept == id)) else {
            if keep {
                kept.push(id.into());
            }
            return;
        };
        if keep {
            return;
        }
        // Everything else in the folder stays.
        kept.retain(|id| id != above[folder]);
        let way: Vec<&str> = std::iter::once(id).chain(above[..=folder].iter().copied()).collect();
        for step in way.windows(2) {
            let others = self.items.iter().filter(|(id, item)| item.parent == step[1] && *id != step[0]);
            let others: Vec<_> = others.map(|(id, _)| id.clone()).filter(|id| !kept.contains(id)).collect();
            kept.extend(others);
        }
    }

    /// Takes an item off the disk with everything in it that is ours.
    pub fn remove(&mut self, id: &str, disk: &impl Disk) -> io::Result<()> {
        let mut problem = None;
        for id in self.with_contents(id) {
            let Some((path, item)) = self.path(&id).zip(self.items.get(&id)) else { continue };
            // Something in it is in use, so it has to wait.
            if self.items.values().any(|item| item.parent == id) {
                continue;
            }
            match disk.remove(&path, item.is_folder) {
                Err(e) if e.kind() != ErrorKind::NotFound => problem = Some(e),
                // What is left belongs to the user.
                _ => self.forget(&id),
            }
        }
        problem.map_or(Ok(()), Err)
    }

    fn rename(&mut self, id: &str, new: &Item, disk: &impl Disk) -> io::Result<()> {
        let from = self.path(id).ok_or(ErrorKind::NotFound)?;
        let to = self.path(&new.parent).ok_or(ErrorKind::NotFound)?.join(&new.name);
        disk.rename(&from, &to)?;
        let item = self.items.get_mut(id).expect("it has a path");
        (item.parent, item.name) = (new.parent.clone(), new.name.clone());
        Ok(())
    }

    fn create(&mut self, id: &str, new: &Item, disk: &impl Disk) -> io::Result<()> {
        let path = self.path(&new.parent).ok_or(ErrorKind::NotFound)?.join(&new.name);
        if let Err(e) = disk.create(&path, id, new) {
            // It is there if the agent was stopped before it could write that down.
            if !disk.is_ours(&path, id) {
                return Err(e);
            }
            if !new.is_folder {
                disk.update(&path, id, new)?;
            }
        }
        self.items.insert(id.into(), new.clone());
        Ok(())
    }

    /// Makes the disk show what is `wanted`: everything in the folders that are open, with what is
    /// in a folder after the folder. Returns what didn't work, which is tried again the next time.
    pub fn apply(&mut self, wanted: &[(String, Item)], disk: &impl Disk) -> Vec<String> {
        let mut problems = Vec::new();
        let is_elsewhere = |shown: &Self, id: &str, new: &Item| shown.items.get(id).is_some_and(|old| (&old.parent, &old.name) != (&new.parent, &new.name));

        // First what moved, because the folder where it was may be gone.
        for (id, new) in wanted {
            if is_elsewhere(self, id, new)
                && let Err(e) = self.rename(id, new, disk)
                && e.kind() == ErrorKind::NotFound
            {
                // Somebody took it away here. It comes back below.
                self.forget(id);
            }
        }
        let ids: HashSet<&str> = wanted.iter().map(|(id, _)| id.as_str()).collect();
        let is_gone = |shown: &Self, id: &String| !ids.contains(id.as_str()) && shown.items.contains_key(id);
        for id in self.items.keys().cloned().collect::<Vec<_>>() {
            // With a folder goes everything in it.
            if is_gone(self, &id) && !is_gone(self, &self.items[&id].parent) {
                let path = self.path(&id);
                if let Err(e) = self.remove(&id, disk) {
                    problems.push(format!("{} can't be deleted: {e}", path.unwrap_or_default().display()));
                }
            }
        }
        for (id, new) in wanted {
            // Now that names are free again.
            if is_elsewhere(self, id, new)
                && let Err(e) = self.rename(id, new, disk)
            {
                // Two that swapped their names stand in each other's way.
                if new.is_folder || self.remove(id, disk).is_err() {
                    problems.push(format!("{} can't be renamed: {e}", new.name));
                }
            }
        }
        for (id, new) in wanted {
            let done = match self.items.get(id) {
                None => self.create(id, new, disk),
                Some(old) if !new.is_folder && (&old.version, old.size, old.updated) != (&new.version, new.size, new.updated) => {
                    let path = self.path(id).expect("it is on the disk");
                    match disk.update(&path, id, new) {
                        Err(e) if e.kind() == ErrorKind::NotFound => {
                            self.forget(id);
                            self.create(id, new, disk)
                        }
                        updated => updated.map(|()| {
                            let old = self.items.get_mut(id).expect("it was there");
                            let new = new.clone();
                            (old.version, old.size, old.created, old.updated) = (new.version, new.size, new.created, new.updated);
                        }),
                    }
                }
                Some(_) => Ok(()),
            };
            if let Err(e) = done {
                problems.push(format!("{} can't be shown: {e}", new.name));
            }
        }
        problems
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::cell::RefCell;

    /// The names on the disk, with whose they are and their version. The user's have no owner.
    #[derive(Default)]
    struct Fake {
        files: RefCell<BTreeMap<PathBuf, (Option<String>, String)>>,
        busy: RefCell<HashSet<PathBuf>>,
    }

    impl Fake {
        fn all(&self) -> Vec<String> {
            self.files.borrow().iter().map(|(path, (_, version))| format!("{} {version}", path.to_str().unwrap()).trim_end().into()).collect()
        }

        fn add_own(&self, path: &str) {
            self.files.borrow_mut().insert(path.into(), (None, "own".into()));
        }

        fn check(&self, path: &Path) -> io::Result<()> {
            if self.busy.borrow().contains(path) {
                return Err(ErrorKind::PermissionDenied.into());
            }
            if self.files.borrow().contains_key(path) { Ok(()) } else { Err(ErrorKind::NotFound.into()) }
        }
    }

    impl Disk for Fake {
        fn create(&self, path: &Path, id: &str, item: &Item) -> io::Result<()> {
            if self.files.borrow().contains_key(path) {
                return Err(ErrorKind::AlreadyExists.into());
            }
            self.files.borrow_mut().insert(path.into(), (Some(id.into()), item.version.clone().unwrap_or_default()));
            Ok(())
        }

        fn is_ours(&self, path: &Path, id: &str) -> bool {
            self.files.borrow().get(path).is_some_and(|(owner, _)| owner.as_deref() == Some(id))
        }

        fn update(&self, path: &Path, _: &str, item: &Item) -> io::Result<()> {
            self.check(path)?;
            self.files.borrow_mut().get_mut(path).unwrap().1 = item.version.clone().unwrap_or_default();
            Ok(())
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
            if is_folder && files.keys().any(|other| other != path && other.starts_with(path)) {
                return Ok(Removed::Kept);
            }
            files.remove(path);
            Ok(Removed::Yes)
        }
    }

    fn folder(id: &str, parent: &str, name: &str) -> (String, Item) {
        (id.into(), Item { parent: parent.into(), name: name.into(), is_folder: true, version: None, size: 0, created: 0, updated: 0 })
    }

    fn file(id: &str, parent: &str, name: &str, version: &str) -> (String, Item) {
        let (id, item) = folder(id, parent, name);
        (id, Item { is_folder: false, version: Some(version.into()), ..item })
    }

    fn start(wanted: &[(String, Item)]) -> (Shown, Fake) {
        let (mut shown, disk) = (Shown::default(), Fake::default());
        assert!(shown.apply(wanted, &disk).is_empty());
        (shown, disk)
    }

    #[test]
    fn windows_takes_every_name() {
        for (name, expected) in [
            ("Plan.txt", "Plan.txt"),
            ("What? 1/2: \"no\"", "What_ 1_2_ _no_"),
            ("Dr.", "Dr_"),
            ("a ", "a_"),
            ("con", "_con"),
            ("NUL.txt", "_NUL.txt"),
            ("com1.log", "_com1.log"),
            ("com10", "com10"),
            ("Console", "Console"),
        ] {
            assert_eq!(windows_name(name), expected);
        }
    }

    #[test]
    fn changes_on_the_server_reach_the_disk() {
        let drive = folder("d", TOP, "My Drive");
        let (mut shown, disk) = start(&[drive.clone(), folder("a", "d", "A"), file("1", "a", "One", "v1"), file("2", "d", "Two", "v1")]);
        assert_eq!(disk.all(), ["My Drive", "My Drive/A", "My Drive/A/One v1", "My Drive/Two v1"]);
        // A folder is renamed, a file in it has a new version, and another one is gone.
        assert!(shown.apply(&[drive.clone(), folder("a", "d", "B"), file("1", "a", "One", "v2")], &disk).is_empty());
        assert_eq!(disk.all(), ["My Drive", "My Drive/B", "My Drive/B/One v2"]);
        // A file is saved from the folder that is deleted.
        assert!(shown.apply(&[drive, file("1", "d", "One", "v2")], &disk).is_empty());
        assert_eq!(disk.all(), ["My Drive", "My Drive/One v2"]);
        assert_eq!(shown.path("1"), Some("My Drive/One".into()));
    }

    #[test]
    fn a_name_that_is_free_again_can_be_used() {
        let (mut shown, disk) = start(&[file("1", TOP, "Plan", "v1"), file("2", TOP, "Draft", "v1")]);
        assert!(shown.apply(&[file("2", TOP, "Plan", "v1")], &disk).is_empty());
        assert_eq!(disk.all(), ["Plan v1"]);
        assert!(disk.is_ours(Path::new("Plan"), "2"));
    }

    #[test]
    fn two_files_can_swap_their_names() {
        let (mut shown, disk) = start(&[file("1", TOP, "a", "v1"), file("2", TOP, "b", "v2")]);
        assert!(shown.apply(&[file("1", TOP, "b", "v1"), file("2", TOP, "a", "v2")], &disk).is_empty());
        assert_eq!(disk.all(), ["a v2", "b v1"]);
    }

    #[test]
    fn what_the_user_has_there_stays() {
        let (mut shown, disk) = start(&[folder("a", TOP, "A"), file("1", "a", "One", "v1")]);
        disk.add_own("A/Notes");
        disk.add_own("Two");
        // The folder goes, and a file comes that is called like the user's.
        let problems = shown.apply(&[file("2", TOP, "Two", "v1")], &disk);
        assert_eq!(disk.all(), ["A", "A/Notes own", "Two own"]);
        assert_eq!(problems.len(), 1, "{problems:?}");
        assert!(shown.items.is_empty());
    }

    #[test]
    fn what_is_in_use_is_tried_again() {
        let (mut shown, disk) = start(&[folder("a", TOP, "A"), file("1", "a", "One", "v1"), file("2", TOP, "Two", "v1")]);
        disk.busy.borrow_mut().extend(["A/One".into(), "Two".into()]);
        let wanted = [file("2", TOP, "Two", "v2")];
        assert_eq!(shown.apply(&wanted, &disk).len(), 2);
        assert_eq!(disk.all(), ["A", "A/One v1", "Two v1"]);
        disk.busy.borrow_mut().clear();
        assert!(shown.apply(&wanted, &disk).is_empty());
        assert_eq!(disk.all(), ["Two v2"]);
    }

    #[test]
    fn one_file_of_a_folder_can_be_left_out() {
        let (shown, _) = start(&[folder("a", TOP, "A"), folder("b", "a", "B"), file("1", "b", "1", "v"), file("2", "b", "2", "v"), file("3", "a", "3", "v")]);
        let mut kept = vec!["elsewhere".to_string(), "2".into()];
        shown.set_kept(&mut kept, "a", true);
        assert_eq!(kept, ["elsewhere", "a"]);
        shown.set_kept(&mut kept, "1", true);
        assert_eq!(kept, ["elsewhere", "a"]);
        assert_eq!(shown.kept(&kept).len(), 5);
        shown.set_kept(&mut kept, "1", false);
        assert_eq!(kept, ["elsewhere", "2", "3"]);
        shown.set_kept(&mut kept, "a", false);
        assert_eq!(kept, ["elsewhere"]);
    }

    #[test]
    fn it_goes_on_after_it_was_stopped_halfway() {
        let (_, disk) = start(&[folder("a", TOP, "A"), file("1", "a", "One", "v1")]);
        let mut shown = Shown::default();
        assert!(shown.apply(&[folder("a", TOP, "A"), file("1", "a", "One", "v2")], &disk).is_empty());
        assert_eq!(disk.all(), ["A", "A/One v2"]);
    }
}
