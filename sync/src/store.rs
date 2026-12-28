//! What is known about an account's files, in an SQLite file of its own.
//!
//! Each item has two sides: what the server has, and what is shown here. They differ in what was
//! changed here and not sent yet. So a change is never lost, and what to send is the difference.

use std::collections::HashMap;
use std::fs;
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
use std::time::{SystemTime, UNIX_EPOCH};

use rusqlite::types::Value;
use serde::{Deserialize, Serialize};
use rusqlite::{Connection, OpenFlags, OptionalExtension, Params, Row, params};

use super::names::{clean, is_temporary, numbered};
use super::server::{Item, Rights};
use super::{Error, Result};

/// Raise it when the tables change. An older file is thrown away and everything is listed again.
const VERSION: i64 = 2;

const TABLES: &str = "
    CREATE TABLE counter (next INTEGER NOT NULL);
    INSERT INTO counter VALUES (1);
    -- The drives, and how far their feeds were read.
    CREATE TABLE drive (id TEXT PRIMARY KEY, token TEXT NOT NULL);
    CREATE TABLE item (
        key INTEGER PRIMARY KEY AUTOINCREMENT, -- never changes, and is never used again
        number INTEGER NOT NULL UNIQUE, -- never used again, see Entry
        id TEXT NOT NULL UNIQUE, -- the server's, or 'local:…' until it has one
        folder INTEGER NOT NULL,
        drive TEXT NOT NULL,
        rights INTEGER NOT NULL,
        created INTEGER NOT NULL,

        -- What the server has.
        there_parent TEXT, -- nothing for a drive, '' if the server doesn't have the item
        there_name TEXT NOT NULL DEFAULT '',
        version TEXT,
        size INTEGER NOT NULL DEFAULT 0,
        updated INTEGER NOT NULL DEFAULT 0,
        listed INTEGER NOT NULL DEFAULT 0,

        -- What is shown here.
        parent TEXT, -- '' if it was deleted
        name TEXT NOT NULL,  -- cleaned
        shown TEXT NOT NULL, -- the same, or with a number if there are several in the folder
        moved INTEGER NOT NULL DEFAULT 0,   -- here, so the server doesn't decide the parent
        renamed INTEGER NOT NULL DEFAULT 0, -- here, so the server doesn't decide the name
        content TEXT, -- the file with contents that the server doesn't have
        base TEXT,    -- the version they were made from
        modified INTEGER, -- when this version was saved here, if it was

        -- How sending goes.
        tried_parent TEXT, -- where it may have been created without an answer
        tried_name TEXT,
        problem TEXT -- what the server said when it refused
    );
    CREATE INDEX item_name ON item (parent, name);
    CREATE INDEX item_shown ON item (parent, shown);
    CREATE INDEX item_there ON item (there_parent);
    CREATE INDEX item_unsent ON item (key) WHERE there_parent = '' OR moved OR renamed OR content IS NOT NULL;
";

/// Where items are that were deleted here. The same for ones that the server doesn't have.
pub const NOWHERE: &str = "";
const LOCAL: &str = "local:";

/// How much is known about what is in a folder.
#[derive(Clone, Copy, PartialEq, PartialOrd)]
pub enum Listed {
    No = 0,
    /// It is being listed, or was not finished. What changes in it is taken note of already.
    Followed = 1,
    Fully = 2,
}

/// A drive, a folder or a file as this computer shows it.
#[derive(Clone, Debug, PartialEq)]
pub struct Entry {
    /// Stands for an item, and for a file only as long as nobody else saves it. So whoever has it
    /// open keeps the contents they know, as if the new version had been moved over the old one.
    pub number: u64,
    pub id: String,
    pub name: String,
    pub is_folder: bool,
    pub is_drive: bool,
    /// Nothing if the server doesn't have the file yet.
    pub version: Option<String>,
    pub size: u64,
    /// In milliseconds since 1970.
    pub created: i64,
    pub updated: i64,
    pub rights: Rights,
    /// Stays the same also when the server gives it another ID.
    pub key: i64,
    /// Whether the server doesn't have these contents, or the folder.
    pub is_unsent: bool,
}

/// Everything about an item, for changing it.
#[derive(Clone, Debug)]
pub struct Known {
    pub key: i64,
    pub number: u64,
    pub id: String,
    pub is_folder: bool,
    pub drive: String,
    pub rights: Rights,
    pub there_parent: Option<String>,
    pub there_name: String,
    pub version: Option<String>,
    pub size: u64,
    pub parent: Option<String>,
    pub name: String,
    pub moved: bool,
    pub renamed: bool,
    pub content: Option<String>,
    pub base: Option<String>,
    pub tried: Option<(String, String)>,
    pub problem: Option<String>,
}

