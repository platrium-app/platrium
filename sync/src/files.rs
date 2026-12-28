//! Files that programs have open, and everything that is changed on this computer.
//!
//! A change shows at once, and `sending` tells the server later. So saving works offline and is as
//! fast as on a disk.

use std::fs::File;
use std::sync::Arc;
use std::time::SystemTime;

use futures::FutureExt;
use futures::future::BoxFuture;

use super::cache::{Reader, read_full_at, write_all_at};
use super::engine::{State, Sync};
use super::names::{composed, given};
use super::server::{Rights, Server};
use super::store::{Entry, Known, milliseconds, modified};
use super::{Error, Result};

/// How much is read from the server at once when a file is about to be changed.
const PART: usize = 1024 * 1024;

/// Reads a part of a version, from an offset and with a length.
pub type Version = Arc<dyn Fn(u64, usize) -> BoxFuture<'static, Result<Vec<u8>>> + Send + std::marker::Sync>;

/// Something that programs have open, however many they are.
pub(crate) struct OpenFile<S: Server> {
    /// The item that gets what is written. Nothing after it was deleted or replaced here: the file
    /// is then only there for those who have it open, as on any disk.
    pub key: Option<i64>,
    /// How it was when it was opened, or when it was saved from here.
    pub entry: Entry,
    pub source: Source<S>,
    users: usize,
    pub writers: usize,
    /// For whoever gets the contents ready for the first change.
    turn: Arc<tokio::sync::Mutex<()>>,
}

pub(crate) enum Source<S: Server> {
    /// Contents that the server has.
    There(Arc<Reader<S>>),
    /// Contents that can be changed.
    Here(Arc<File>),
}

impl<S: Server> Clone for Source<S> {
    fn clone(&self) -> Self {
        match self {
            Self::There(reader) => Self::There(reader.clone()),
            Self::Here(file) => Self::Here(file.clone()),
        }
    }
}

fn refused(why: &str) -> Error {
    Error::Refused(why.into())
}

impl<S: Server> State<S> {
    /// An item is gone here, but who has it open still has it.
    fn let_go(&mut self, key: i64) {
        for file in self.open.values_mut().filter(|f| f.key == Some(key)) {
            file.key = None;
        }
    }

    fn folder(&self, number: u64) -> Result<Known> {
        let folder = self.store.by_number(number)?;
        if !folder.is_folder {
            return Err(Error::Gone);
        }
        if !folder.rights.include(Rights::CREATE) {
            return Err(refused("nothing can be added to this folder"));
        }
        Ok(folder)
    }
}

impl<S: Server> Sync<S> {
    /// What the server has as this version of a file, for a system that keeps files itself.
    pub fn version(&self, id: &str, version: &str, size: u64) -> Version {
        let reader = Reader::new(&self.server, &self.cache, id, version, size);
        Arc::new(move |offset, length| {
            let reader = reader.clone();
            async move {
                let mut content = vec![0; length];
                let read = reader.read(offset, &mut content).await?;
                content.truncate(read);
                Ok(content)
            }
            .boxed()
        })
    }

    pub fn entry(&self, number: u64) -> Result<Entry> {
        let state = self.state();
        let known = state.store.entry(number);
        // It is gone or has other contents, but whoever has it open still sees it.
        let Some(open) = state.open.get(&number).filter(|_| known.is_err()) else { return known };
        let mut entry = open.entry.clone();
        if let Source::Here(file) = &open.source {
            let about = file.metadata()?;
            (entry.size, entry.updated) = (about.len(), modified(&about));
        }
        Ok(entry)
    }

    /// For reading, and also for `writing`. Has to be closed the same way.
    pub fn open_file(&self, number: u64, writing: bool) -> Result<()> {
        let mut state = self.state();
        if writing && !state.store.entry(number).is_ok_and(|e| e.rights.include(Rights::EDIT)) {
            return Err(refused("this file can't be changed"));
        }
        if !state.open.contains_key(&number) {
            let (entry, item) = (state.store.entry(number)?, state.store.by_number(number)?);
            let source = match (&item.content, &item.version) {
                (Some(content), _) => Source::Here(Arc::new(File::options().read(true).write(true).open(state.store.content(content))?)),
                (None, Some(version)) => Source::There(Reader::new(&self.server, &self.cache, &item.id, version, item.size)),
                (None, None) => return Err(Error::Failed("a folder has no contents".into())),
            };
            let file = OpenFile { key: Some(item.key), entry, source, users: 0, writers: 0, turn: Default::default() };
            state.open.insert(number, file);
        }
        let file = state.open.get_mut(&number).expect("it was just added");
        file.users += 1;
        file.writers += usize::from(writing);
        Ok(())
    }

