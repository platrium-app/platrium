//! Shows files through FUSE. The kernel asks, and each question is answered by a task of its own,
//! so that one that waits for the server holds up nobody else.

use std::collections::HashMap;
use std::ffi::OsStr;
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::process::Command;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use anyhow::{Context, Result, bail};
use fuser::{
    BackgroundSession, Config, Errno, FileAttr, FileHandle, FileType, Filesystem, FopenFlags, Generation, INodeNo, InitFlags, KernelConfig, LockOwner, Mode,
    MountOption, OpenAccMode, OpenFlags, Owner, RenameFlags, ReplyAttr, ReplyCreate, ReplyData, ReplyDirectory, ReplyDirectoryPlus, ReplyEmpty,
    ReplyEntry, ReplyOpen, ReplyStatfs, ReplyWrite, Request, SecurityContext, SetAttr, TimeOrNow, WriteFlags,
};
use platrium_sync::{Entry, Error, Rights};
use tokio::runtime::Handle;
use tokio::sync::Notify;

use crate::agent::{Files, Shown};

/// How long the kernel may believe what it was told, without asking again.
const FRESH: Duration = Duration::from_secs(1);
/// How long a question may wait for the server. Contents take longer.
const PATIENCE: Duration = Duration::from_secs(30);
const PATIENCE_READING: Duration = Duration::from_secs(120);

/// An inode number has the index of the account in its upper bits, and the number of the item in
/// the lower ones. There, 0 is the folder of the account.
const ITEM_BITS: u32 = 40;

/// Shows them until the session is dropped. `over` is told when somebody else unmounts it.
/// `disk` is a folder where contents are kept.
pub fn mount(folder: &Path, disk: PathBuf, shown: Shown, over: Arc<Notify>) -> Result<BackgroundSession> {
    // One that was left behind by an agent that crashed.
    if fs::metadata(folder).is_err_and(|e| e.raw_os_error() == Some(107 /* ENOTCONN */)) {
        unmount(folder)?;
    }
    fs::create_dir_all(folder)?;
    if fs::read_dir(folder)?.next().is_some() {
        bail!("it is not empty");
    }
    // The folder belongs to whoever runs the agent, and so does everything in it.
    let owner = fs::metadata(folder)?;
    let (uid, gid) = (std::os::unix::fs::MetadataExt::uid(&owner), std::os::unix::fs::MetadataExt::gid(&owner));
    let view = View { shown, disk, open: Default::default(), next: AtomicU64::new(1), started: SystemTime::now(), uid, gid };
    let mut config = Config::default();
    config.mount_options = vec![
        MountOption::DefaultPermissions,
        MountOption::NoSuid,
        MountOption::NoDev,
        MountOption::FSName("platrium".into()),
        MountOption::Subtype("platrium".into()),
    ];
    let fuse = Fuse { view: Arc::new(view), runtime: Handle::current(), over };
    fuser::spawn_mount(fuse, folder, &config).context("FUSE doesn't work, is the package fuse3 installed?")
}

fn unmount(folder: &Path) -> Result<()> {
    let status = Command::new("fusermount3").arg("-uz").arg("--").arg(folder).status().context("fusermount3 can't be started")?;
    if !status.success() {
        bail!("{} can't be unmounted", folder.display());
    }
    Ok(())
}

struct Fuse {
    view: Arc<View>,
    runtime: Handle,
    over: Arc<Notify>,
}

struct View {
    shown: Shown,
    disk: PathBuf,
    open: Mutex<HashMap<u64, Open>>,
    /// The next handle.
    next: AtomicU64,
    started: SystemTime,
    uid: u32,
    gid: u32,
}

/// Something that a program has open.
#[derive(Clone)]
enum Open {
    /// What was in it at that moment, so that nothing is left out or comes twice.
    Folder(Arc<Vec<(String, FileAttr)>>),
    File { files: Arc<Files>, number: u64, writing: bool },
}

type Answer<T> = std::result::Result<T, Errno>;

enum Place {
    /// Where the accounts are.
    Top,
    /// Where the drives of an account are, or something in one.
    In(Arc<Files>, Option<u64>),
}

fn inode(files: &Files, number: u64) -> INodeNo {
    INodeNo(files.index << ITEM_BITS | number)
}

