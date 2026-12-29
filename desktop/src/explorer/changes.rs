//! What was changed in the folder, found by comparing it with what we put there.
//!
//! Nobody has to tell of each change, so nothing is missed that happened while we didn't run. It
//! also doesn't matter how a program saves: many write a new file and give it the name of the old
//! one, and that is still the old file with new contents.

use std::collections::{BTreeSet, HashMap, HashSet, VecDeque};
use std::io;
use std::path::{Path, PathBuf};

use platrium_sync::{Entry, Error, Result, Rights, Staged, Unsent, is_temporary};

use super::shown::{Disk, Item, Seen, Shown, TOP};

/// Takes what was changed, to send it to the server. See the functions of `Sync` with these names.
pub trait Theirs: Send + Sync {
    fn epoch(&self) -> Result<i64>;
    fn knows(&self, id: &str) -> bool;
    fn stage(&self, from: &mut std::fs::File) -> Result<Staged>;
    fn add(&self, folder: &str, name: &str, content: Option<Staged>) -> Result<Entry>;
    fn save(&self, id: &str, base: Option<&str>, content: Staged) -> Result<()>;
    fn arrange(&self, id: &str, folder: &str, name: Option<&str>) -> Result<()>;
    fn delete_all(&self, id: &str) -> Result<()>;
}

/// Something in a folder on the disk.
pub struct Found {
    pub name: String,
    pub is_folder: bool,
    pub seen: Seen,
}

/// What was noted with a file or folder when we put it there.
pub struct Mark {
    pub id: String,
    /// Whether its contents are as we know them.
    pub is_synced: bool,
    /// The version that it was made from, and the size of that.
    pub version: Option<String>,
    pub size: Option<u64>,
}

/// Copies of changed files, with how the file was then.
pub type Copies = HashMap<PathBuf, (Seen, Staged)>;

#[derive(Default)]
pub struct Taken {
    /// Files that have to be copied. Then it goes on.
    pub needed: Vec<PathBuf>,
    /// Folders that were never opened, but something was put into them.
    pub closed: BTreeSet<String>,
    /// What stays on this computer, and why.
    pub refused: Vec<Unsent>,
    /// Something didn't work and has to be tried again.
    pub is_unfinished: bool,
}

struct Node {
    /// Where its folder is in the list.
    folder: Option<usize>,
    path: PathBuf,
    name: String,
    is_folder: bool,
    seen: Seen,
    mark: Option<Mark>,
    /// Of what we put there.
    id: Option<String>,
    /// Another file took the place of ours.
    is_new_file: bool,
    /// Something took its place, and a program is about to delete it.
    is_over: bool,
}

/// Windows and programs make these for themselves.
fn is_ignored(name: &str) -> bool {
    is_temporary(name) || name.eq_ignore_ascii_case("desktop.ini") || name.eq_ignore_ascii_case("thumbs.db")
}

fn text(path: &Path) -> String {
    path.iter().map(|part| part.to_string_lossy()).collect::<Vec<_>>().join("/")
}

