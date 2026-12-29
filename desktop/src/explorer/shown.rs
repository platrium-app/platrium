//! What was put on the disk, and what has to change there after something changed on the server.
//! Nothing in it is about Windows' own functions, so its tests run everywhere.

use std::collections::{BTreeMap, BTreeSet, HashSet, VecDeque};
use std::fs;
use std::io::{self, ErrorKind, Write};
use std::path::{Path, PathBuf};

use platrium_sync::{Entry, Rights, Staged, numbered};
use serde::{Deserialize, Serialize};

use super::changes::{Found, Mark, Theirs};

/// Stands for the folder with the drives, which has no ID.
pub const TOP: &str = "";

/// How a file looks from outside. If that is the same, nobody changed it.
#[derive(Clone, Copy, Debug, PartialEq, Serialize, Deserialize)]
pub struct Seen {
    pub size: u64,
    /// When it was changed, as Windows counts: in steps of 100 nanoseconds since 1601.
    pub time: i64,
}

impl Seen {
    const SINCE_1601: i64 = 11_644_473_600_000;

    /// `milliseconds` are since 1970.
    pub fn time_of(milliseconds: i64) -> i64 {
        (milliseconds.max(0) + Self::SINCE_1601) * 10_000
    }

    fn milliseconds(self) -> i64 {
        self.time / 10_000 - Self::SINCE_1601
    }
}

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
    #[serde(with = "rights")]
    pub rights: Rights,
    /// See `Entry`.
    pub key: i64,
    /// How the file was when it was put there, or when we took what was changed. Nothing if we
    /// can't tell.
    pub seen: Option<Seen>,
    /// It was changed here since it was put there, and that was taken to be sent.
    pub is_changed: bool,
    #[serde(skip)]
    pub is_unsent: bool,
}

mod rights {
    use super::{Deserialize, Rights};

    pub fn serialize<S: serde::Serializer>(rights: &Rights, to: S) -> Result<S::Ok, S::Error> {
        to.serialize_u8(rights.0)
    }

    pub fn deserialize<'de, D: serde::Deserializer<'de>>(from: D) -> Result<Rights, D::Error> {
        u8::deserialize(from).map(Rights)
    }
}

impl Item {
    pub fn new(folder: &str, entry: &Entry) -> Self {
        let seen = Seen { size: entry.size, time: Seen::time_of(entry.updated) };
        Self {
            parent: folder.into(),
            name: windows_name(&entry.name),
            is_folder: entry.is_folder,
            version: entry.version.clone(),
            size: entry.size,
            created: entry.created,
            updated: entry.updated,
            rights: entry.rights,
            key: entry.key,
            seen: (!entry.is_folder && !entry.is_unsent).then_some(seen),
            is_changed: false,
            is_unsent: entry.is_unsent,
        }
    }