fn errno(e: Error) -> Errno {
    match e {
        Error::Gone => Errno::ENOENT,
        Error::SignedOut | Error::Refused(_) => Errno::EACCES,
        Error::Exists => Errno::EEXIST,
        Error::NotEmpty => Errno::ENOTEMPTY,
        Error::Invalid => Errno::EINVAL,
        Error::Full => Errno::ENOSPC,
        Error::Expired | Error::Failed(_) => {
            eprintln!("Something went wrong with a file: {e}");
            Errno::EIO
        }
    }
}

/// For questions about an inode, and not a name. If it is gone, the kernel looks up the name again
/// that led there, and finds the new version after somebody saved a file.
fn stale(e: Error) -> Errno {
    if e == Error::Gone { Errno::ESTALE } else { errno(e) }
}

async fn in_time<T>(patience: Duration, work: impl Future<Output = platrium_sync::Result<T>>) -> Answer<T> {
    match tokio::time::timeout(patience, work).await {
        Ok(done) => done.map_err(errno),
        Err(_) => Err(Errno::ETIMEDOUT),
    }
}

impl View {
    fn place(&self, inode: INodeNo) -> Answer<Place> {
        if inode == INodeNo::ROOT {
            return Ok(Place::Top);
        }
        let shown = self.shown.read().expect("shown lock");
        let (_, files) = shown.iter().find(|(_, files)| files.index == inode.0 >> ITEM_BITS).ok_or(Errno::ENOENT)?;
        files.touch();
        let number = inode.0 & ((1 << ITEM_BITS) - 1);
        Ok(Place::In(files.clone(), (number > 0).then_some(number)))
    }

    fn folder(&self, ino: INodeNo) -> FileAttr {
        FileAttr {
            ino,
            size: 0,
            blocks: 0,
            atime: self.started,
            mtime: self.started,
            ctime: self.started,
            crtime: self.started,
            kind: FileType::Directory,
            perm: 0o500, // The accounts and drives themselves can't be changed.
            nlink: 2,
            uid: self.uid,
            gid: self.gid,
            rdev: 0,
            blksize: 4096,
            flags: 0,
        }
    }

    fn item(&self, files: &Files, entry: &Entry) -> FileAttr {
        let time = |milliseconds: i64| UNIX_EPOCH + Duration::from_millis(milliseconds.max(0) as u64);
        let updated = time(entry.updated);
        let item = FileAttr { atime: updated, mtime: updated, ctime: updated, crtime: time(entry.created), ..self.folder(inode(files, entry.number)) };
        let may_change = |right| if entry.rights.include(right) { 0o200 } else { 0 };
        if entry.is_folder {
            return FileAttr { perm: 0o500 | may_change(Rights::CREATE), ..item };
        }
        let perm = 0o400 | may_change(Rights::EDIT);
        FileAttr { size: entry.size, blocks: entry.size.div_ceil(512), kind: FileType::RegularFile, perm, nlink: 1, ..item }
    }

    fn attributes(&self, inode: INodeNo) -> Answer<FileAttr> {
        match self.place(inode)? {
            Place::In(files, Some(number)) => files.sync.entry(number).map(|entry| self.item(&files, &entry)).map_err(stale),
            _ => Ok(self.folder(inode)),
        }
    }

    async fn child(&self, folder: INodeNo, name: &OsStr) -> Answer<FileAttr> {
        let name = name.to_str().ok_or(Errno::ENOENT)?;
        match self.place(folder)? {
            Place::Top => {
                let shown = self.shown.read().expect("shown lock");
                let (_, files) = shown.iter().find(|(account, _)| account == name).ok_or(Errno::ENOENT)?;
                Ok(self.folder(inode(files, 0)))
            }
            Place::In(files, number) => {
                let entry = in_time(PATIENCE, files.sync.child(number, name)).await?;
                Ok(self.item(&files, &entry))
            }
        }
    }

    /// Everything in a folder, with the two names that lead to itself and out of it.
    async fn children(&self, folder: INodeNo) -> Answer<Vec<(String, FileAttr)>> {
        let mut children = vec![(".".to_string(), self.folder(folder))];
        match self.place(folder)? {
            Place::Top => {
                children.push(("..".into(), self.folder(folder)));
                let shown = self.shown.read().expect("shown lock");
                children.extend(shown.iter().map(|(name, files)| (name.clone(), self.folder(inode(files, 0)))));
            }
            Place::In(files, number) => {
                let above = match number {
                    None => INodeNo::ROOT,
                    Some(number) => inode(&files, files.sync.parent(number).map_err(stale)?.unwrap_or(0)),
                };
                children.push(("..".into(), self.folder(above)));
                let entries = in_time(PATIENCE, files.sync.children(number)).await?;
                children.extend(entries.into_iter().map(|entry| (entry.name.clone(), self.item(&files, &entry))));
            }
        }
        Ok(children)
    }