impl Shown {
    /// Everything on the disk that may matter, with a folder before what is in it, and the folders
    /// whose contents were read. Nothing if there is no folder at all.
    fn look(&self, disk: &impl Disk, theirs: &dyn Theirs) -> Option<(Vec<Node>, HashSet<String>)> {
        let places: HashMap<(&str, &str), &String> = self.items.iter().map(|(id, item)| ((item.parent.as_str(), item.name.as_str()), id)).collect();
        let (mut nodes, mut read) = (Vec::<Node>::new(), HashSet::new());
        let mut folders = VecDeque::from([(None, PathBuf::new())]);
        while let Some((folder, path)) = folders.pop_front() {
            let entries = match disk.list(&path) {
                Ok(entries) => entries,
                Err(_) if folder.is_none() => return None,
                // Nothing in it is taken for deleted.
                Err(_) => continue,
            };
            let folder_id = folder.map_or(Some(TOP.to_string()), |at: usize| nodes[at].id.clone());
            read.extend(folder_id.clone());
            for Found { name, is_folder, seen } in entries {
                let path = path.join(&name);
                let place = folder_id.as_deref().and_then(|folder| places.get(&(folder, name.as_str())));
                // Files are only opened if they look different.
                let is_same = !is_folder && place.is_some_and(|id| self.items[*id].seen == Some(seen));
                let mark = if is_same { None } else { self.mark(&path, disk) };
                let id = if is_same { place.map(|id| id.to_string()) } else { mark.as_ref().map(|m| m.id.clone()) };
                let id = id.filter(|id| self.items.get(id).is_some_and(|item| item.is_folder == is_folder));
                if id.is_none() && (is_ignored(&name) || mark.as_ref().is_some_and(|m| theirs.knows(&m.id))) {
                    // It is not for us, or we are about to put it into the record.
                    continue;
                }
                let is_open = id.as_ref().is_none_or(|id| self.open.contains(id));
                if is_folder && is_open {
                    folders.push_back((Some(nodes.len()), path.clone()));
                }
                nodes.push(Node { folder, path, name, is_folder, seen, mark, id, is_new_file: false, is_over: false });
            }
        }
        Some((nodes, read))
    }

    fn mark(&self, path: &Path, disk: &impl Disk) -> Option<Mark> {
        let mark = disk.mark(path)?;
        Some(Mark { id: self.was.get(&mark.id).cloned().unwrap_or(mark.id), ..mark })
    }

    /// The folder at a path, if it is ours.
    fn folder_at(&self, path: &Path) -> Option<&str> {
        path.iter().try_fold(TOP, |folder, name| {
            let name = name.to_string_lossy().to_lowercase();
            let is_it = |item: &Item| item.is_folder && item.parent == folder && item.name.to_lowercase() == name;
            self.items.iter().find(|(_, item)| is_it(item)).map(|(id, _)| id.as_str())
        })
    }

    /// Hands over what was changed in the folder. `touched` is where something happened.
    pub fn take(&mut self, touched: &HashSet<PathBuf>, disk: &impl Disk, theirs: &dyn Theirs, copies: &mut Copies) -> Taken {
        let mut taken = Taken::default();
        for path in touched {
            if let Some(folder) = path.parent().and_then(|parent| self.folder_at(parent))
                && !self.open.contains(folder)
            {
                taken.closed.insert(folder.into());
            }
        }
        let Some((mut nodes, read)) = self.look(disk, theirs) else { return taken };
        self.look_closer(&mut nodes, disk);
        self.tell_apart(&mut nodes);
        for at in 0..nodes.len() {
            if nodes[at].is_over {
                continue;
            }
            let folder = match nodes[at].folder {
                None => Some(TOP.to_string()),
                Some(folder) => nodes[folder].id.clone(),
            };
            // Without its folder, there is no place for it.
            let Some(folder) = folder else { continue };
            let node = &nodes[at];
            let done = match &node.id {
                Some(id) => self.take_known(&id.clone(), &folder, node, disk, theirs, copies, &mut taken).map(|()| Some(id.clone())),
                None => self.take_new(&folder, node, disk, theirs, copies, &mut taken),
            };
            match done {
                Ok(id) => nodes[at].id = id,
                Err(Error::Refused(why)) => taken.refused.push(Unsent { path: text(&nodes[at].path), problem: Some(why) }),
                Err(Error::Invalid) => taken.refused.push(Unsent { path: text(&nodes[at].path), problem: Some(Error::Invalid.to_string()) }),
                Err(e) => {
                    eprintln!("{} can't be sent yet: {e}", nodes[at].path.display());
                    taken.is_unfinished = true;
                }
            }
        }
        // What was put into a folder that nobody looked into may be what is missing.
        if taken.closed.is_empty() {
            self.take_deletions(&nodes, &read, theirs, &mut taken);
        }
        taken
    }

