//! What is known about an account's files, in an SQLite file of its own.

use std::path::Path;

use rusqlite::{Connection, OptionalExtension, Params, Row, params};

use super::names::{clean, numbered};
use super::server::Item;
use super::{Error, Result};

/// Raise it when the tables change. An older file is thrown away and everything is listed again.
const VERSION: i64 = 1;

const TABLES: &str = "
    -- The drives, and how far their feeds were read.
    CREATE TABLE drive (id TEXT PRIMARY KEY, token TEXT NOT NULL);
    CREATE TABLE item (
        number INTEGER PRIMARY KEY AUTOINCREMENT, -- never used again, see Entry
        id TEXT NOT NULL UNIQUE,
        parent TEXT, -- nothing for a drive
        drive TEXT NOT NULL,
        name TEXT NOT NULL,  -- cleaned
        shown TEXT NOT NULL, -- the same, or with a number if there are several in the folder
        version TEXT, -- nothing for a folder
        size INTEGER NOT NULL,
        created INTEGER NOT NULL,
        updated INTEGER NOT NULL,
        listed INTEGER NOT NULL DEFAULT 0
    );
    CREATE INDEX item_name ON item (parent, name);
    CREATE INDEX item_shown ON item (parent, shown);
";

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
    /// Stands for an item, and for a file only as long as nobody saves it. So whoever has it open
    /// keeps the contents they know, as if the new version had been moved over the old one.
    pub number: u64,
    pub id: String,
    pub name: String,
    /// Nothing for a folder.
    pub version: Option<String>,
    pub size: u64,
    /// In milliseconds since 1970.
    pub created: i64,
    pub updated: i64,
}

impl Entry {
    pub fn is_folder(&self) -> bool {
        self.version.is_none()
    }
}

const ENTRY: &str = "SELECT number, id, shown, version, size, created, updated FROM item ";
/// The folder and everything in it.
const INSIDE: &str = "WITH RECURSIVE inside(id) AS (SELECT ?1 UNION SELECT item.id FROM item JOIN inside ON item.parent = inside.id) ";

pub struct Store {
    db: Connection,
}

impl Store {
    pub fn open(file: &Path) -> Result<Self> {
        let store = Self::connect(file)?;
        let version: i64 = store.db.pragma_query_value(None, "user_version", |r| r.get(0))?;
        if version == VERSION {
            return Ok(store);
        }
        drop(store);
        for ending in ["", "-wal", "-shm"] {
            let mut file = file.as_os_str().to_owned();
            file.push(ending);
            match std::fs::remove_file(file) {
                Err(e) if e.kind() != std::io::ErrorKind::NotFound => return Err(e.into()),
                _ => {}
            }
        }
        let store = Self::connect(file)?;
        store.db.execute_batch(&format!("BEGIN; {TABLES} PRAGMA user_version = {VERSION}; COMMIT;"))?;
        Ok(store)
    }

    fn connect(file: &Path) -> Result<Self> {
        let db = Connection::open(file)?;
        db.busy_timeout(std::time::Duration::from_secs(5))?;
        db.pragma_update(None, "journal_mode", "WAL")?;
        // After a power failure, the last changes are read from the feed again.
        db.pragma_update(None, "synchronous", "NORMAL")?;
        Ok(Self { db })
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

    // Reading

    pub fn entry(&self, number: u64) -> Result<Entry> {
        self.one(&format!("{ENTRY} WHERE number = ?"), [number], entry)?.ok_or(Error::Gone)
    }

    pub fn number(&self, id: &str) -> Result<Option<u64>> {
        self.one("SELECT number FROM item WHERE id = ?", [id], |r| r.get(0))
    }

    /// The drives, or what is known to be in a folder.
    pub fn children(&self, folder: Option<&str>) -> Result<Vec<Entry>> {
        self.all(&format!("{ENTRY} WHERE parent IS ? ORDER BY number"), [folder], entry)
    }

    pub fn child(&self, folder: Option<&str>, name: &str) -> Result<Option<Entry>> {
        self.one(&format!("{ENTRY} WHERE parent IS ? AND shown = ?"), params![folder, name], entry)
    }

    /// The folder that something is in. Nothing for a drive.
    pub fn parent(&self, number: u64) -> Result<Option<u64>> {
        self.one("SELECT number FROM item WHERE id = (SELECT parent FROM item WHERE number = ?)", [number], |r| r.get(0))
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

    /// The folder and those in it, at any depth, that are followed.
    pub fn followed_in(&self, folder: &str) -> Result<Vec<String>> {
        self.all(&format!("{INSIDE} SELECT id FROM item WHERE listed > 0 AND id IN inside"), [folder], |r| r.get(0))
    }

    /// What is in the folder, at any depth, that no listing would show.
    pub fn unlisted_in(&self, folder: &str) -> Result<Vec<String>> {
        let unlisted = "SELECT id FROM item WHERE id IN inside AND id <> ?1 AND parent NOT IN (SELECT id FROM item WHERE listed > 0)";
        self.all(&format!("{INSIDE} {unlisted}"), [folder], |r| r.get(0))
    }

    // Writing

    pub fn put(&self, item: &Item, drive: &str) -> Result<()> {
        let name = clean(&item.name);
        type Old = (Option<String>, String, Option<String>);
        let old: Option<Old> = self.one("SELECT parent, name, version FROM item WHERE id = ?", [&item.id], |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)))?;
        let (version, size) = item.file.as_ref().map_or((None, 0), |(version, size)| (Some(version), *size));
        self.change(
            "INSERT INTO item (id, parent, drive, name, shown, version, size, created, updated) VALUES (?1, ?2, ?3, ?4, ?4, ?5, ?6, ?7, ?8)
             ON CONFLICT (id) DO UPDATE SET parent = excluded.parent, drive = excluded.drive, name = excluded.name, version = excluded.version,
             size = excluded.size, created = excluded.created, updated = excluded.updated",
            params![item.id, item.parent, drive, name, version, size, item.created, item.updated],
        )?;
        if let Some((_, _, old)) = &old
            && *old != version.cloned()
        {
            self.change("UPDATE sqlite_sequence SET seq = seq + 1 WHERE name = 'item'", [])?;
            self.change("UPDATE item SET number = (SELECT seq FROM sqlite_sequence WHERE name = 'item') WHERE id = ?", [&item.id])?;
        }
        let place = (item.parent.clone(), name);
        if let Some((parent, name, _)) = old {
            if (&parent, &name) == (&place.0, &place.1) {
                return Ok(());
            }
            self.tell_apart(parent.as_deref(), &name)?;
        }
        self.tell_apart(place.0.as_deref(), &place.1)
    }