    fn item_at(&self, inode: INodeNo) -> Answer<(Arc<Files>, u64)> {
        match self.place(inode)? {
            Place::In(files, Some(number)) => Ok((files, number)),
            _ => Err(Errno::EACCES),
        }
    }

    fn open_file(&self, inode: INodeNo, writing: bool) -> Answer<Open> {
        let (files, number) = self.item_at(inode)?;
        files.sync.open_file(number, writing).map_err(stale)?;
        Ok(Open::File { files, number, writing })
    }

    fn close(&self, handle: FileHandle) {
        if let Some(Open::File { files, number, writing }) = self.open.lock().expect("open lock").remove(&handle.0) {
            files.sync.close_file(number, writing);
        }
    }

    async fn create(&self, folder: INodeNo, name: &OsStr, is_file: bool) -> Answer<(FileAttr, Arc<Files>, u64)> {
        let (files, folder) = self.item_at(folder)?;
        let name = name.to_str().ok_or(Errno::EINVAL)?;
        let create = async { if is_file { files.sync.create_file(folder, name).await } else { files.sync.create_folder(folder, name).await } };
        let entry = in_time(PATIENCE, create).await?;
        Ok((self.item(&files, &entry), files, entry.number))
    }

    async fn delete(&self, folder: INodeNo, name: &OsStr) -> Answer<()> {
        let (files, folder) = self.item_at(folder)?;
        in_time(PATIENCE, files.sync.delete(folder, name.to_str().ok_or(Errno::ENOENT)?)).await
    }

    async fn rename(&self, from: (INodeNo, &OsStr), to: (INodeNo, &OsStr), flags: RenameFlags) -> Answer<()> {
        if !RenameFlags::RENAME_NOREPLACE.contains(flags) {
            return Err(Errno::EINVAL);
        }
        let ((files, folder), (other_files, other)) = (self.item_at(from.0)?, self.item_at(to.0)?);
        if files.index != other_files.index {
            // Programs then copy it.
            return Err(Errno::EXDEV);
        }
        let from = (folder, from.1.to_str().ok_or(Errno::ENOENT)?);
        let to = (other, to.1.to_str().ok_or(Errno::EINVAL)?);
        in_time(PATIENCE, files.sync.rename(from, to, flags.is_empty())).await
    }

    /// The size and the time. Who may do what is up to the server, so that is left alone.
    async fn change(&self, inode: INodeNo, changes: &SetAttr) -> Answer<FileAttr> {
        let (files, number) = self.item_at(inode)?;
        if let Some(size) = changes.size {
            files.sync.open_file(number, true).map_err(stale)?;
            let resized = in_time(PATIENCE_READING, files.sync.resize(number, size)).await;
            files.sync.close_file(number, true);
            resized?;
        }
        if let Some(time) = changes.mtime {
            let time = if let TimeOrNow::SpecificTime(time) = time { time } else { SystemTime::now() };
            files.sync.set_modified(number, time).map_err(stale)?;
        }
        self.attributes(inode)
    }

    fn opened(&self, what: Open) -> FileHandle {
        let handle = self.next.fetch_add(1, Ordering::Relaxed);
        self.open.lock().expect("open lock").insert(handle, what);
        FileHandle(handle)
    }

    fn handle(&self, handle: FileHandle) -> Answer<Open> {
        self.open.lock().expect("open lock").get(&handle.0).cloned().ok_or(Errno::EBADF)
    }

    async fn read(&self, handle: FileHandle, offset: u64, size: u32) -> Answer<Vec<u8>> {
        let Open::File { files, number, .. } = self.handle(handle)? else { return Err(Errno::EISDIR) };
        let mut buffer = vec![0; size as usize];
        let read = match in_time(PATIENCE_READING, files.sync.read(number, offset, &mut buffer)).await {
            // The file is there, but may not be read, or no longer.
            Err(e) if e.code() == Errno::ENOENT.code() => return Err(Errno::EACCES),
            read => read?,
        };
        buffer.truncate(read);
        Ok(buffer)
    }