impl Known {
    /// The server never had it, or didn't say so yet.
    pub fn is_local(&self) -> bool {
        self.id.starts_with(LOCAL)
    }

    /// The server had it, but it is gone there, and here are contents that nobody else has.
    pub fn is_lost(&self) -> bool {
        !self.is_local() && self.there_parent.as_deref() == Some(NOWHERE)
    }

    pub fn is_deleted(&self) -> bool {
        self.parent.as_deref() == Some(NOWHERE)
    }
}

/// Something that the server doesn't have yet.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Unsent {
    pub path: String,
    /// Why, if the server refused it.
    pub problem: Option<String>,
}

const ENTRY: &str = "SELECT number, id, shown, folder, parent IS NULL, version, size, created, coalesce(modified, updated), rights, content, key, there_parent IS '' FROM item ";
const KNOWN: &str = "SELECT key, number, id, folder, drive, rights, there_parent, there_name, version, size, parent, name, moved, renamed, content, base,
    tried_parent, tried_name, problem FROM item ";
/// The folder and everything in it, on the server.
const INSIDE: &str = "WITH RECURSIVE inside(id) AS (SELECT ?1 UNION SELECT item.id FROM item JOIN inside ON item.there_parent = inside.id) ";

pub struct Store {
    db: Connection,
    /// Where contents are that the server doesn't have.
    contents: PathBuf,
    /// Where they go if there is no other place for them.
    rescue: PathBuf,
}

impl Store {
    /// `folder` is for the store alone.
    pub fn open(folder: &Path, rescue: &Path) -> Result<Self> {
        let file = folder.join("files.db");
        let connect = || -> Result<Self> {
            let db = Connection::open(&file)?;
            db.busy_timeout(std::time::Duration::from_secs(5))?;
            db.pragma_update(None, "journal_mode", "WAL")?;
            // After a power failure, the last changes on the server are read from the feed again.
            // For those made here, see `sync`.
            db.pragma_update(None, "synchronous", "NORMAL")?;
            Ok(Self { db, contents: folder.join("contents"), rescue: rescue.into() })
        };
        fs::create_dir_all(folder.join("contents"))?;
        let store = connect()?;
        let version: i64 = store.db.pragma_query_value(None, "user_version", |r| r.get(0))?;
        if version == VERSION {
            store.tidy()?;
            return Ok(store);
        }
        for content in fs::read_dir(&store.contents)? {
            let content = content?;
            store.rescue(&content.path(), &content.file_name().to_string_lossy())?;
        }
        drop(store);
        for ending in ["", "-wal", "-shm"] {
            let mut file = file.as_os_str().to_owned();
            file.push(ending);
            remove_file(Path::new(&file))?;
        }
        let store = connect()?;
        store.db.execute_batch(&format!("BEGIN; {TABLES} PRAGMA user_version = {VERSION}; PRAGMA application_id = {}; COMMIT;", now() as i32))?;
        Ok(store)
    }

    /// Deletes contents that no item has, such as those of a deleted file that was still open.
    fn tidy(&self) -> Result<()> {
        for content in fs::read_dir(&self.contents)? {
            let content = content?;
            if self.one("SELECT 1 FROM item WHERE content = ?", [content.file_name().to_string_lossy()], |_| Ok(()))?.is_none() {
                remove_file(&content.path())?;
            }
        }
        Ok(())
    }

    fn change(&self, sql: &str, params: impl Params) -> Result<usize> {
        Ok(self.db.prepare_cached(sql)?.execute(params)?)
    }

    fn all<T>(&self, sql: &str, params: impl Params, read: impl FnMut(&Row) -> rusqlite::Result<T>) -> Result<Vec<T>> {
        Ok(self.db.prepare_cached(sql)?.query_map(params, read)?.collect::<rusqlite::Result<_>>()?)
    }

    fn one<T>(&self, sql: &str, params: impl Params, read: impl FnOnce(&Row) -> rusqlite::Result<T>) -> Result<Option<T>> {
        Ok(self.db.prepare_cached(sql)?.query_row(params, read).optional()?)
    }

    /// All or nothing.
    pub fn together<T>(&self, change: impl FnOnce() -> Result<T>) -> Result<T> {
        self.db.execute_batch("SAVEPOINT change")?;
        let changed = change();
        self.db.execute_batch(if changed.is_ok() { "RELEASE change" } else { "ROLLBACK TO change; RELEASE change" })?;
        changed
    }

    /// Makes sure that a power failure can't undo what was changed.
    pub fn sync(&self) -> Result<()> {
        self.db.pragma_update(None, "synchronous", "FULL")?;
        let written = self.change("UPDATE counter SET next = next + 1", []);
        self.db.pragma_update(None, "synchronous", "NORMAL")?;
        written.map(|_| ())
    }