    /// A file that looks like the one that was there may be another one, which is missed elsewhere.
    fn look_closer(&self, nodes: &mut [Node], disk: &impl Disk) {
        let found: HashSet<&String> = nodes.iter().filter_map(|node| node.id.as_ref()).collect();
        let missed: Vec<Seen> = self.items.iter().filter(|(id, _)| !found.contains(id)).filter_map(|(_, item)| item.seen).collect();
        for node in nodes.iter_mut().filter(|node| !node.is_folder && node.mark.is_none() && missed.contains(&node.seen)) {
            node.mark = self.mark(&node.path, disk);
            if let Some(mark) = &node.mark
                && self.items.contains_key(&mark.id)
            {
                node.id = Some(mark.id.clone());
            }
        }
    }

    /// Makes sure that each item is there once, and finds files that took the place of others.
    fn tell_apart(&self, nodes: &mut [Node]) {
        let is_at_home = |node: &Node, nodes: &[Node], item: &Item| {
            let folder = node.folder.map_or(Some(TOP), |at| nodes[at].id.as_deref());
            folder == Some(item.parent.as_str()) && node.name == item.name
        };
        let mut found: HashMap<String, usize> = HashMap::new();
        for at in 0..nodes.len() {
            let Some(id) = nodes[at].id.clone() else { continue };
            let copy = match found.get(&id) {
                Some(_) if !is_at_home(&nodes[at], nodes, &self.items[&id]) => at,
                other => {
                    let other = other.copied();
                    found.insert(id, at);
                    match other {
                        Some(other) => other,
                        None => continue,
                    }
                }
            };
            nodes[copy].id = None;
        }
        let homes: HashMap<(&str, &str), &String> = self.items.iter().filter(|(_, item)| !item.is_folder).map(|(id, item)| ((item.parent.as_str(), item.name.as_str()), id)).collect();
        for at in 0..nodes.len() {
            let node = &nodes[at];
            if node.id.is_some() || node.mark.is_some() || node.is_folder {
                continue;
            }
            let folder = node.folder.map_or(Some(TOP), |at| nodes[at].id.as_deref());
            let Some(id) = folder.and_then(|folder| homes.get(&(folder, node.name.as_str()))).map(|id| id.to_string()) else { continue };
            match found.get(&id) {
                // The old one has another name now, and stays.
                Some(old) if !is_ignored(&nodes[*old].name) => {}
                old => {
                    if let Some(old) = old {
                        (nodes[*old].id, nodes[*old].is_over) = (None, true);
                    }
                    (nodes[at].id, nodes[at].is_new_file) = (Some(id), true);
                }
            }
        }
    }

    #[allow(clippy::too_many_arguments)]
    fn take_known(&mut self, id: &str, folder: &str, node: &Node, disk: &impl Disk, theirs: &dyn Theirs, copies: &mut Copies, taken: &mut Taken) -> Result<()> {
        let item = self.items.get_mut(id).expect("it was found there");
        if (item.parent.as_str(), &item.name) != (folder, &node.name) {
            let arranged = theirs.arrange(id, folder, Some(node.name.as_str()).filter(|name| *name != item.name));
            // Also if it is refused: then it is moved back from there.
            (item.parent, item.name) = (folder.into(), node.name.clone());
            match arranged {
                Err(Error::Gone) => {}
                Err(Error::Refused(why)) => eprintln!("{} goes back: {why}", node.path.display()),
                arranged => arranged?,
            }
        }
        if node.is_folder || !node.is_new_file && node.mark.is_none() {
            return Ok(());
        }
        let is_changed = node.is_new_file || node.mark.as_ref().is_some_and(|mark| !mark.is_synced);
        if !is_changed || item.seen == Some(node.seen) && !node.is_new_file {
            item.seen = Some(node.seen);
            return Ok(());
        }
        if !item.rights.include(Rights::EDIT) {
            return Err(Error::Refused("this file can't be changed".into()));
        }
        let Some(copy) = copy_of(node, copies) else {
            taken.needed.push(node.path.clone());
            return Ok(());
        };
        match theirs.save(id, item.version.as_deref(), copy) {
            Err(Error::Gone) => {
                // Somebody deleted it on the server. The next time, it is a new file.
                self.forget(id);
                taken.is_unfinished = true;
                return Ok(());
            }
            saved => saved?,
        }
        (item.seen, item.is_changed) = (Some(node.seen), true);
        if node.is_new_file {
            disk.adopt(&node.path, id, item)?;
        }
        Ok(())
    }

