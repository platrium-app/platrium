//! From here to the server.
//!
//! What isn't there yet is uploaded in batches. The server allows several items of one name and
//! keeps old versions, so a file that is there already gets a new version instead of a twin, and
//! a folder that is there already is filled up.

use std::collections::{HashMap, HashSet};
use std::fs::{self, File};
use std::path::Path;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

use futures::StreamExt;
use platrium_sdk::client::files::{Descriptor, FileOpener, UploadBatch, UploadOptions, UploadSource, UploadStatus, into_descriptor};
use platrium_sdk::errors::PlatriumError;

use super::{Failure, report};
use crate::shared::error::{Error, Result};
use crate::shared::output;
use crate::shared::path::{clean, find, only};
use crate::shared::server::{Item, Server};

/// New versions uploaded at once.
const AT_ONCE: usize = 4;

pub async fn run(server: &Server, from: &str, to: &str) -> Result<()> {
    let bad = |e: std::io::Error| Error::new(format!("{from}: {e}"));
    let kind = fs::metadata(from).map_err(bad)?.file_type();
    if !kind.is_file() && !kind.is_dir() {
        return Err(Error::new(format!("{from} is not a file or folder")));
    }

    let place = find(server, to).await?;
    let (folder, name) = match (place.item, place.parent) {
        (Some(folder), _) if !folder.is_file() => {
            // The whole path has a name even where "." or ".." has none.
            let whole = fs::canonicalize(from).map_err(bad)?;
            let name = Path::new(from).file_name().or(whole.file_name()).ok_or_else(|| Error::usage(format!("{from} has no name, add one to \":{to}\"")))?;
            (folder, name.to_str().ok_or_else(|| Error::new(format!("{from} has a name that is not text")))?.to_string())
        }
        (None, _) if kind.is_file() && to.ends_with('/') => return Err(Error::not_found(format!("there is no folder \":{to}\""))),
        (_, Some(parent)) => (parent, place.name),
        (_, None) => unreachable!("a drive is never missing, and never a file"),
    };

    let mut plan = Plan::default();
    plan.fill(server, folder, vec![Local { path: from.into(), name: clean(&name) }]).await?;
    plan.upload(server).await
}

/// A local file or folder, and what to call it on the server.
struct Local {
    path: String,
    name: String,
}

/// What a folder on the server gets that it doesn't have.
struct New {
    folder: Item,
    batch: Arc<UploadBatch>,
    /// Where each path in the batch comes from.
    sources: HashMap<String, String>,
}

/// Everything there is to upload. It is complete before anything is sent.
#[derive(Default)]
struct Plan {
    new: Vec<New>,
    /// Files that exist, and what replaces their content.
    changed: Vec<(Item, String)>,
    files: usize,
    bytes: u64,
    opened: Arc<Opened>,
}

impl Plan {
    /// Plans to copy things into a folder that exists.
    async fn fill(&mut self, server: &Server, folder: Item, things: Vec<Local>) -> Result<()> {
        let mut open = vec![(folder, things)];
        while let Some((folder, things)) = open.pop() {
            let mut there: HashMap<String, Vec<Item>> = HashMap::new();
            for item in server.contents(&folder).await? {
                there.entry(item.name.clone()).or_default().push(item);
            }
            let batch = UploadBatch::new(Box::new(Opener(self.opened.clone())));
            let mut new = New { folder, batch, sources: HashMap::new() };
            for local in things {
                let named = there.remove(&local.name).unwrap_or_default();
                let Some(existing) = only(named, &local.name)? else {
                    self.add(&mut new, local)?;
                    continue;
                };
                match (existing.is_file(), fs::metadata(&local.path).map_err(|e| failed(&local.path, e))?) {
                    (true, meta) if meta.is_file() => {
                        self.count(meta.len());
                        self.changed.push((existing, local.path));
                    }
                    (false, meta) if meta.is_dir() => open.push((existing, inside(&local.path)?)),
                    (true, _) => return Err(Error::new(format!("{} is a folder, but \"{}\" on the server is a file", local.path, local.name))),
                    (false, _) => return Err(Error::new(format!("{} is a file, but \"{}\" on the server is a folder", local.path, local.name))),
                }
            }
            if !new.sources.is_empty() {
                self.new.push(new);
            }
        }
        Ok(())
    }

    /// Adds something new, with everything in it.
    fn add(&mut self, new: &mut New, local: Local) -> Result<()> {
        let mut open = vec![local];
        while let Some(Local { path, name }) = open.pop() {
            // The SDK takes a backslash for a slash, and the server allows neither in a name.
            if name.contains('\\') {
                return Err(failed(&path, "a name on the server can't have a backslash"));
            }
            new.sources.insert(name.clone(), path.clone());
            let meta = fs::metadata(&path).map_err(|e| failed(&path, e))?;
            if meta.is_dir() {
                open.extend(inside(&path)?.into_iter().map(|l| Local { name: format!("{name}/{}", l.name), ..l }));
                new.batch.add_directory(name);
            } else {
                self.count(meta.len());
                new.batch.add_file(name, meta.len(), path);
            }
        }
        Ok(())
    }

    fn count(&mut self, bytes: u64) {
        self.files += 1;
        self.bytes += bytes;
    }