    fn next(&self) -> Result<u64> {
        Ok(self.one("UPDATE counter SET next = next + 1 RETURNING next", [], |r| r.get(0))?.expect("there is a counter"))
    }

    pub fn epoch(&self) -> Result<i64> {
        Ok(self.db.pragma_query_value(None, "application_id", |r| r.get(0))?)
    }

    // What is shown here

    pub fn entry(&self, number: u64) -> Result<Entry> {
        self.one(&format!("{ENTRY} WHERE number = ? AND parent IS NOT ''"), [number], |r| self.read_entry(r))?.ok_or(Error::Gone)
    }

    /// The drives, or what is in a folder as far as it is known.
    pub fn children(&self, folder: Option<&str>) -> Result<Vec<Entry>> {
        self.all(&format!("{ENTRY} WHERE parent IS ? ORDER BY number"), [folder], |r| self.read_entry(r))
    }

    pub fn child(&self, folder: Option<&str>, name: &str) -> Result<Option<Entry>> {
        self.one(&format!("{ENTRY} WHERE parent IS ? AND shown = ?"), params![folder, name], |r| self.read_entry(r))
    }

    /// The folder that something is in. Nothing for a drive.
    pub fn parent(&self, number: u64) -> Result<Option<u64>> {
        self.one("SELECT number FROM item WHERE id = (SELECT parent FROM item WHERE number = ?)", [number], |r| r.get(0))
    }

    fn read_entry(&self, row: &Row) -> rusqlite::Result<Entry> {
        let mut entry = Entry {
            number: row.get(0)?,
            id: row.get(1)?,
            name: row.get(2)?,
            is_folder: row.get(3)?,
            is_drive: row.get(4)?,
            version: row.get(5)?,
            size: row.get(6)?,
            created: row.get(7)?,
            updated: row.get(8)?,
            rights: Rights(row.get(9)?),
            key: row.get(11)?,
            is_unsent: row.get(12)?,
        };
        let content = row.get::<_, Option<String>>(10)?;
        entry.is_unsent |= content.is_some();
        if let Some(content) = content
            && let Ok(about) = fs::metadata(self.content(&content))
        {
            (entry.size, entry.updated) = (about.len(), modified(&about));
        }
        Ok(entry)
    }

    pub fn content(&self, name: &str) -> PathBuf {
        self.contents.join(name)
    }

    /// Makes an empty file for contents that the server doesn't have, and returns its name.
    pub fn new_content(&self) -> Result<(String, fs::File)> {
        let (file, path) = tempfile::Builder::new().prefix("").rand_bytes(16).tempfile_in(&self.contents)?.keep().map_err(|e| e.error)?;
        Ok((path.file_name().expect("it has a name").to_string_lossy().into_owned(), file))
    }

    // What the server has

    pub fn is_known(&self, id: &str) -> Result<bool> {
        Ok(self.one("SELECT 1 FROM item WHERE id = ?", [id], |_| Ok(()))?.is_some())
    }

    pub fn drive_of(&self, id: &str) -> Result<Option<String>> {
        self.one("SELECT drive FROM item WHERE id = ?", [id], |r| r.get(0))
    }

    pub fn token(&self, drive: &str) -> Result<Option<String>> {
        self.one("SELECT token FROM drive WHERE id = ?", [drive], |r| r.get(0))
    }

    pub fn listed(&self, folder: &str) -> Result<Listed> {
        let listed = self.one("SELECT listed FROM item WHERE id = ?", [folder], |r| r.get::<_, i64>(0))?;
        Ok(match listed {
            Some(2) => Listed::Fully,
            Some(1) => Listed::Followed,
            _ => Listed::No,
        })
    }

    /// What is in the folder on the server, as far as it is known.
    pub fn children_there(&self, folder: &str) -> Result<Vec<String>> {
        self.all("SELECT id FROM item WHERE there_parent = ?", [folder], |r| r.get(0))
    }

    /// The folder and those in it, at any depth, that are followed.
    pub fn followed_in(&self, folder: &str) -> Result<Vec<String>> {
        self.all(&format!("{INSIDE} SELECT id FROM item WHERE listed > 0 AND id IN inside"), [folder], |r| r.get(0))
    }

    /// What is in the folder, at any depth, that no listing would show.
    pub fn unlisted_in(&self, folder: &str) -> Result<Vec<String>> {
        let unlisted = "SELECT id FROM item WHERE id IN inside AND id <> ?1 AND there_parent NOT IN (SELECT id FROM item WHERE listed > 0)";
        self.all(&format!("{INSIDE} {unlisted}"), [folder], |r| r.get(0))
    }

