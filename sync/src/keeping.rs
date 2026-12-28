//! Has all contents of some files and folders on this computer, so that they are there without a
//! connection.

use std::collections::HashSet;
use std::sync::atomic::{AtomicUsize, Ordering};

use futures::{StreamExt, TryStreamExt, stream};

use super::cache::Reader;
use super::engine::Sync;
use super::server::Server;
use super::store::Entry;
use super::{Error, Result};

/// Pieces that are fetched at once.
const AT_ONCE: usize = 4;

/// How far it is.
#[derive(Default)]
pub struct Keeping {
    /// Files that aren't here completely.
    pub missing: AtomicUsize,
}

impl<S: Server> Sync<S> {
    /// Fetches what is missing of these items, and lets go of everything else that was kept. What
    /// changes afterwards needs another call.
    pub async fn keep(&self, ids: &[String], progress: &Keeping) -> Result<()> {
        let mut files = Vec::new();
        for id in ids {
            match self.files_in(id, &mut files).await {
                // It was deleted, or isn't shared any more.
                Err(Error::Gone) => {}
                found => found?,
            }
        }
        // Several of the items can have the same file in them.
        let mut versions = HashSet::new();
        files.retain(|(_, version, _)| versions.insert(version.clone()));
        self.cache.set_kept(&versions.iter().map(String::as_str).collect())?;

        files.retain(|(_, version, size)| !self.cache.missing(version, *size).is_empty());
        progress.missing.store(files.len(), Ordering::Relaxed);
        for (id, version, size) in files {
            if !self.cache.has_room(size)? {
                return Err(Error::Full);
            }
            let reader = &Reader::new(&self.server, &self.cache, &id, &version, size);
            let fetch = |index| async move { reader.fetch(index).await.map(|_| ()) };
            match stream::iter(self.cache.missing(&version, size)).map(fetch).buffer_unordered(AT_ONCE).try_collect::<()>().await {
                // There is a newer version by now.
                Err(Error::Gone) => {}
                fetched => fetched?,
            }
            progress.missing.fetch_sub(1, Ordering::Relaxed);
        }
        Ok(())
    }

    /// Adds the files in an item, at any depth, with their versions and sizes.
    async fn files_in(&self, id: &str, files: &mut Vec<(String, String, u64)>) -> Result<()> {
        if !self.state().store.is_known(id)? {
            let _asking = self.asking();
            self.look_up(id).await?;
        }
        let number = self.state().store.by_id(id)?.ok_or(Error::Gone)?.number;
        // The way there has to be known too, up to the list of drives.
        let mut above = self.parent(number)?;
        self.listed(None).await?;
        while let Some(folder) = above {
            self.listed(Some(folder)).await?;
            above = self.parent(folder)?;
        }
        let mut open = vec![self.state().store.entry(number)?];
        while let Some(Entry { number, id, is_folder, version, size, .. }) = open.pop() {
            if is_folder {
                open.extend(self.children(Some(number)).await?);
            } else if let Some(version) = version {
                files.push((id, version, size));
            }
        }
        Ok(())
    }
}
