//! Contents that were read, in pieces, so that they are there the next time and offline.
//!
//! A piece belongs to a version, and a version never changes, so a piece is never outdated. Those
//! that weren't used for the longest time go when there are too many.

use std::collections::HashMap;
use std::fs::{self, File};
use std::io::{self, Read, Write};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, Weak};
use std::time::SystemTime;

use platrium_sdk::CHUNK_SIZE as PIECE;
use tokio::sync::{Mutex as AsyncMutex, OnceCell};

use super::server::Server;
use super::{Error, Result};

/// How many pieces are fetched before they are asked for, when a file is read in order.
const AHEAD: u64 = 2;

pub struct Cache {
    folder: PathBuf,
    /// In bytes.
    limit: u64,
    used: Mutex<u64>,
    /// Pieces that are being fetched. Who needs the same one waits for it.
    fetching: Mutex<HashMap<PathBuf, Weak<AsyncMutex<()>>>>,
}

impl Cache {
    pub fn open(folder: &Path, limit: u64) -> Result<Self> {
        fs::create_dir_all(folder)?;
        let cache = Self { folder: folder.into(), limit, used: Mutex::new(0), fetching: Default::default() };
        *cache.used.lock().expect("used lock") = cache.pieces()?.iter().map(|(_, size, _)| size).sum();
        cache.tidy()?;
        Ok(cache)
    }

    /// All pieces, with their size and when they were last used.
    fn pieces(&self) -> Result<Vec<(PathBuf, u64, SystemTime)>> {
        let mut pieces = Vec::new();
        for version in fs::read_dir(&self.folder)? {
            // One that is just being written or removed doesn't matter.
            for piece in fs::read_dir(version?.path()).into_iter().flatten().flatten() {
                if let Ok(about) = piece.metadata() {
                    pieces.push((piece.path(), about.len(), about.modified()?));
                }
            }
        }
        Ok(pieces)
    }

    /// Makes room for more if there is too much.
    fn tidy(&self) -> Result<()> {
        let mut used = self.used.lock().expect("used lock");
        if *used <= self.limit {
            return Ok(());
        }
        let mut pieces = self.pieces()?;
        pieces.sort_by_key(|(_, _, last)| *last);
        *used = pieces.iter().map(|(_, size, _)| size).sum();
        for (path, size, _) in pieces {
            if *used <= self.limit / 10 * 9 {
                break;
            }
            fs::remove_file(&path)?;
            *used -= size;
            // Only works for the last piece of a version.
            let _ = path.parent().map(fs::remove_dir);
        }
        Ok(())
    }

    fn add(&self, path: &Path, content: &[u8]) -> Result<File> {
        let folder = path.parent().expect("a piece is in a folder");
        // A folder can go between the two, when its last piece is removed.
        let new = || fs::create_dir_all(folder).and_then(|()| tempfile::NamedTempFile::new_in(folder));
        let mut file = new().or_else(|_| new())?;
        file.write_all(content)?;
        let file = file.persist(path).map_err(|e| e.error)?;
        *self.used.lock().expect("used lock") += content.len() as u64;
        self.tidy()?;
        Ok(file)
    }

    /// Keeps contents that were saved from here, so that they needn't be downloaded.
    pub fn keep(&self, version: &str, content: File) -> Result<()> {
        if content.metadata()?.len() > self.limit / 2 {
            return Ok(());
        }
        let mut index = 0;
        loop {
            let mut piece = Vec::new();
            (&content).take(PIECE).read_to_end(&mut piece)?;
            if piece.is_empty() {
                return Ok(());
            }
            self.add(&self.folder.join(version).join(index.to_string()), &piece)?;
            index += 1;
        }
    }

    pub fn drop_version(&self, version: &str) {
        let _ = fs::remove_dir_all(self.folder.join(version));
    }

    fn turn(&self, path: &Path) -> Arc<AsyncMutex<()>> {
        let mut fetching = self.fetching.lock().expect("fetching lock");
        fetching.retain(|_, turn| turn.strong_count() > 0);
        if let Some(turn) = fetching.get(path).and_then(Weak::upgrade) {
            return turn;
        }
        let turn = Arc::default();
        fetching.insert(path.into(), Arc::downgrade(&turn));
        turn
    }
}

/// A version of a file that is being read.
pub struct Reader<S: Server> {
    server: Arc<S>,
    cache: Arc<Cache>,
    id: String,
    version: String,
    size: u64,
    remote: OnceCell<S::File>,
    /// The piece that was read last.
    current: Mutex<Option<(u64, Arc<File>)>>,
}