    /// Takes over what the server says about an item.
    pub fn put(&self, item: &Item, drive: &str) -> Result<()> {
        let (version, size) = item.file.as_ref().map_or((None, 0), |(version, size)| (Some(version), *size));
        let Some(old) = self.by_id(&item.id)? else {
            let name = clean(&item.name);
            self.change(
                "INSERT INTO item (number, id, folder, drive, rights, created, there_parent, there_name, version, size, updated, parent, name, shown)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?7, ?12, ?12)",
                params![self.next()?, item.id, version.is_none(), drive, item.rights.0, item.created, item.parent, item.name, version, size, item.updated, name],
            )?;
            return self.tell_apart(item.parent.as_deref(), &name);
        };
        self.change(
            "UPDATE item SET drive = ?2, rights = ?3, created = ?4, there_parent = ?5, there_name = ?6, version = ?7, size = ?8, updated = ?9 WHERE key = ?1",
            params![old.key, drive, item.rights.0, item.created, item.parent, item.name, version, size, item.updated],
        )?;
        if old.version.as_ref() != version && old.content.is_none() {
            self.change("UPDATE item SET number = ?, modified = NULL WHERE key = ?", params![self.next()?, old.key])?;
        }
        self.compare(old.key)
    }

    /// Shows an item where the server has it, unless that was changed here.
    fn compare(&self, key: i64) -> Result<()> {
        let Some(item) = self.by_key(key)? else { return Ok(()) };
        let there = clean(&item.there_name);
        let parent = if item.moved { item.parent.clone() } else { item.there_parent.clone() };
        let name = if item.renamed { item.name.clone() } else { there.clone() };
        self.change("UPDATE item SET moved = ?, renamed = ? WHERE key = ?", params![parent != item.there_parent, name != there, key])?;
        self.place(&item, parent.as_deref(), &name)?;
        if item.is_folder { self.open_circle(&item.id) } else { Ok(()) }
    }

    /// Two folders can end up in each other when one was moved here and the other on the server.
    /// The server's move counts.
    fn open_circle(&self, id: &str) -> Result<()> {
        let mut circle = Vec::new();
        let mut next = Some(id.to_string());
        while let Some(folder) = next.take().and_then(|id| self.by_id(&id).transpose()).transpose()? {
            if circle.iter().any(|k: &Known| k.key == folder.key) {
                for folder in circle.into_iter().filter(|k| k.moved) {
                    self.change("UPDATE item SET moved = 0 WHERE key = ?", [folder.key])?;
                    self.compare(folder.key)?;
                }
                return Ok(());
            }
            next = folder.parent.clone();
            circle.push(folder);
        }
        Ok(())
    }

    /// The server doesn't have an item any more, nor what is in it. What only exists here stays.
    pub fn remove(&self, id: &str) -> Result<()> {
        self.change("DELETE FROM drive WHERE id = ?", [id])?;
        let mut gone: HashMap<String, Option<String>> = HashMap::new();
        for item in self.all(&format!("{INSIDE} {KNOWN} WHERE id IN inside"), [id], known)? {
            if item.content.is_some() && !item.is_deleted() {
                self.change("UPDATE item SET there_parent = '', moved = 0 WHERE key = ?", [item.key])?;
                continue;
            }
            self.forget(&item)?;
            gone.insert(item.id, item.parent);
        }
        // Whatever was in one of these folders here goes to the nearest one that is left.
        while !gone.is_empty() {
            let mut left_out = HashMap::new();
            for folder in gone.keys() {
                for item in self.all(&format!("{KNOWN} WHERE parent = ?"), [folder], known)? {
                    if !item.is_local() && !item.is_lost() {
                        self.change("UPDATE item SET moved = 0 WHERE key = ?", [item.key])?;
                        self.compare(item.key)?;
                        continue;
                    }
                    let mut above = Some(folder.clone());
                    while let Some(parent) = above.as_ref().and_then(|id| gone.get(id)) {
                        above = parent.clone();
                    }
                    // The folder that is left may have been deleted here.
                    if above.as_deref() == Some(NOWHERE) {
                        above = Some(item.drive.clone()).filter(|drive| !gone.contains_key(drive));
                    }
                    match above {
                        Some(above) if self.is_known(&above)? => self.place(&item, Some(&above), &item.name)?,
                        _ => {
                            if let Some(content) = &item.content
                                && !is_temporary(&item.name)
                            {
                                self.rescue(&self.content(content), &item.name)?;
                            }
                            self.forget(&item)?;
                            left_out.insert(item.id, None);
                        }
                    }
                }
            }
            gone = left_out;
        }
        Ok(())
    }