    fn take_new(&mut self, folder: &str, node: &Node, disk: &impl Disk, theirs: &dyn Theirs, copies: &mut Copies, taken: &mut Taken) -> Result<Option<String>> {
        if !self.items.get(folder).is_some_and(|folder| folder.rights.include(Rights::CREATE)) {
            let why = if folder == TOP { "files can only be in one of your drives" } else { "nothing can be added to this folder" };
            return Err(Error::Refused(why.into()));
        }
        let content = if node.is_folder {
            None
        } else {
            let copy = copy_of(node, copies);
            if copy.is_none() {
                taken.needed.push(node.path.clone());
                return Ok(None);
            }
            copy
        };
        let entry = theirs.add(folder, &node.name, content)?;
        let item = Item {
            parent: folder.into(),
            name: node.name.clone(),
            seen: (!node.is_folder).then_some(node.seen),
            is_changed: !node.is_folder,
            ..Item::new(folder, &entry)
        };
        if node.is_folder {
            self.open.insert(entry.id.clone());
        }
        self.items.insert(entry.id.clone(), item.clone());
        disk.adopt(&node.path, &entry.id, &item)?;
        Ok(Some(entry.id))
    }

    fn take_deletions(&mut self, nodes: &[Node], read: &HashSet<String>, theirs: &dyn Theirs, taken: &mut Taken) {
        let found: HashSet<&str> = nodes.iter().filter_map(|node| node.id.as_deref()).collect();
        // With a folder goes everything in it.
        let is_missing = |item: &Item| read.contains(&item.parent) && (item.parent == TOP || found.contains(item.parent.as_str()));
        let missing: Vec<_> = self.items.iter().filter(|(id, item)| !found.contains(id.as_str()) && is_missing(item)).map(|(id, _)| id.clone()).collect();
        for id in missing {
            // A drive is put back.
            let deleted = if self.items[&id].parent == TOP { Ok(()) } else { theirs.delete_all(&id) };
            match deleted {
                Ok(()) | Err(Error::Gone) => self.forget(&id),
                Err(Error::Refused(why)) => {
                    eprintln!("{} comes back: {why}", self.items[&id].name);
                    self.forget(&id);
                }
                Err(e) => {
                    eprintln!("{} can't be deleted yet: {e}", self.items[&id].name);
                    taken.is_unfinished = true;
                }
            }
        }
    }
}

/// Only if the file is still as it was then.
fn copy_of(node: &Node, copies: &mut Copies) -> Option<Staged> {
    copies.remove(&node.path).filter(|(seen, _)| *seen == node.seen).map(|(_, copy)| copy)
}

/// What `take` needs. Returns whether all of it could be copied.
pub fn copy(needed: Vec<PathBuf>, disk: &impl Disk, theirs: &dyn Theirs, copies: &mut Copies) -> bool {
    let mut is_all = true;
    for path in needed {
        match disk.stage(&path, theirs) {
            Ok(copy) => drop(copies.insert(path, copy)),
            // A program is still writing to it, or it is gone again.
            Err(e) => {
                if !matches!(e.kind(), io::ErrorKind::NotFound | io::ErrorKind::WouldBlock) {
                    eprintln!("{} can't be read yet: {e}", path.display());
                }
                is_all = false;
            }
        }
    }
    is_all
}