    async fn write(&self, handle: FileHandle, offset: u64, content: &[u8]) -> Answer<()> {
        let Open::File { files, number, .. } = self.handle(handle)? else { return Err(Errno::EISDIR) };
        // The first time, the whole file has to be here.
        in_time(PATIENCE_READING, files.sync.write(number, offset, content)).await
    }

    fn sync(&self, handle: FileHandle) -> Answer<()> {
        let Open::File { files, number, .. } = self.handle(handle)? else { return Err(Errno::EISDIR) };
        files.sync.sync_file(number).map_err(errno)
    }

    /// What comes after an offset in a folder, each with the offset that follows it.
    fn rest(&self, handle: FileHandle, offset: u64, mut add: impl FnMut(u64, &str, &FileAttr) -> bool) -> Answer<()> {
        let Open::Folder(children) = self.handle(handle)? else { return Err(Errno::ENOTDIR) };
        for (at, (name, attributes)) in children.iter().enumerate().skip(offset as usize) {
            if add(at as u64 + 1, name, attributes) {
                break;
            }
        }
        Ok(())
    }
}

fn finish(done: Answer<()>, reply: ReplyEmpty) {
    match done {
        Ok(()) => reply.ok(),
        Err(e) => reply.error(e),
    }
}

impl Filesystem for Fuse {
    fn init(&mut self, _: &Request, config: &mut KernelConfig) -> io::Result<()> {
        // `ls -l` then needs no question for each file. Old kernels don't have it.
        let _ = config.add_capabilities(InitFlags::FUSE_DO_READDIRPLUS | InitFlags::FUSE_READDIRPLUS_AUTO);
        Ok(())
    }

    fn destroy(&self) {
        self.over.notify_one();
    }

    fn lookup(&self, _: &Request, parent: INodeNo, name: &OsStr, reply: ReplyEntry) {
        let (view, name) = (self.view.clone(), name.to_owned());
        self.runtime.spawn(async move {
            match view.child(parent, &name).await {
                Ok(attributes) => reply.entry(&FRESH, &attributes, Generation(0)),
                Err(e) => reply.error(e),
            }
        });
    }

    fn getattr(&self, _: &Request, inode: INodeNo, _: Option<FileHandle>, reply: ReplyAttr) {
        match self.view.attributes(inode) {
            Ok(attributes) => reply.attr(&FRESH, &attributes),
            Err(e) => reply.error(e),
        }
    }

    fn opendir(&self, _: &Request, inode: INodeNo, _: OpenFlags, reply: ReplyOpen) {
        let view = self.view.clone();
        self.runtime.spawn(async move {
            match view.children(inode).await {
                Ok(children) => reply.opened(view.opened(Open::Folder(Arc::new(children))), FopenFlags::empty()),
                Err(e) => reply.error(e),
            }
        });
    }

    fn readdir(&self, _: &Request, _: INodeNo, handle: FileHandle, offset: u64, mut reply: ReplyDirectory) {
        match self.view.rest(handle, offset, |next, name, about| reply.add(about.ino, next, about.kind, name)) {
            Ok(()) => reply.ok(),
            Err(e) => reply.error(e),
        }
    }

    fn readdirplus(&self, _: &Request, _: INodeNo, handle: FileHandle, offset: u64, mut reply: ReplyDirectoryPlus) {
        match self.view.rest(handle, offset, |next, name, about| reply.add(next, name, &FRESH, about, Generation(0))) {
            Ok(()) => reply.ok(),
            Err(e) => reply.error(e),
        }
    }

    fn releasedir(&self, _: &Request, _: INodeNo, handle: FileHandle, _: OpenFlags, reply: ReplyEmpty) {
        self.view.open.lock().expect("open lock").remove(&handle.0);
        reply.ok();
    }

    fn setattr(&self, _: &Request, inode: INodeNo, changes: SetAttr, _: Option<FileHandle>, _: bool, reply: ReplyAttr) {
        let view = self.view.clone();
        self.runtime.spawn(async move {
            match view.change(inode, &changes).await {
                Ok(attributes) => reply.attr(&FRESH, &attributes),
                Err(e) => reply.error(e),
            }
        });
    }