    /// What no longer leads to a drive.
    pub fn unreachable(&self) -> Result<Vec<String>> {
        self.all(
            "WITH RECURSIVE reachable(id) AS (SELECT id FROM item WHERE there_parent IS NULL UNION SELECT item.id FROM item JOIN reachable ON item.there_parent = reachable.id)
             SELECT id FROM item WHERE id NOT IN reachable AND there_parent <> ''",
            [],
            |r| r.get(0),
        )
    }

    pub fn set_listed(&self, folder: &str, listed: Listed) -> Result<()> {
        self.change("UPDATE item SET listed = max(listed, ?) WHERE id = ?", params![listed as i64, folder])?;
        Ok(())
    }

    pub fn set_token(&self, drive: &str, token: &str) -> Result<()> {
        self.change("INSERT OR REPLACE INTO drive VALUES (?, ?)", [drive, token])?;
        Ok(())
    }

    // Changing here

    pub fn by_key(&self, key: i64) -> Result<Option<Known>> {
        self.one(&format!("{KNOWN} WHERE key = ?"), [key], known)
    }

    pub fn by_id(&self, id: &str) -> Result<Option<Known>> {
        self.one(&format!("{KNOWN} WHERE id = ?"), [id], known)
    }

    pub fn by_number(&self, number: u64) -> Result<Known> {
        self.one(&format!("{KNOWN} WHERE number = ?"), [number], known)?.ok_or(Error::Gone)
    }

    pub fn by_name(&self, folder: Option<&str>, name: &str) -> Result<Option<Known>> {
        self.one(&format!("{KNOWN} WHERE parent IS ? AND shown = ?"), params![folder, name], known)
    }

    /// Everything that the server doesn't have like that.
    pub fn unsent(&self) -> Result<Vec<Known>> {
        self.all(&format!("{KNOWN} WHERE there_parent = '' OR moved OR renamed OR content IS NOT NULL ORDER BY key"), [], known)
    }

    /// How much the user waits for, and some of it. What the server refused comes first.
    pub fn waiting(&self, limit: usize) -> Result<(usize, Vec<Unsent>)> {
        let wanted = "there_parent = '' OR moved OR renamed OR content IS NOT NULL OR problem IS NOT NULL";
        let mut waiting = self.all(&format!("{KNOWN} WHERE {wanted} ORDER BY problem IS NULL, key"), [], known)?;
        waiting.retain(|item| !(item.is_local() && (is_temporary(&item.name) || item.is_deleted())));
        let count = waiting.len();
        waiting.truncate(limit);
        let some = waiting.into_iter().map(|item| Ok(Unsent { path: self.path(&item)?, problem: item.problem }));
        Ok((count, some.collect::<Result<_>>()?))
    }

    /// Adds something new. A file starts with the contents that `content` names.
    pub fn create(&self, folder: &Known, name: &str, content: Option<&str>) -> Result<Known> {
        let number = self.next()?;
        let (listed, rights) = (Listed::Fully as i64, folder.rights.0 | Rights::EDIT.0 | Rights::MOVE.0 | Rights::TRASH.0);
        self.change(
            "INSERT INTO item (number, id, folder, drive, rights, created, updated, there_parent, listed, parent, name, shown, content)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?6, '', ?7, ?8, ?9, ?9, ?10)",
            params![number, format!("{LOCAL}{number}"), content.is_none(), folder.drive, rights, now(), listed, folder.id, name, content],
        )?;
        self.tell_apart(Some(&folder.id), name)?;
        self.by_number(number)
    }

    /// Puts an item somewhere else, or gives it another name.
    pub fn rearrange(&self, item: &Known, parent: &str, name: &str) -> Result<()> {
        let moved = !item.is_local() && !item.is_lost() && item.there_parent.as_deref() != Some(parent);
        let renamed = !item.is_local() && clean(&item.there_name) != name;
        self.change("UPDATE item SET moved = ?, renamed = ?, problem = NULL WHERE key = ?", params![moved, renamed, item.key])?;
        self.place(item, Some(parent), name)
    }

    /// Deletes an item here. It stays known until the server has done it too.
    pub fn delete(&self, item: &Known) -> Result<()> {
        if (item.is_local() && item.tried.is_none()) || item.is_lost() {
            return self.forget(item);
        }
        self.set_content(item, None, None, item.number)?;
        self.change("UPDATE item SET moved = 1, problem = NULL WHERE key = ?", [item.key])?;
        self.place(item, Some(NOWHERE), &item.name)
    }

    /// Gives a file contents that the server doesn't have. What it had of those is deleted.
    pub fn set_content(&self, item: &Known, content: Option<&str>, base: Option<&str>, number: u64) -> Result<()> {
        let update = "UPDATE item SET content = ?, base = ?, number = ?, modified = NULL, problem = NULL WHERE key = ?";
        self.change(update, params![content, base, number, item.key])?;
        match &item.content {
            Some(old) if Some(old.as_str()) != content => remove_file(&self.content(old)),
            _ => Ok(()),
        }
    }