#[cfg(test)]
mod tests {
    use std::path::Path;

    use super::super::fake::{Disk as FakeDisk, Theirs as FakeTheirs};
    use super::*;

    struct Test {
        disk: FakeDisk,
        theirs: FakeTheirs,
        shown: Shown,
    }

    impl Test {
        /// With `D/{A/One, Two, V/Seen}`, where V is only for looking.
        fn new() -> Self {
            let mut test = Self { disk: FakeDisk::default(), theirs: FakeTheirs::default(), shown: Shown::default() };
            let wanted = test.theirs.wanted();
            assert_eq!(test.shown.apply(&wanted, &test.disk), Vec::<String>::new());
            test.shown.open = ["", "d", "a", "v"].map(String::from).into();
            test
        }

        /// Returns what is refused.
        fn take(&mut self) -> Vec<String> {
            let mut copies = Copies::new();
            let mut refused = Vec::new();
            for _ in 0..5 {
                let taken = self.shown.take(&HashSet::new(), &self.disk, &self.theirs, &mut copies);
                refused = taken.refused.into_iter().map(|unsent| unsent.path).collect();
                if taken.needed.is_empty() && !taken.is_unfinished {
                    assert!(copies.is_empty());
                    break;
                }
                copy(taken.needed, &self.disk, &self.theirs, &mut copies);
            }
            refused
        }

        /// Everything goes to the server, and comes from there.
        fn sync(&mut self) -> Vec<String> {
            let refused = self.take();
            for (old, new) in self.theirs.send() {
                self.shown.rekey(&old, &new);
            }
            self.shown.adopt_all(&self.disk);
            let wanted = self.theirs.wanted();
            assert_eq!(self.shown.apply(&wanted, &self.disk), Vec::<String>::new());
            refused
        }

        fn take_calls(&mut self) -> Vec<String> {
            self.theirs.calls();
            self.take();
            self.theirs.calls()
        }
    }

    #[test]
    fn changes_are_found_without_the_record() {
        let mut test = Test::new();
        test.disk.write("D/A/One", "new");
        test.disk.write("D/A/Three", "3");
        test.disk.delete("D/Two");
        test.theirs.server_saves("1", "theirs");
        test.shown = Shown::read(Path::new("not there"), &test.disk).unwrap();
        test.sync();
        test.sync();
        // Nothing is deleted only because we don't know, and no change is lost.
        let paths = test.theirs.paths();
        assert!(paths.contains(&"D/Two 2".into()) && paths.contains(&"D/A/Three 3".into()), "{paths:?}");
        assert!(paths.iter().any(|p| p.ends_with(" new")), "{paths:?}");
        assert_eq!(test.disk.read("D/Two"), "2");
        assert!(test.take_calls().is_empty());
    }

    #[test]
    fn nothing_is_sent_if_nothing_changed() {
        let mut test = Test::new();
        assert!(test.take_calls().is_empty());
    }

    #[test]
    fn a_change_is_sent_once() {
        let mut test = Test::new();
        test.disk.write("D/Two", "new");
        assert!(test.take().is_empty());
        assert_eq!(test.theirs.calls(), ["save 2 v1 new"]);
        assert!(test.take_calls().is_empty());
        test.sync();
        assert!(test.disk.is_synced("D/Two") && !test.shown.items["2"].is_changed);
        assert_eq!(test.disk.read("D/Two"), "new");
    }

