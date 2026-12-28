//! From the server to here.
//!
//! Nothing here is ever replaced, because this side has no old versions to go back to. A file
//! gets its name only when it is complete.

use std::collections::HashMap;
use std::fs;
use std::io;
use std::path::{Component, Path, PathBuf};
use std::sync::{Arc, Mutex};

use platrium_sdk::client::files::{Descriptor, DownloadDestination, DownloadItem, DownloadRequest, DownloadSink, into_descriptor};
use tempfile::NamedTempFile;

use super::{Failure, report};
use crate::shared::error::{Error, Result};
use crate::shared::output;
use crate::shared::path::find_item;
use crate::shared::server::{Item, Server};

pub async fn run(server: &Server, from: &str, to: &str) -> Result<()> {
    let item = find_item(server, from).await?;
    let target = target(&item, to)?;

    let arrived = Arc::new(Mutex::new(Arrived::default()));
    let sink = Sink { name: item.name.clone(), target, arrived: arrived.clone() };
    let destination = DownloadDestination::tree(Box::new(sink));
    let request = DownloadRequest { items: vec![DownloadItem { id: item.id.clone(), version_id: None }], label: None, transfer_id: None };
    let files = server.sdk.files();
    let result = output::watched(files.download_batch(request, &destination), || arrived.lock().expect("arrived lock").text(&item)).await?;

    let mut arrived = arrived.lock().expect("arrived lock");
    let mut failures = std::mem::take(&mut arrived.failures);
    // The sink knows better why it could not write something.
    for failure in result.failures {
        if !failures.iter().any(|f| f.path == failure.path) {
            failures.push(Failure { path: failure.path, reason: failure.message });
        }
    }
    if result.skipped > 0 {
        failures.push(Failure { path: item.name, reason: format!("{} files or folders in it may not be downloaded", result.skipped) });
    }
    report(arrived.files, &failures)
}

/// Where the item goes: into a folder that exists, or to a new name.
fn target(item: &Item, to: &str) -> Result<PathBuf> {
    let mut target = PathBuf::from(to);
    if target.is_dir() {
        if !is_name(&item.name) {
            return Err(Error::usage(format!("\"{}\" can't be a name here, add one to {to}", item.name)));
        }
        target.push(&item.name);
    } else if item.is_file() && to.ends_with('/') {
        return Err(Error::new(format!("there is no folder {to}")));
    }
    if target.symlink_metadata().is_ok() {
        return Err(Error::new(format!("{} exists already and was left alone", target.display())));
    }
    match target.parent() {
        Some(parent) if parent == Path::new("") || parent.is_dir() => Ok(target),
        _ => Err(Error::new(format!("there is no folder for {}", target.display()))),
    }
}

/// Whether a name from the server is only a name here, and can't lead anywhere else.
fn is_name(name: &str) -> bool {
    // On Windows, "a:b" is something hidden inside a file "a".
    if cfg!(windows) && name.contains(':') {
        return false;
    }
    let mut parts = Path::new(name).components();
    matches!((parts.next(), parts.next()), (Some(Component::Normal(part)), None) if part == name)
}

#[derive(Default)]
struct Arrived {
    files: usize,
    bytes: u64,
    /// Files being written, by their path on the server. They are removed when dropped.
    open: HashMap<String, NamedTempFile>,
    failures: Vec<Failure>,
}

impl Arrived {
    fn text(&self, item: &Item) -> String {
        let open: u64 = self.open.values().filter_map(|f| f.as_file().metadata().ok()).map(|m| m.len()).sum();
        let bytes = output::size(self.bytes + open);
        match item.size {
            Some(size) => format!("Downloading {bytes} of {}", output::size(size)),
            None => format!("Downloading {bytes}, {} done", output::files(self.files)),
        }
    }
}

/// Writes what the SDK downloads.
struct Sink {
    /// The name of the item on the server, which all paths start with.
    name: String,
    /// What it becomes here.
    target: PathBuf,
    arrived: Arc<Mutex<Arrived>>,
}

impl Sink {
    fn place(&self, path: &str) -> io::Result<PathBuf> {
        let bad = || io::Error::other("that can't be a path here");
        let rest = path.strip_prefix(&self.name).ok_or_else(bad)?;
        if rest.is_empty() {
            return Ok(self.target.clone());
        }
        let rest = rest.strip_prefix('/').ok_or_else(bad)?;
        rest.split('/').all(is_name).then(|| self.target.join(rest)).ok_or_else(bad)
    }

    fn open(&self, path: &str) -> io::Result<(NamedTempFile, Descriptor)> {
        let place = self.place(path)?;
        let folder = place.parent().filter(|p| *p != Path::new("")).unwrap_or(Path::new("."));
        if place != self.target {
            fs::create_dir_all(folder)?;
        }
        let mut new = tempfile::Builder::new();
        new.prefix(".platrium-");
        // The usual permissions of a new file, which the umask narrows.
        #[cfg(unix)]
        new.permissions(std::os::unix::fs::PermissionsExt::from_mode(0o666));
        let file = new.tempfile_in(folder)?;
        let handle = into_descriptor(file.as_file().try_clone()?);
        Ok((file, handle))
    }