    pub fn set_modified(&self, item: &Known, modified: i64) -> Result<()> {
        self.change("UPDATE item SET modified = ? WHERE key = ?", params![modified, item.key])?;
        Ok(())
    }

    /// One file takes the contents, the name and the place of another, which is deleted. So it stays
    /// the same file on the server, with its history and its links, although a program made a new one.
    pub fn replace(&self, old: &Known, new: &Known, parent: &str, name: &str) -> Result<()> {
        // Two can't have the same number, not even for a moment.
        self.change("UPDATE item SET number = -key, content = NULL WHERE key = ?", [new.key])?;
        self.delete(&Known { content: None, number: self.next()?, ..new.clone() })?;
        self.set_content(old, new.content.as_deref(), old.version.as_deref(), new.number)?;
        self.rearrange(old, parent, name)
    }

    // Sending

    pub fn set_tried(&self, item: &Known, size: u64) -> Result<()> {
        self.change("UPDATE item SET tried_parent = parent, tried_name = name, size = ? WHERE key = ?", params![size, item.key])?;
        Ok(())
    }

    /// The server has it now, where it was tried.
    pub fn set_made(&self, key: i64, id: &str, version: Option<&str>) -> Result<()> {
        let Some(item) = self.by_key(key)? else { return Ok(()) };
        // The feed may have been faster.
        if let Some(same) = self.by_id(id)?
            && same.key != key
        {
            if same.content.is_some() {
                // Somebody changed that one here already, so this becomes another one.
                self.change("UPDATE item SET tried_parent = NULL, tried_name = NULL WHERE key = ?", [key])?;
                return Ok(());
            }
            self.forget(&same)?;
        }
        let (parent, name) = item.tried.clone().unwrap_or_default();
        let inside = self.children(Some(&item.id))?;
        self.change("UPDATE item SET parent = ? WHERE parent = ?", [id, &item.id])?;
        for new in inside {
            // What the feed told of is in there too.
            self.tell_apart(Some(id), &self.by_number(new.number)?.name)?;
        }
        self.change(
            "UPDATE item SET id = ?2, there_parent = ?3, there_name = ?4, version = ?5, base = ?5, tried_parent = NULL, tried_name = NULL, problem = NULL, listed = 0,
             moved = parent <> ?3, renamed = name <> ?4 WHERE key = ?1",
            params![key, id, parent, name, version],
        )?;
        Ok(())
    }

    /// It can't come back, so it becomes a new file.
    pub fn set_new(&self, item: &Known) -> Result<()> {
        let id = format!("{LOCAL}{}", self.next()?);
        self.change("UPDATE item SET id = ?, version = NULL, base = NULL, moved = 0, renamed = 0 WHERE key = ?", params![id, item.key])?;
        Ok(())
    }

    /// The server took a new name or place, which may not be the newest one here.
    pub fn set_there(&self, item: &Known, parent: Option<&str>, name: &str) -> Result<()> {
        self.change("UPDATE item SET there_parent = ?, there_name = ?, problem = NULL WHERE key = ?", params![parent, name, item.key])?;
        self.compare(item.key)
    }

    /// The server took the name or the place that the item had here, but it has another one by now.
    pub fn set_overtaken(&self, sent: &Known) -> Result<()> {
        self.change("UPDATE item SET renamed = 0 WHERE key = ? AND name = ?", params![sent.key, sent.name])?;
        self.change("UPDATE item SET moved = 0 WHERE key = ? AND parent = ?", params![sent.key, sent.parent])?;
        self.compare(sent.key)
    }

    /// The server has these contents now. They stay here until nobody writes to them.
    pub fn set_saved(&self, item: &Known, version: &str) -> Result<()> {
        self.change("UPDATE item SET version = ?1, base = ?1, problem = NULL WHERE key = ?2", params![version, item.key])?;
        Ok(())
    }

    /// Deletes contents that the server has.
    pub fn drop_content(&self, item: &Known) -> Result<()> {
        let Some(content) = &item.content else { return Ok(()) };
        let about = fs::metadata(self.content(content))?;
        let update = "UPDATE item SET content = NULL, base = NULL, size = ?, modified = ? WHERE key = ?";
        self.change(update, params![about.len(), modified(&about), item.key])?;
        remove_file(&self.content(content))
    }

    pub fn set_problem(&self, item: &Known, problem: &str) -> Result<()> {
        self.change("UPDATE item SET problem = ? WHERE key = ?", params![problem, item.key])?;
        Ok(())
    }