    #[test]
    fn a_newer_version_from_the_server_wins_only_over_what_was_sent() {
        let mut test = Test::new();
        test.disk.write("D/Two", "mine");
        test.theirs.server_saves("2", "theirs");
        // It isn't taken yet, so it stays.
        let wanted = test.theirs.wanted();
        assert_eq!(test.shown.apply(&wanted, &test.disk).len(), 1);
        assert_eq!(test.disk.read("D/Two"), "mine");
        test.take();
        test.theirs.send();
        test.theirs.server_saves("2", "newer");
        let wanted = test.theirs.wanted();
        assert!(test.shown.apply(&wanted, &test.disk).is_empty());
        assert_eq!(test.disk.read("D/Two"), "newer");
        assert!(test.take_calls().is_empty());
    }

    #[test]
    fn new_folders_arrive_with_everything_in_them() {
        let mut test = Test::new();
        for path in ["D/New", "D/New/Deep"] {
            test.disk.mkdir(path);
        }
        test.disk.write("D/New/Deep/File", "hello");
        test.disk.write("D/New/~$File", "a program's");
        test.sync();
        assert_eq!(test.theirs.paths(), ["D", "D/A", "D/A/One 1", "D/New", "D/New/Deep", "D/New/Deep/File hello", "D/Two 2", "D/V", "D/V/Seen s"]);
        assert!(test.disk.is_synced("D/New/Deep/File") && test.take_calls().is_empty());
        // They are as any other now.
        test.disk.rename("D/New/Deep/File", "D/File");
        test.disk.write("D/File", "hello again");
        test.sync();
        assert_eq!(test.theirs.paths()[3], "D/File hello again");
    }

    #[test]
    fn moves_and_new_names_keep_the_item() {
        let mut test = Test::new();
        test.disk.rename("D/A", "D/B");
        test.disk.rename("D/Two", "D/B/Deux");
        // The names change places.
        test.disk.rename("D/B/One", "D/Two");
        assert!(test.take().is_empty());
        assert_eq!(test.theirs.calls(), ["arrange a d B", "arrange 1 d Two", "arrange 2 a Deux"]);
        test.sync();
        assert!(test.take_calls().is_empty());
        assert_eq!(test.disk.all(), ["D", "D/B", "D/B/Deux 2", "D/Two 1", "D/V", "D/V/Seen s"]);
    }

    #[test]
    fn a_folder_can_go_into_one_that_was_in_it() {
        let mut test = Test::new();
        test.disk.mkdir("D/A/B");
        test.sync();
        let b = test.shown.items.iter().find(|(_, item)| item.name == "B").unwrap().0.clone();
        test.theirs.calls();
        test.disk.rename("D/A/B", "D/B");
        test.disk.rename("D/A", "D/B/A");
        test.take();
        assert_eq!(test.theirs.calls(), [format!("arrange {b} d -"), format!("arrange a {b} -")]);
    }

    #[test]
    fn deletions_are_sent_once_for_a_folder() {
        let mut test = Test::new();
        test.disk.delete("D/A");
        test.take();
        assert_eq!(test.theirs.calls(), ["delete a"]);
        assert!(!test.shown.items.contains_key("1"));
        assert!(test.take_calls().is_empty());
    }

    #[test]
    fn nothing_is_deleted_if_the_folder_can_not_be_read() {
        let mut test = Test::new();
        test.disk.unreadable("D/A");
        assert!(test.take_calls().is_empty());
        test.disk.unreadable("");
        assert!(test.take_calls().is_empty());
        assert_eq!(test.shown.items.len(), 6);
    }

    #[test]
    fn programs_can_save_in_every_way() {
        // Writes another file and gives it the name.
        let mut test = Test::new();
        test.disk.write("D/x.tmp", "saved");
        test.disk.delete("D/Two");
        test.disk.rename("D/x.tmp", "D/Two");
        test.take();
        assert_eq!(test.theirs.calls(), ["save 2 v1 saved"]);
        test.sync();
        // Moves the old one away first, and deletes it late.
        test.disk.write("D/~WRD1.tmp", "again");
        test.disk.rename("D/Two", "D/~WRL1.tmp");
        test.disk.rename("D/~WRD1.tmp", "D/Two");
        test.take();
        assert_eq!(test.theirs.calls(), ["save 2 v2 again"]);
        test.disk.delete("D/~WRL1.tmp");
        assert!(test.take_calls().is_empty());
        test.sync();
        // Leaves the old one there as a backup, which is the file that everybody has a link to.
        test.disk.rename("D/Two", "D/Two.bak");
        test.disk.write("D/Two", "third");
        test.take();
        assert_eq!(test.theirs.calls(), ["arrange 2 d Two.bak", "add d Two third"]);
    }