    /// Whether these are the contents that were taken here.
    fn is_what_we_sent(&self, new: &Self) -> bool {
        self.is_changed && self.seen.is_some_and(|seen| (seen.size, seen.milliseconds()) == (new.size, new.updated))
    }
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct Shown {
    /// The folders whose contents are on the disk. The system asks for those of others.
    pub open: BTreeSet<String>,
    /// By their ID.
    pub items: BTreeMap<String, Item>,
    /// Those that Windows always keeps on this computer.
    pub pinned: BTreeSet<String>,
    /// Folders on the disk to which nothing can be added.
    pub locked: BTreeSet<String>,
    /// IDs that are still noted on the disk, and the ones that the items have by now.
    pub was: BTreeMap<String, String>,
    /// See `Sync::epoch`.
    pub epoch: i64,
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
    /// Gives a file the contents and times of another version, and what may be done with it. Fails
    /// if somebody has it open, or changed it. If we took a change, `was` is how it was then.
    fn update(&self, path: &Path, id: &str, item: &Item, was: Option<Seen>) -> io::Result<()>;
    /// Notes that the server has this version of a file with the contents that are here. Fails if
    /// it isn't as it `was`.
    fn settle(&self, path: &Path, id: &str, item: &Item, was: Seen) -> io::Result<()>;
    /// Notes that something belongs to this item from now on. Its contents stay.
    fn adopt(&self, path: &Path, id: &str, item: &Item) -> io::Result<()>;
    /// Fails if something has the new name already.
    fn rename(&self, from: &Path, to: &Path) -> io::Result<()>;
    /// Only takes a folder that is empty.
    fn remove(&self, path: &Path, is_folder: bool) -> io::Result<Removed>;
    fn list(&self, path: &Path) -> io::Result<Vec<Found>>;
    /// Nothing if we didn't put it there.
    fn mark(&self, path: &Path) -> Option<Mark>;
    /// Copies a file that nobody writes to.
    fn stage(&self, path: &Path, theirs: &dyn Theirs) -> io::Result<(Seen, Staged)>;
    /// Whether the user can add something to a folder.
    fn lock(&self, path: &Path, is_locked: bool) -> io::Result<()>;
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
    if ["CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$"].contains(&stem.as_str()) || is_port("COM") || is_port("LPT") {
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
    for entry in entries {
        let item = Item::new(folder, &entry);
        let wanted = item.name.clone();
        let mut name = wanted.clone();
        let mut number = 2;
        while !taken.insert(name.to_lowercase()) {
            name = numbered(&wanted, Some(number));
            number += 1;
        }
        items.push((entry.id, Item { name, ..item }));
    }
    items
}

impl Shown {
    /// What was written down, or what the disk says if that is lost or damaged.
    pub fn read(file: &Path, disk: &impl Disk) -> io::Result<Self> {
        match Self::written(file) {
            Err(e) if e.kind() == ErrorKind::NotFound => {}
            Err(e) if matches!(e.kind(), ErrorKind::InvalidData | ErrorKind::UnexpectedEof) => {
                eprintln!("{} is damaged, so we look at what is on the disk: {e}", file.display());
            }
            shown => return shown,
        }
        Ok(Self::found_on(disk))
    }

    pub fn written(file: &Path) -> io::Result<Self> {
        Ok(serde_json::from_slice(&fs::read(file)?)?)
    }

    /// Puts it together from what is noted with each file and folder.
    fn found_on(disk: &impl Disk) -> Self {
        let mut shown = Self::default();
        let mut folders = vec![(TOP.to_string(), PathBuf::new())];
        while let Some((folder, path)) = folders.pop() {
            // Windows doesn't list a folder that was never opened, and asks for it later.
            let Ok(entries) = disk.list(&path) else { continue };
            for Found { name, is_folder, seen } in entries {
                let path = path.join(&name);
                let Some(mark) = disk.mark(&path).filter(|mark| !shown.items.contains_key(&mark.id)) else { continue };
                if is_folder {
                    folders.push((mark.id.clone(), path));
                }
                let item = Item {
                    parent: folder.clone(),
                    name,
                    is_folder,
                    version: mark.version,
                    size: mark.size.unwrap_or(seen.size),
                    created: 0,
                    updated: 0,
                    // Until the server says it.
                    rights: Rights::ALL,
                    key: 0,
                    // So that every file is looked at.
                    seen: None,
                    is_changed: false,
                    is_unsent: false,
                };
                shown.items.insert(mark.id, item);
            }
            // Those that aren't locked are unlocked for nothing.
            shown.locked.insert(folder.clone());
            shown.open.insert(folder);
        }
        shown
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

    /// Takes over the ID that an item has now.
    pub fn rekey(&mut self, old: &str, new: &str) {
        let Some(item) = self.items.remove(old) else { return };
        self.items.insert(new.into(), item);
        for item in self.items.values_mut().filter(|item| item.parent == old) {
            item.parent = new.into();
        }
        for ids in [&mut self.open, &mut self.pinned, &mut self.locked] {
            if ids.remove(old) {
                ids.insert(new.into());
            }
        }
        for now in self.was.values_mut().filter(|now| *now == old) {
            *now = new.into();
        }
        self.was.insert(old.into(), new.into());
    }

    /// Notes the new IDs on the disk.
    pub fn adopt_all(&mut self, disk: &impl Disk) {
        for (old, id) in self.was.clone() {
            let done = match self.path(&id).zip(self.items.get(&id)) {
                Some((path, item)) if disk.is_ours(&path, &old) => disk.adopt(&path, &id, item).is_ok(),
                Some((path, _)) => disk.is_ours(&path, &id),
                None => true,
            };
            if done {
                self.was.remove(&old);
            }
        }
    }

    pub(super) fn forget(&mut self, id: &str) {
        for id in self.with_contents(id) {
            self.items.remove(&id);
            self.open.remove(&id);
            self.pinned.remove(&id);
            self.locked.remove(&id);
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

    fn update(&mut self, id: &str, new: &Item, disk: &impl Disk) -> io::Result<()> {
        let path = self.path(id).ok_or(ErrorKind::NotFound)?;
        let old = &self.items[id];
        let was = old.seen.filter(|_| old.is_changed);
        let seen = match was {
            // Older contents don't replace newer ones.
            _ if new.is_unsent => return Ok(()),
            Some(was) if old.is_what_we_sent(new) => {
                disk.settle(&path, id, new, was)?;
                was
            }
            _ => {
                disk.update(&path, id, new, was)?;
                new.seen.expect("it is a file")
            }
        };
        let place = (old.parent.clone(), old.name.clone());
        self.items.insert(id.into(), Item { parent: place.0, name: place.1, seen: Some(seen), ..new.clone() });
        Ok(())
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
        // It is there if the agent was stopped before it could write that down.
        if disk.is_ours(&path, id) {
            // If it was changed, that is found the next time.
            if !new.is_folder && (new.is_unsent || disk.update(&path, id, new, None).is_err()) {
                self.items.insert(id.into(), Item { seen: None, ..new.clone() });
                return Ok(());
            }
        } else if new.is_unsent && !new.is_folder {
            // Nobody has the contents but us, and soon the server.
            return Ok(());
        } else {
            disk.create(&path, id, new)?;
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
            if is_elsewhere(self, id, new) {
                // It is tried again below.
                let _ = self.rename(id, new, disk);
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
                let can_go = !new.is_folder && !self.items[id].is_changed && e.kind() != ErrorKind::NotFound;
                if !can_go || self.remove(id, disk).is_err() {
                    problems.push(format!("{} can't be renamed: {e}", new.name));
                }
            }
        }
        for (id, new) in wanted {
            let done = match self.items.get(id) {
                None => self.create(id, new, disk),
                Some(old) => {
                    let is_new = (&old.version, old.is_changed, old.rights.include(Rights::EDIT)) != (&new.version, false, new.rights.include(Rights::EDIT));
                    let old = self.items.get_mut(id).expect("it was there");
                    old.key = new.key;
                    if new.is_folder || !is_new {
                        old.rights = new.rights;
                    }
                    if is_new && !new.is_folder { self.update(id, new, disk) } else { Ok(()) }
                }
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
    use super::super::fake::{Disk as Fake, file, folder};
    use super::*;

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
            ("COM¹", "_COM¹"),
            ("aux.tar.gz", "_aux.tar.gz"),
            ("nul .txt", "_nul .txt"),
            ("CONIN$", "_CONIN$"),
            ("...", ".._"),
            ("a\tb", "a_b"),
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
        disk.write("A/Notes", "own");
        disk.write("Two", "own");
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
    fn a_damaged_record_is_made_again() {
        let wanted = [folder("a", TOP, "A"), folder("b", "a", "B"), file("1", "b", "One", "v1"), file("2", "a", "Two", "v1")];
        let (before, disk) = start(&wanted);
        disk.write("A/Own", "own");
        let home = tempfile::tempdir().unwrap();
        let record = home.path().join("record");
        for content in ["", "{\"items\": [", "{\"items\": 5}"] {
            fs::write(&record, content).unwrap();
            let mut shown = Shown::read(&record, &disk).unwrap();
            assert_eq!(shown.items.keys().collect::<Vec<_>>(), ["1", "2", "a", "b"]);
            assert_eq!(shown.open, ["", "a", "b"].map(String::from).into());
            assert_eq!((shown.path("1"), &shown.items["1"].version), (before.path("1"), &Some("v1".into())));
            assert!(shown.apply(&wanted, &disk).is_empty());
            assert_eq!(disk.all(), ["A", "A/B", "A/B/One v1", "A/Own own", "A/Two v1"]);
        }
    }

    #[test]
    fn it_goes_on_after_it_was_stopped_halfway() {
        let (_, disk) = start(&[folder("a", TOP, "A"), file("1", "a", "One", "v1")]);
        let mut shown = Shown::default();
        assert!(shown.apply(&[folder("a", TOP, "A"), file("1", "a", "One", "v2")], &disk).is_empty());
        assert_eq!(disk.all(), ["A", "A/One v2"]);
    }
}