    /// Shows the name and the place that the server has.
    pub fn put_back(&self, item: &Known) -> Result<()> {
        self.change("UPDATE item SET moved = 0, renamed = 0 WHERE key = ?", [item.key])?;
        self.compare(item.key)
    }

    // Names

    fn place(&self, item: &Known, parent: Option<&str>, name: &str) -> Result<()> {
        self.change("UPDATE item SET parent = ?, name = ? WHERE key = ?", params![parent, name, item.key])?;
        if (item.parent.as_deref(), item.name.as_str()) != (parent, name) {
            self.tell_apart(item.parent.as_deref(), &item.name)?;
            self.tell_apart(parent, name)?;
        }
        Ok(())
    }

    /// Items in a folder can have the same name on the server, but not here. The one that got it
    /// here keeps it, or else the oldest, and the others get a number.
    fn tell_apart(&self, folder: Option<&str>, name: &str) -> Result<()> {
        let same = "SELECT key FROM item WHERE parent IS ? AND name = ? ORDER BY (moved OR renamed OR there_parent IS '') DESC, created, id";
        let same = self.all(same, params![folder, name], |r| r.get::<_, i64>(0))?;
        let mut number = 1;
        for (index, key) in same.iter().enumerate() {
            let shown = if index == 0 {
                name.to_string()
            } else {
                loop {
                    number += 1;
                    let shown = numbered(name, Some(number));
                    // Unless something else is really called that.
                    let taken = "SELECT 1 FROM item WHERE parent IS ? AND shown = ? AND name <> ?";
                    if self.one(taken, params![folder, shown, name], |_| Ok(()))?.is_none() {
                        break shown;
                    }
                }
            };
            self.change("UPDATE item SET shown = ? WHERE key = ?", params![shown, key])?;
        }
        // Something that only got this name for being one of several has to give it up.
        let guest = "SELECT name FROM item WHERE parent IS ? AND shown = ?2 AND name <> ?2";
        match self.one(guest, params![folder, name], |r| r.get::<_, String>(0))? {
            Some(guest) if !same.is_empty() => self.tell_apart(folder, &guest),
            _ => Ok(()),
        }
    }

    fn forget(&self, item: &Known) -> Result<()> {
        self.change("DELETE FROM item WHERE key = ?", [item.key])?;
        if let Some(content) = &item.content {
            remove_file(&self.content(content))?;
        }
        self.tell_apart(item.parent.as_deref(), &item.name)
    }

    // Contents without a place

    /// Moves contents to where the user finds them, without replacing anything.
    fn rescue(&self, content: &Path, name: &str) -> Result<()> {
        fs::create_dir_all(&self.rescue)?;
        let mut number = None;
        let place = loop {
            let place = self.rescue.join(numbered(name, number));
            if fs::symlink_metadata(&place).is_err() {
                break place;
            }
            number = Some(number.unwrap_or(1) + 1);
        };
        if fs::rename(content, &place).is_err() {
            fs::copy(content, &place)?;
            remove_file(content)?;
        }
        eprintln!("{} could not be saved on the server and is now {}", name, place.display());
        Ok(())
    }

    fn path(&self, item: &Known) -> Result<String> {
        let mut path = vec![if item.is_deleted() { format!("{} (deleted)", item.there_name) } else { item.name.clone() }];
        let mut parent = item.parent.clone();
        while let Some(folder) = parent.and_then(|id| self.by_id(&id).transpose()).transpose()? {
            path.push(folder.name);
            parent = folder.parent;
        }
        path.reverse();
        Ok(path.join("/"))
    }
}

/// Where an item is in the folder of the account, if it is known. For another program than the one
/// that shows it.
pub fn shown_path(folder: &Path, id: &str) -> Result<Option<PathBuf>> {
    let db = Connection::open_with_flags(folder.join("files.db"), OpenFlags::SQLITE_OPEN_READ_WRITE)?;
    let store = Store { db, contents: folder.join("contents"), rescue: PathBuf::new() };
    let (mut names, mut next) = (Vec::new(), Some(id.to_string()));
    while let Some(id) = next {
        let shown = store.one("SELECT shown, parent FROM item WHERE id = ? AND parent IS NOT ''", [id], |r| Ok((r.get::<_, String>(0)?, r.get(1)?)))?;
        let Some((name, parent)) = shown else { return Ok(None) };
        names.push(name);
        next = parent;
    }
    Ok(Some(names.iter().rev().collect()))
}

/// What an account's server doesn't have yet. For another program than the one that sends it.
pub fn unsent(folder: &Path) -> Result<Vec<Unsent>> {
    let db = Connection::open_with_flags(folder.join("files.db"), OpenFlags::SQLITE_OPEN_READ_WRITE)?;
    let store = Store { db, contents: folder.join("contents"), rescue: PathBuf::new() };
    Ok(store.waiting(usize::MAX)?.1)
}