    fn failed(&self, path: String, e: io::Error) {
        self.arrived.lock().expect("arrived lock").failures.push(Failure { path, reason: e.to_string() });
    }
}

impl DownloadSink for Sink {
    fn create_dir(&self, path: String) -> bool {
        // The first folder has to be new. Those in it can lack a parent if two only differ in case.
        let make = |place: PathBuf| if place == self.target { fs::create_dir(place) } else { fs::create_dir_all(place) };
        let made = self.place(&path).and_then(make);
        made.map_err(|e| self.failed(path, e)).is_ok()
    }

    fn open_for_write(&self, path: String, _size: u64) -> Descriptor {
        match self.open(&path) {
            Ok((file, handle)) => {
                self.arrived.lock().expect("arrived lock").open.insert(path, file);
                handle
            }
            Err(e) => {
                self.failed(path, e);
                -1
            }
        }
    }

    fn finished(&self, path: String, ok: bool) {
        let Some(file) = self.arrived.lock().expect("arrived lock").open.remove(&path).filter(|_| ok) else { return };
        let size = file.as_file().metadata().map_or(0, |m| m.len());
        match self.place(&path).and_then(|place| file.persist_noclobber(place).map_err(|e| e.error)) {
            Ok(_) => {
                let mut arrived = self.arrived.lock().expect("arrived lock");
                arrived.files += 1;
                arrived.bytes += size;
            }
            Err(e) => self.failed(path, e),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::shared::server::Kind;

    fn item(kind: Kind, name: &str) -> Item {
        Item { kind, name: name.into(), id: String::new(), size: None, version_id: None, updated_at: String::new() }
    }

    fn sink(target: PathBuf) -> Sink {
        Sink { name: "Photos".into(), target, arrived: Arc::default() }
    }

    #[test]
    fn it_goes_into_a_folder_or_to_a_new_name() {
        let home = tempfile::tempdir().unwrap();
        let at = |p: &str| home.path().join(p).to_str().unwrap().to_string();
        let file = item(Kind::File, "a.txt");
        assert_eq!(target(&file, &at("")).unwrap(), home.path().join("a.txt"));
        assert_eq!(target(&file, &at("b.txt")).unwrap(), home.path().join("b.txt"));
        assert!(target(&file, &at("none/")).is_err());
        assert!(target(&file, &at("none/b.txt")).is_err());
        assert!(target(&item(Kind::Drive, "R/D"), &at("")).is_err());
        assert!(target(&item(Kind::Drive, ".."), &at("")).is_err());

        fs::write(at("a.txt"), "mine").unwrap();
        assert!(target(&file, &at("")).is_err());
        assert!(target(&file, &at("a.txt")).is_err());
        #[cfg(unix)]
        {
            std::os::unix::fs::symlink("nowhere", at("link")).unwrap();
            assert!(target(&file, &at("link")).is_err(), "a link that leads nowhere is there too");
        }
    }

    #[test]
    fn names_from_the_server_stay_inside() {
        let sink = sink("/here/Pictures".into());
        assert_eq!(sink.place("Photos").unwrap(), Path::new("/here/Pictures"));
        assert_eq!(sink.place("Photos/a/b.jpg").unwrap(), Path::new("/here/Pictures/a/b.jpg"));
        for path in ["Photos/../b", "Photos/a/../../b", "Photos//etc", "Photos/", "Photosx", "Other/a"] {
            assert!(sink.place(path).is_err(), "{path}");
        }
    }

    #[test]
    fn a_file_appears_when_it_is_complete_and_replaces_nothing() {
        let home = tempfile::tempdir().unwrap();
        let sink = sink(home.path().join("Photos"));
        let names = || fs::read_dir(home.path().join("Photos")).unwrap().map(|f| f.unwrap().file_name().into_string().unwrap()).collect::<Vec<_>>();
        let write = |path: &str, ok: bool| {
            let handle = sink.open_for_write(path.into(), 1);
            assert!(handle >= 0);
            // SAFETY: the sink gave the handle away.
            drop(unsafe { platrium_sdk::client::files::from_descriptor(handle) });
            sink.finished(path.into(), ok);
        };
        assert!(sink.create_dir("Photos".into()));
        write("Photos/bad.jpg", false);
        assert!(names().is_empty());
        write("Photos/a.jpg", true);
        assert_eq!(names(), ["a.jpg"]);

        fs::write(home.path().join("Photos/b.jpg"), "mine").unwrap();
        write("Photos/b.jpg", true);
        assert_eq!(fs::read(home.path().join("Photos/b.jpg")).unwrap(), b"mine");
        let arrived = sink.arrived.lock().unwrap();
        assert_eq!((arrived.files, arrived.failures.len()), (1, 1));
        assert_eq!(names().len(), 2, "nothing half written is left");
    }
}