    pub fn close_file(&self, number: u64, writing: bool) {
        let mut state = self.state();
        let Some(file) = state.open.get_mut(&number) else { return };
        file.users -= 1;
        file.writers -= usize::from(writing);
        let (key, unused, last) = (file.key, file.users == 0, writing && file.writers == 0);
        if unused {
            state.open.remove(&number);
        }
        if let Some(key) = key.filter(|_| last) {
            self.wait(&mut state, key, self.timing.settle);
        }
    }

    fn source(&self, number: u64) -> Result<Source<S>> {
        self.state().open.get(&number).map(|f| f.source.clone()).ok_or(Error::Gone)
    }

    /// Fills the buffer from an open file, and returns how much there was before its end.
    pub async fn read(&self, number: u64, offset: u64, buffer: &mut [u8]) -> Result<usize> {
        match self.source(number)? {
            Source::Here(file) => Ok(read_full_at(&file, buffer, offset)?),
            Source::There(reader) => reader.read(offset, buffer).await,
        }
    }

    pub async fn write(&self, number: u64, offset: u64, content: &[u8]) -> Result<()> {
        let file = self.changeable(number, u64::MAX).await?;
        // Before, so that nobody sends a file that is half written and takes it for this one.
        self.touch_open(number);
        Ok(write_all_at(&file, content, offset)?)
    }

    /// Cuts an open file off, or fills it up with zeros.
    pub async fn resize(&self, number: u64, size: u64) -> Result<()> {
        let file = self.changeable(number, size).await?;
        self.touch_open(number);
        Ok(file.set_len(size)?)
    }

    fn touch_open(&self, number: u64) {
        let mut state = self.state();
        if let Some(key) = state.open.get(&number).and_then(|f| f.key) {
            self.touch(&mut state, key, self.timing.settle_open);
        }
    }

    /// The contents of an open file, as a file here that can be changed. If the server has them,
    /// they are downloaded first, up to `needed`.
    async fn changeable(&self, number: u64, needed: u64) -> Result<Arc<File>> {
        let turn = self.state().open.get(&number).ok_or(Error::Gone)?.turn.clone();
        let _turn = turn.lock().await;
        let reader = match self.source(number)? {
            Source::Here(file) => return Ok(file),
            Source::There(reader) => reader,
        };
        let (name, file) = self.state().store.new_content()?;
        let (mut at, mut buffer) = (0, vec![0; PART]);
        while at < needed.min(reader.size()) {
            let read = reader.read(at, &mut buffer).await?;
            write_all_at(&file, &buffer[..read], at)?;
            at += read as u64;
        }

        let file = Arc::new(file);
        let mut state = self.state();
        let open = state.open.get(&number).ok_or(Error::Gone)?;
        let (key, version) = (open.key, open.entry.version.clone());
        match key {
            Some(key) => {
                // Somebody deleted it on the server. The program that writes hears of it.
                let item = state.store.by_key(key)?.ok_or(Error::Gone)?;
                // It may have a newer version by now, or changes from who opened that. The last one
                // who writes counts, and the server keeps what it had.
                if item.number != number
                    && let Some(newer) = state.open.get_mut(&item.number)
                {
                    newer.key = None;
                }
                state.store.together(|| state.store.set_content(&item, Some(&name), version.as_deref(), number))?;
            }
            None => std::fs::remove_file(state.store.content(&name))?,
        }
        state.open.get_mut(&number).expect("it was there").source = Source::Here(file.clone());
        Ok(file)
    }

    /// Makes sure that a power failure can't undo what was written.
    pub fn sync_file(&self, number: u64) -> Result<()> {
        if let Source::Here(file) = self.source(number)? {
            file.sync_all()?;
            self.state().store.sync()?;
        }
        Ok(())
    }

    /// Only for this computer. The server has its own times.
    pub fn set_modified(&self, number: u64, time: SystemTime) -> Result<()> {
        let state = self.state();
        if let Some(OpenFile { source: Source::Here(file), .. }) = state.open.get(&number) {
            return Ok(file.set_modified(time)?);
        }
        let item = state.store.by_number(number)?;
        match &item.content {
            Some(content) => Ok(File::options().write(true).open(state.store.content(content))?.set_modified(time)?),
            None => state.store.set_modified(&item, milliseconds(time)),
        }
    }

    /// Makes an empty file, which is then open for writing.
    pub async fn create_file(&self, folder: u64, name: &str) -> Result<Entry> {
        let entry = self.create(folder, name, true).await?;
        self.open_file(entry.number, true)?;
        Ok(entry)
    }

    pub async fn create_folder(&self, folder: u64, name: &str) -> Result<Entry> {
        self.create(folder, name, false).await
    }