/// Moves all contents that the server doesn't have to where the user finds them, before the
/// folder of an account is deleted.
pub fn rescue_all(folder: &Path, rescue: &Path) -> Result<()> {
    if !folder.join("files.db").exists() {
        return Ok(());
    }
    let store = Store::open(folder, rescue)?;
    for item in store.unsent()? {
        if let Some(content) = &item.content
            && !is_temporary(&item.name)
        {
            store.rescue(&store.content(content), &item.name)?;
            store.change("UPDATE item SET content = NULL WHERE key = ?", [item.key])?;
        }
    }
    Ok(())
}

fn known(row: &Row) -> rusqlite::Result<Known> {
    Ok(Known {
        key: row.get(0)?,
        // It is negative for a moment in `replace`.
        number: match row.get(1)? {
            Value::Integer(number) => number.max(0) as u64,
            _ => 0,
        },
        id: row.get(2)?,
        is_folder: row.get(3)?,
        drive: row.get(4)?,
        rights: Rights(row.get(5)?),
        there_parent: row.get(6)?,
        there_name: row.get(7)?,
        version: row.get(8)?,
        size: row.get(9)?,
        parent: row.get(10)?,
        name: row.get(11)?,
        moved: row.get(12)?,
        renamed: row.get(13)?,
        content: row.get(14)?,
        base: row.get(15)?,
        tried: row.get::<_, Option<String>>(16)?.zip(row.get(17)?),
        problem: row.get(18)?,
    })
}

fn remove_file(file: &Path) -> Result<()> {
    match fs::remove_file(file) {
        Err(e) if e.kind() != ErrorKind::NotFound => Err(e.into()),
        _ => Ok(()),
    }
}

/// In milliseconds since 1970. The server has no finer times, and a file's must not change by
/// being sent, or editors think that somebody else changed it.
pub fn modified(about: &fs::Metadata) -> i64 {
    about.modified().map_or(0, milliseconds)
}

pub fn milliseconds(time: SystemTime) -> i64 {
    time.duration_since(UNIX_EPOCH).map_or(0, |t| t.as_millis() as i64)
}

fn now() -> i64 {
    milliseconds(SystemTime::now())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn file(id: &str, name: &str, created: i64) -> Item {
        Item { id: id.into(), parent: Some("d".into()), name: name.into(), file: Some(("v".into(), 1)), created, updated: 0, rights: Rights::ALL }
    }

    fn names(store: &Store) -> Vec<(String, String)> {
        let mut names: Vec<_> = store.children(Some("d")).unwrap().into_iter().map(|e| (e.id, e.name)).collect();
        names.sort();
        names
    }

    fn check(store: &Store, expected: &[(&str, &str)]) {
        assert_eq!(names(store), expected.iter().map(|(a, b)| (a.to_string(), b.to_string())).collect::<Vec<_>>());
    }

    #[test]
    fn items_with_the_same_name_can_be_told_apart() {
        let folder = tempfile::tempdir().unwrap();
        let store = Store::open(folder.path(), &folder.path().join("rescue")).unwrap();
        // In any order, the oldest keeps the name.
        store.put(&file("b", "Logo.png", 2), "d").unwrap();
        store.put(&file("c", "Logo.png", 3), "d").unwrap();
        store.put(&file("a", "Logo.png", 1), "d").unwrap();
        check(&store, &[("a", "Logo.png"), ("b", "Logo (2).png"), ("c", "Logo (3).png")]);

        // Somebody has that name for real.
        store.put(&file("x", "Logo (2).png", 9), "d").unwrap();
        check(&store, &[("a", "Logo.png"), ("b", "Logo (3).png"), ("c", "Logo (4).png"), ("x", "Logo (2).png")]);

        store.remove("a").unwrap();
        check(&store, &[("b", "Logo.png"), ("c", "Logo (3).png"), ("x", "Logo (2).png")]);
        store.put(&file("b", "New.png", 2), "d").unwrap();
        check(&store, &[("b", "New.png"), ("c", "Logo.png"), ("x", "Logo (2).png")]);
    }

    #[test]
    fn a_file_of_another_version_is_replaced() {
        let folder = tempfile::tempdir().unwrap();
        let store = Store::open(folder.path(), &folder.path().join("rescue")).unwrap();
        store.put(&file("a", "a", 1), "d").unwrap();
        drop(store);
        assert_eq!(names(&Store::open(folder.path(), &folder.path().join("rescue")).unwrap()).len(), 1);
        Connection::open(folder.path().join("files.db")).unwrap().pragma_update(None, "user_version", 99).unwrap();
        assert!(names(&Store::open(folder.path(), &folder.path().join("rescue")).unwrap()).is_empty());
    }
}