    async fn upload(self, server: &Server) -> Result<()> {
        let opened = self.opened.clone();
        let progress = || {
            let started = opened.count.load(Ordering::Relaxed);
            format!("Uploading file {started} of {}, {} in all", self.files, output::size(self.bytes))
        };
        let (copied, failures) = output::watched(self.send(server), progress).await?;
        report(copied, &failures)
    }

    async fn send(&self, server: &Server) -> Result<(usize, Vec<Failure>)> {
        let (mut copied, mut failures) = (0, Vec::new());
        for new in &self.new {
            let result = server.sdk.files().upload_batch(new.folder.id.clone(), &new.batch, UploadOptions::default()).await?;
            copied += result.uploaded as usize;
            for outcome in result.outcomes.into_iter().filter(|o| o.status == UploadStatus::Failed) {
                let path = new.sources.get(&outcome.path).cloned().unwrap_or(outcome.path);
                let reason = self.opened.failures.lock().expect("failures lock").remove(&path);
                failures.push(Failure { reason: reason.or(outcome.message).unwrap_or_else(|| "it failed".into()), path });
            }
        }
        let mut versions = futures::stream::iter(&self.changed).map(|(file, path)| self.send_version(server, file, path)).buffer_unordered(AT_ONCE);
        while let Some(sent) = versions.next().await {
            match sent {
                Ok(()) => copied += 1,
                Err(failure) => failures.push(failure),
            }
        }
        Ok((copied, failures))
    }

    /// Adds a version to a file, unless somebody else did since the plan was made.
    async fn send_version(&self, server: &Server, file: &Item, path: &str) -> std::result::Result<(), Failure> {
        let failure = |reason: String| Failure { path: path.into(), reason };
        self.opened.count.fetch_add(1, Ordering::Relaxed);
        let content = File::open(path).map_err(|e| failure(e.to_string()))?;
        let source = UploadSource::new(file.name.clone(), into_descriptor(content));
        let base = file.version_id.clone().unwrap_or_default();
        match server.sdk.files().upload_version(file.id.clone(), base, &source, None).await {
            Ok(_) => Ok(()),
            Err(PlatriumError::Conflict(_)) => Err(failure("somebody else changed it on the server just now, so it was left alone".into())),
            Err(e) => Err(failure(Error::from(e).message)),
        }
    }
}

fn failed(path: &str, e: impl std::fmt::Display) -> Error {
    Error::new(format!("{path}: {e}"))
}

/// What is in a local folder. Links and the like have no content of their own, so they stay behind.
fn inside(folder: &str) -> Result<Vec<Local>> {
    let mut found = Vec::new();
    let mut names = HashSet::new();
    for entry in fs::read_dir(folder).map_err(|e| failed(folder, e))? {
        let entry = entry.map_err(|e| failed(folder, e))?;
        let path = entry.path().into_os_string().into_string().map_err(|p| failed(&p.to_string_lossy(), "the name is not text"))?;
        let kind = entry.file_type().map_err(|e| failed(&path, e))?;
        if !kind.is_file() && !kind.is_dir() {
            output::note(&format!("{path}: left out, because it is not a file or folder"));
            continue;
        }
        let name = clean(entry.file_name().to_str().expect("the path is text"));
        if !names.insert(name.clone()) {
            return Err(failed(&path, "another file here has the same name, only with its accents written differently"));
        }
        found.push(Local { path, name });
    }
    found.sort_by(|a, b| a.name.cmp(&b.name));
    Ok(found)
}

/// Opens local files when their turn comes.
struct Opener(Arc<Opened>);

#[derive(Default)]
struct Opened {
    count: AtomicUsize,
    failures: Mutex<HashMap<String, String>>,
}

impl FileOpener for Opener {
    fn open_file(&self, path: String) -> Descriptor {
        self.0.count.fetch_add(1, Ordering::Relaxed);
        match File::open(&path) {
            Ok(file) => into_descriptor(file),
            Err(e) => {
                self.0.failures.lock().expect("failures lock").insert(path, e.to_string());
                -1
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::shared::server::Kind;

    #[test]
    fn a_folder_is_read_without_its_links() {
        let folder = tempfile::tempdir().unwrap();
        fs::write(folder.path().join("b.txt"), "b").unwrap();
        fs::create_dir(folder.path().join("a")).unwrap();
        #[cfg(unix)]
        std::os::unix::fs::symlink("b.txt", folder.path().join("link")).unwrap();
        let names: Vec<_> = inside(folder.path().to_str().unwrap()).unwrap().into_iter().map(|l| l.name).collect();
        assert_eq!(names, ["a", "b.txt"]);
    }

    #[cfg(unix)]
    #[test]
    fn a_name_the_server_would_take_apart_is_refused() {
        let folder = tempfile::tempdir().unwrap();
        fs::write(folder.path().join("a\\b"), "").unwrap();
        let mut plan = Plan::default();
        let batch = UploadBatch::new(Box::new(Opener(plan.opened.clone())));
        let drive = Item { kind: Kind::Drive, name: "D".into(), id: "D".into(), size: None, version_id: None, updated_at: String::new() };
        let mut new = New { folder: drive, batch, sources: HashMap::new() };
        let e = plan.add(&mut new, Local { path: folder.path().to_str().unwrap().into(), name: "x".into() }).unwrap_err();
        assert!(e.message.contains("backslash"), "{e}");
    }
}