    async fn create(&self, folder: u64, name: &str, is_file: bool) -> Result<Entry> {
        let name = given(name)?;
        self.listed(Some(folder)).await?;
        let mut state = self.state();
        let folder = state.folder(folder)?;
        if state.store.by_name(Some(&folder.id), &name)?.is_some() {
            return Err(Error::Exists);
        }
        let content = if is_file { Some(state.store.new_content()?.0) } else { None };
        let item = state.store.together(|| state.store.create(&folder, &name, content.as_deref()))?;
        self.touch(&mut state, item.key, self.timing.settle);
        state.store.entry(item.number)
    }

    pub async fn delete(&self, folder: u64, name: &str) -> Result<()> {
        let id = self.listed(Some(folder)).await?;
        let find = || self.state().store.by_name(id.as_deref(), &composed(name))?.ok_or(Error::Gone);
        if find()?.is_folder {
            self.listed(Some(find()?.number)).await?;
        }
        let item = find()?;
        let mut state = self.state();
        state.can_be_deleted(&item)?;

        // Some programs save by moving the old file away, making a new one, and deleting the old one.
        // On the server, that is one file that was changed.
        if !item.is_folder
            && !item.is_local()
            && (item.moved || item.renamed)
            && let Some(new) = state.store.by_name(item.there_parent.as_deref(), &super::clean(&item.there_name))?
            && new.is_local()
            && new.content.is_some()
        {
            let (parent, name) = (new.parent.clone().unwrap_or_default(), new.name.clone());
            return self.replace(&mut state, &item, &new, &parent, &name);
        }
        state.store.together(|| state.store.delete(&item))?;
        state.let_go(item.key);
        self.touch(&mut state, item.key, self.timing.settle);
        Ok(())
    }

    /// `old` gets the contents of `new`, which goes.
    fn replace(&self, state: &mut State<S>, old: &Known, new: &Known, parent: &str, name: &str) -> Result<()> {
        state.store.together(|| state.store.replace(old, new, parent, name))?;
        state.let_go(old.key);
        for file in state.open.values_mut().filter(|f| f.key == Some(new.key)) {
            file.key = Some(old.key);
        }
        self.touch(state, new.key, self.timing.settle);
        self.touch(state, old.key, self.timing.settle);
        Ok(())
    }

    /// Moves something, or gives it another name. What has that name already is replaced, if `may_replace`.
    pub async fn rename(&self, from: (u64, &str), to: (u64, &str), may_replace: bool) -> Result<()> {
        let (old_name, name) = (composed(from.1), given(to.1)?);
        let from_id = self.listed(Some(from.0)).await?;
        let to_id = self.listed(Some(to.0)).await?;
        let there = self.state().store.by_name(to_id.as_deref(), &name)?;
        if let Some(folder) = there.filter(|t| t.is_folder) {
            self.listed(Some(folder.number)).await?;
        }

        let mut state = self.state();
        let item = state.store.by_name(from_id.as_deref(), &old_name)?.ok_or(Error::Gone)?;
        let folder = if from.0 == to.0 { state.store.by_number(to.0)? } else { state.folder(to.0)? };
        if from.0 != to.0 && !item.rights.include(Rights::MOVE) {
            return Err(refused("this can't be moved"));
        }
        let there = state.store.by_name(Some(&folder.id), &name)?;
        let keeps_name = there.as_ref().is_some_and(|t| t.key == item.key);
        if (item.name != name || (item.is_local() && old_name != name)) && !item.rights.include(Rights::EDIT) {
            return Err(refused("this can't be renamed"));
        }
        if keeps_name {
            return Ok(());
        }
        if let Some(there) = there {
            if !may_replace {
                return Err(Error::Exists);
            }
            // A program that saves by writing a new file over the old one. Only contents that the
            // server doesn't have can go to another file.
            if !there.is_folder && item.content.is_some() && there.rights.include(Rights::EDIT) {
                return self.replace(&mut state, &there, &item, &folder.id, &name);
            }
            state.can_be_deleted(&there)?;
            state.store.together(|| {
                state.store.delete(&there)?;
                state.store.rearrange(&item, &folder.id, &name)
            })?;
            state.let_go(there.key);
            self.touch(&mut state, there.key, self.timing.settle);
        } else {
            state.store.together(|| state.store.rearrange(&item, &folder.id, &name))?;
        }
        self.touch(&mut state, item.key, self.timing.settle);
        Ok(())
    }
}

impl<S: Server> State<S> {
    fn can_be_deleted(&self, item: &Known) -> Result<()> {
        if item.parent.is_none() || !item.rights.include(Rights::TRASH) {
            return Err(refused("this can't be deleted"));
        }
        if item.is_folder && !self.store.children(Some(&item.id))?.is_empty() {
            return Err(Error::NotEmpty);
        }
        Ok(())
    }
}