    fn create(
        &self, _: &Request, folder: INodeNo, name: &OsStr, _: Mode, _: Mode, _: OpenFlags, _: bool, _: Owner, _: &[SecurityContext<'_>], reply: ReplyCreate,
    ) {
        let (view, name) = (self.view.clone(), name.to_owned());
        self.runtime.spawn(async move {
            match view.create(folder, &name, true).await {
                Ok((about, files, number)) => {
                    let handle = view.opened(Open::File { files, number, writing: true });
                    reply.created(&FRESH, &about, Generation(0), handle, FopenFlags::FOPEN_KEEP_CACHE);
                }
                Err(e) => reply.error(e),
            }
        });
    }

    fn mkdir(&self, _: &Request, folder: INodeNo, name: &OsStr, _: Mode, _: Mode, _: Owner, _: &[SecurityContext<'_>], reply: ReplyEntry) {
        let (view, name) = (self.view.clone(), name.to_owned());
        self.runtime.spawn(async move {
            match view.create(folder, &name, false).await {
                Ok((about, ..)) => reply.entry(&FRESH, &about, Generation(0)),
                Err(e) => reply.error(e),
            }
        });
    }

    fn unlink(&self, _: &Request, folder: INodeNo, name: &OsStr, reply: ReplyEmpty) {
        let (view, name) = (self.view.clone(), name.to_owned());
        self.runtime.spawn(async move { finish(view.delete(folder, &name).await, reply) });
    }

    fn rmdir(&self, request: &Request, folder: INodeNo, name: &OsStr, reply: ReplyEmpty) {
        self.unlink(request, folder, name, reply);
    }

    fn rename(
        &self, _: &Request, from: INodeNo, name: &OsStr, to: INodeNo, new_name: &OsStr, flags: RenameFlags, _: Option<Owner>, reply: ReplyEmpty,
    ) {
        let (view, name, new_name) = (self.view.clone(), name.to_owned(), new_name.to_owned());
        self.runtime.spawn(async move { finish(view.rename((from, &name), (to, &new_name), flags).await, reply) });
    }

    fn write(
        &self, _: &Request, _: INodeNo, handle: FileHandle, offset: u64, content: &[u8], _: WriteFlags, _: OpenFlags, _: Option<LockOwner>, reply: ReplyWrite,
    ) {
        let (view, content) = (self.view.clone(), content.to_vec());
        self.runtime.spawn(async move {
            match view.write(handle, offset, &content).await {
                Ok(()) => reply.written(content.len() as u32),
                Err(e) => reply.error(e),
            }
        });
    }

    fn flush(&self, _: &Request, _: INodeNo, _: FileHandle, _: LockOwner, reply: ReplyEmpty) {
        reply.ok();
    }

    fn fsync(&self, _: &Request, _: INodeNo, handle: FileHandle, _: bool, reply: ReplyEmpty) {
        let view = self.view.clone();
        self.runtime.spawn_blocking(move || finish(view.sync(handle), reply));
    }

    /// The room on this computer, because that is where everything is written first.
    fn statfs(&self, _: &Request, _: INodeNo, reply: ReplyStatfs) {
        match rustix::fs::statvfs(&self.view.disk) {
            Ok(s) => reply.statfs(s.f_blocks, s.f_bfree, s.f_bavail, s.f_files, s.f_ffree, s.f_bsize as u32, 255, s.f_frsize as u32),
            Err(_) => reply.error(Errno::EIO),
        }
    }

    fn open(&self, _: &Request, inode: INodeNo, flags: OpenFlags, _: bool, reply: ReplyOpen) {
        match self.view.open_file(inode, flags.acc_mode() != OpenAccMode::O_RDONLY) {
            // An inode always has the same contents, so what the kernel has of it stays right.
            Ok(file) => reply.opened(self.view.opened(file), FopenFlags::FOPEN_KEEP_CACHE),
            Err(e) => reply.error(e),
        }
    }

    fn read(&self, _: &Request, _: INodeNo, handle: FileHandle, offset: u64, size: u32, _: OpenFlags, _: Option<LockOwner>, reply: ReplyData) {
        let view = self.view.clone();
        self.runtime.spawn(async move {
            match view.read(handle, offset, size).await {
                Ok(content) => reply.data(&content),
                Err(e) => reply.error(e),
            }
        });
    }

    fn release(&self, _: &Request, _: INodeNo, handle: FileHandle, _: OpenFlags, _: Option<LockOwner>, _: bool, reply: ReplyEmpty) {
        self.view.close(handle);
        reply.ok();
    }
}