impl<S: Server> Reader<S> {
    pub fn new(server: &Arc<S>, cache: &Arc<Cache>, id: &str, version: &str, size: u64) -> Arc<Self> {
        Arc::new(Self {
            server: server.clone(),
            cache: cache.clone(),
            id: id.into(),
            version: version.into(),
            size,
            remote: OnceCell::new(),
            current: Mutex::new(None),
        })
    }

    pub fn size(&self) -> u64 {
        self.size
    }

    /// Fills the buffer from the file, and returns how much there was before its end.
    pub async fn read(self: &Arc<Self>, offset: u64, buffer: &mut [u8]) -> Result<usize> {
        let end = self.size.min(offset + buffer.len() as u64);
        let mut at = offset;
        while at < end {
            let index = at / PIECE;
            let piece = self.piece(index).await?;
            let part = &mut buffer[(at - offset) as usize..(end.min((index + 1) * PIECE) - offset) as usize];
            read_exact_at(&piece, part, at % PIECE)?;
            at += part.len() as u64;
        }
        Ok(end.saturating_sub(offset) as usize)
    }

    async fn piece(self: &Arc<Self>, index: u64) -> Result<Arc<File>> {
        let before = self.current.lock().expect("current lock").clone();
        if let Some((last, file)) = &before
            && *last == index
        {
            return Ok(file.clone());
        }
        let file = Arc::new(self.fetch(index).await?);
        *self.current.lock().expect("current lock") = Some((index, file.clone()));
        if index > 0 && before.is_some_and(|(last, _)| last == index - 1) {
            for next in (index + 1..=index + AHEAD).take_while(|next| next * PIECE < self.size) {
                let reader = self.clone();
                // If it fails, whoever needs it tries again.
                tokio::spawn(async move { reader.fetch(next).await });
            }
        }
        Ok(file)
    }

    /// Gets a piece from the cache, or else from the server.
    async fn fetch(&self, index: u64) -> Result<File> {
        let path = self.cache.folder.join(&self.version).join(index.to_string());
        let turn = self.cache.turn(&path);
        let _turn = turn.lock().await;
        if let Ok(file) = File::options().read(true).write(true).open(&path) {
            // So that it counts as used.
            let _ = file.set_modified(SystemTime::now());
            return Ok(file);
        }
        let remote = self.remote.get_or_try_init(|| self.server.open(&self.id, &self.version)).await?;
        let start = index * PIECE;
        let size = PIECE.min(self.size - start);
        let content = self.server.read(remote, start, start + size - 1).await?;
        if content.len() as u64 != size {
            return Err(Error::Failed(format!("the server sent {} of {size} bytes", content.len())));
        }
        self.cache.add(&path, &content)
    }
}

#[cfg(unix)]
fn read_at(file: &File, buffer: &mut [u8], offset: u64) -> io::Result<usize> {
    std::os::unix::fs::FileExt::read_at(file, buffer, offset)
}

#[cfg(unix)]
fn write_at(file: &File, buffer: &[u8], offset: u64) -> io::Result<usize> {
    std::os::unix::fs::FileExt::write_at(file, buffer, offset)
}

#[cfg(windows)]
fn read_at(file: &File, buffer: &mut [u8], offset: u64) -> io::Result<usize> {
    std::os::windows::fs::FileExt::seek_read(file, buffer, offset)
}

#[cfg(windows)]
fn write_at(file: &File, buffer: &[u8], offset: u64) -> io::Result<usize> {
    std::os::windows::fs::FileExt::seek_write(file, buffer, offset)
}

fn read_exact_at(file: &File, buffer: &mut [u8], offset: u64) -> io::Result<()> {
    if read_full_at(file, buffer, offset)? < buffer.len() { Err(io::ErrorKind::UnexpectedEof.into()) } else { Ok(()) }
}

/// Fills the buffer, unless the file ends before.
pub fn read_full_at(file: &File, buffer: &mut [u8], offset: u64) -> io::Result<usize> {
    let mut done = 0;
    while done < buffer.len() {
        match read_at(file, &mut buffer[done..], offset + done as u64)? {
            0 => break,
            read => done += read,
        }
    }
    Ok(done)
}

pub fn write_all_at(file: &File, buffer: &[u8], offset: u64) -> io::Result<()> {
    let mut done = 0;
    while done < buffer.len() {
        done += write_at(file, &buffer[done..], offset + done as u64)?;
    }
    Ok(())
}
