//! For a system that keeps files on its own disk, such as Windows. It says afterwards what was
//! changed there, so nothing here fails because of a name that is taken: `store` tells them apart.

use std::fs::{self, File};
use std::io;
use std::path::{Path, PathBuf};

use super::engine::Sync;
use super::names::given;
use super::server::{Rights, Server};
use super::store::{Entry, Known};
use super::{Error, Result};

/// A copy of contents that are to be sent. It is deleted if nobody takes it.
pub struct Staged(Option<PathBuf>);

impl Staged {
    /// The copy is as old as the file.
    pub fn copy(from: &mut File, to: &Path) -> io::Result<Self> {
        let staged = Self(Some(to.into()));
        let mut file = File::create(to)?;
        io::copy(from, &mut file)?;
        file.set_modified(from.metadata()?.modified()?)?;
        file.sync_all()?;
        Ok(staged)
    }

    pub fn path(&self) -> &Path {
        self.0.as_deref().expect("nobody took it yet")
    }

    fn take(mut self) -> String {
        let path = self.0.take().expect("nobody took it yet");
        path.file_name().expect("it is a file").to_string_lossy().into_owned()
    }
}

impl Drop for Staged {
    fn drop(&mut self) {
        if let Some(path) = &self.0 {
            let _ = fs::remove_file(path);
        }
    }
}

fn refused<T>(why: &str) -> Result<T> {
    Err(Error::Refused(why.into()))
}

impl<S: Server> Sync<S> {
    /// Another one if everything was forgotten, and the keys of entries mean something else.
    pub fn epoch(&self) -> Result<i64> {
        self.state().store.epoch()
    }

    /// Goes up when something may look different.
    pub fn clock(&self) -> u64 {
        self.state().clock
    }

    pub fn knows(&self, id: &str) -> bool {
        self.here(id).is_ok()
    }

    fn here(&self, id: &str) -> Result<Known> {
        self.state().store.by_id(id)?.filter(|item| !item.is_deleted()).ok_or(Error::Gone)
    }

    /// Can take long, and holds nobody up.
    pub fn stage(&self, from: &mut File) -> Result<Staged> {
        let path = {
            let state = self.state();
            let (name, _) = state.store.new_content()?;
            state.store.content(&name)
        };
        Ok(Staged::copy(from, &path)?)
    }

    /// Adds a file, or a folder if there is no content.
    pub fn add(&self, folder: &str, name: &str, content: Option<Staged>) -> Result<Entry> {
        let (folder, name) = (self.here(folder)?, given(name)?);
        if !folder.is_folder || !folder.rights.include(Rights::CREATE) {
            return refused("nothing can be added to this folder");
        }
        let mut state = self.state();
        // From an earlier time that was interrupted.
        let same = state.store.by_name(Some(&folder.id), &name)?.filter(|item| item.is_local() && item.is_folder == content.is_none());
        let content = content.map(Staged::take);
        let item = state.store.together(|| match same {
            Some(item) => {
                if content.is_some() {
                    state.store.set_content(&item, content.as_deref(), None, item.number)?;
                }
                Ok(item)
            }
            None => state.store.create(&folder, &name, content.as_deref()),
        })?;
        self.touch(&mut state, item.key, self.timing.settle);
        state.store.entry(item.number)
    }

    /// Gives a file new contents, which were made from the version `base`. As everywhere, the last
    /// one who saves counts, and the server keeps what it had.
    pub fn save(&self, id: &str, base: Option<&str>, content: Staged) -> Result<()> {
        let item = self.here(id)?;
        if item.is_folder || !item.rights.include(Rights::EDIT) {
            return refused("this file can't be changed");
        }
        let mut state = self.state();
        let content = content.take();
        state.store.together(|| state.store.set_content(&item, Some(&content), base, item.number))?;
        self.touch(&mut state, item.key, self.timing.settle);
        Ok(())
    }

    /// Puts something into a folder, with a new name if there is one.
    pub fn arrange(&self, id: &str, folder: &str, name: Option<&str>) -> Result<()> {
        let item = self.here(id)?;
        let name = name.map(given).transpose()?.unwrap_or_else(|| item.name.clone());
        let Some(parent) = &item.parent else { return refused("a drive can't be moved or renamed here") };
        if name != item.name && !item.rights.include(Rights::EDIT) {
            return refused("this can't be renamed");
        }
        if parent != folder {
            let to = self.here(folder)?;
            if !to.is_folder || !to.rights.include(Rights::CREATE) {
                return refused("nothing can be added to this folder");
            }
            if !item.rights.include(Rights::MOVE) {
                return refused("this can't be moved");
            }
            let mut above = Some(to);
            while let Some(folder) = above {
                if folder.key == item.key {
                    return refused("a folder can't be in itself");
                }
                above = folder.parent.as_deref().map(|id| self.here(id)).transpose()?;
            }
        } else if name == item.name {
            return Ok(());
        }
        let mut state = self.state();
        state.store.together(|| state.store.rearrange(&item, folder, &name))?;
        self.touch(&mut state, item.key, self.timing.settle);
        Ok(())
    }

    /// Deletes something with everything in it, whether that is known here or not.
    pub fn delete_all(&self, id: &str) -> Result<()> {
        let item = self.here(id)?;
        if item.parent.is_none() || !item.rights.include(Rights::TRASH) {
            return refused("this can't be deleted");
        }
        let mut state = self.state();
        let mut all = vec![item];
        let mut next = 0;
        while let Some(folder) = all.get(next).map(|item| item.id.clone()) {
            for entry in state.store.children(Some(&folder))? {
                all.push(state.store.by_number(entry.number)?);
            }
            next += 1;
        }
        // What is deepest goes first.
        state.store.together(|| all.iter().rev().try_for_each(|item| state.store.delete(item)))?;
        for item in all {
            self.touch(&mut state, item.key, self.timing.settle);
        }
        Ok(())
    }
}