    /// Items in a folder can have the same name on the server, but not here. The oldest keeps it,
    /// and the others get a number.
    fn tell_apart(&self, folder: Option<&str>, name: &str) -> Result<()> {
        let same = self.all("SELECT id FROM item WHERE parent IS ? AND name = ? ORDER BY created, id", params![folder, name], |r| r.get::<_, String>(0))?;
        let mut number = 1;
        for (index, id) in same.iter().enumerate() {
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
            self.change("UPDATE item SET shown = ? WHERE id = ?", params![shown, id])?;
        }
        // Something that only got this name for being one of several has to give it up.
        let guest = "SELECT name FROM item WHERE parent IS ? AND shown = ?2 AND name <> ?2";
        match self.one(guest, params![folder, name], |r| r.get::<_, String>(0))? {
            Some(guest) if !same.is_empty() => self.tell_apart(folder, &guest),
            _ => Ok(()),
        }
    }

    /// Forgets items, with everything in them.
    pub fn remove(&self, id: &str) -> Result<()> {
        let place = self.one("SELECT parent, name FROM item WHERE id = ?", [id], |r| Ok((r.get::<_, Option<String>>(0)?, r.get::<_, String>(1)?)))?;
        self.change(&format!("{INSIDE} DELETE FROM item WHERE id IN inside"), [id])?;
        self.change("DELETE FROM drive WHERE id = ?", [id])?;
        place.map_or(Ok(()), |(parent, name)| self.tell_apart(parent.as_deref(), &name))
    }

    /// Forgets what no longer leads to a drive.
    pub fn remove_unreachable(&self) -> Result<()> {
        self.change(
            "WITH RECURSIVE reachable(id) AS (SELECT id FROM item WHERE parent IS NULL UNION SELECT item.id FROM item JOIN reachable ON item.parent = reachable.id)
             DELETE FROM item WHERE id NOT IN reachable",
            [],
        )?;
        Ok(())
    }

    pub fn set_listed(&self, folder: &str, listed: Listed) -> Result<()> {
        self.change("UPDATE item SET listed = max(listed, ?) WHERE id = ?", params![listed as i64, folder])?;
        Ok(())
    }

    pub fn set_token(&self, drive: &str, token: &str) -> Result<()> {
        self.change("INSERT OR REPLACE INTO drive VALUES (?, ?)", [drive, token])?;
        Ok(())
    }
}

fn entry(row: &Row) -> rusqlite::Result<Entry> {
    Ok(Entry {
        number: row.get(0)?,
        id: row.get(1)?,
        name: row.get(2)?,
        version: row.get(3)?,
        size: row.get(4)?,
        created: row.get(5)?,
        updated: row.get(6)?,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn file(id: &str, name: &str, created: i64) -> Item {
        Item { id: id.into(), parent: Some("d".into()), name: name.into(), file: Some(("v".into(), 1)), created, updated: 0 }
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
        let store = Store::open(&folder.path().join("db")).unwrap();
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
        let path = folder.path().join("db");
        let store = Store::open(&path).unwrap();
        store.put(&file("a", "a", 1), "d").unwrap();
        drop(store);
        assert_eq!(names(&Store::open(&path).unwrap()).len(), 1);
        Connection::open(&path).unwrap().pragma_update(None, "user_version", 99).unwrap();
        assert!(names(&Store::open(&path).unwrap()).is_empty());
    }
}