    #[test]
    fn what_is_not_allowed_is_undone_or_stays_here() {
        let mut test = Test::new();
        test.disk.write("Top", "no");
        test.disk.write("D/V/New", "no");
        test.disk.write("D/V/Seen", "no");
        assert_eq!(test.take(), ["Top", "D/V/New", "D/V/Seen"]);
        assert!(test.theirs.calls().is_empty());
        assert_eq!(test.disk.read("D/V/Seen"), "no");
        test.disk.delete("Top");
        test.disk.delete("D/V/New");

        let mut test = Test::new();
        test.disk.rename("D/V/Seen", "D/V/Other");
        test.disk.rename("D/Two", "D/V/Two");
        test.disk.rename("D", "E");
        test.sync();
        test.disk.delete("D/V/Seen");
        test.sync();
        assert_eq!(test.disk.all(), ["D", "D/A", "D/A/One 1", "D/Two 2", "D/V", "D/V/Seen s"]);
        test.disk.delete("D");
        assert!(test.take().is_empty());
        assert!(test.theirs.calls().iter().all(|call| !call.starts_with("delete")));
    }

    #[test]
    fn a_change_wins_over_a_deletion_on_the_server() {
        let mut test = Test::new();
        test.disk.write("D/A/One", "mine");
        test.theirs.server_deletes("a");
        test.sync();
        assert_eq!(test.disk.read("D/A/One"), "mine");
        test.sync();
        test.sync();
        assert_eq!(test.theirs.paths(), ["D", "D/A", "D/A/One mine", "D/Two 2", "D/V", "D/V/Seen s"]);
    }

    #[test]
    fn what_is_put_into_a_closed_folder_is_not_lost() {
        let mut test = Test::new();
        test.shown.open.remove("a");
        test.disk.unreadable("D/A");
        test.disk.rename("D/Two", "D/A/Two");
        let touched = HashSet::from([PathBuf::from("d/a/two")]);
        let taken = test.shown.take(&touched, &test.disk, &test.theirs, &mut Copies::new());
        assert_eq!(taken.closed, BTreeSet::from(["a".to_string()]));
        assert!(test.theirs.calls().is_empty());
    }

    #[test]
    fn a_copy_of_ours_is_a_file_of_its_own() {
        let mut test = Test::new();
        test.disk.copy("D/Two", "D/A/Two");
        test.take();
        assert_eq!(test.theirs.calls(), ["add a Two 2"]);
        assert!(test.disk.is_ours(Path::new("D/Two"), "2") && !test.disk.is_ours(Path::new("D/A/Two"), "2"));
    }

    #[test]
    fn an_interrupted_start_doesn_t_add_things_twice() {
        let mut test = Test::new();
        let before = test.shown.clone();
        test.disk.write("D/New", "new");
        test.disk.write("D/Two", "changed");
        test.take();
        test.theirs.calls();
        // The record was not written.
        test.shown = before;
        let wanted = test.theirs.wanted();
        test.shown.apply(&wanted, &test.disk);
        test.sync();
        test.sync();
        assert_eq!(test.theirs.paths(), ["D", "D/A", "D/A/One 1", "D/New new", "D/Two changed", "D/V", "D/V/Seen s"]);
        assert_eq!(test.disk.all().len(), 7);
        assert!(test.take_calls().is_empty());
    }
}
