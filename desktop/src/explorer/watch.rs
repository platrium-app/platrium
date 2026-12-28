//! Hears of it when somebody changes something in a folder, also attributes: that is how Explorer
//! passes on what the user wants to have on this computer.

use std::fs::{File, OpenOptions};
use std::io;
use std::mem::offset_of;
use std::os::windows::fs::OpenOptionsExt;
use std::os::windows::io::AsRawHandle;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread::JoinHandle;
use std::time::Duration;

use tokio::sync::mpsc::{UnboundedReceiver, UnboundedSender, unbounded_channel};
use windows::Win32::Foundation::HANDLE;
use windows::Win32::Storage::FileSystem::{
    FILE_FLAG_BACKUP_SEMANTICS, FILE_LIST_DIRECTORY, FILE_NOTIFY_CHANGE, FILE_NOTIFY_CHANGE_ATTRIBUTES,
    FILE_NOTIFY_CHANGE_DIR_NAME, FILE_NOTIFY_CHANGE_FILE_NAME, FILE_NOTIFY_CHANGE_LAST_WRITE, FILE_NOTIFY_CHANGE_SIZE, FILE_NOTIFY_INFORMATION, ReadDirectoryChangesW,
};
use windows::Win32::System::IO::CancelSynchronousIo;

const ALL: FILE_NOTIFY_CHANGE = FILE_NOTIFY_CHANGE(
    FILE_NOTIFY_CHANGE_ATTRIBUTES.0 | FILE_NOTIFY_CHANGE_DIR_NAME.0 | FILE_NOTIFY_CHANGE_FILE_NAME.0 | FILE_NOTIFY_CHANGE_LAST_WRITE.0 | FILE_NOTIFY_CHANGE_SIZE.0,
);

pub struct Watch {
    is_over: Arc<AtomicBool>,
    thread: Option<JoinHandle<()>>,
    /// Paths in the folder, or nothing if there were too many to say.
    pub changes: UnboundedReceiver<Option<Vec<PathBuf>>>,
}

impl Watch {
    pub fn start(folder: &Path) -> io::Result<Self> {
        let folder = OpenOptions::new().access_mode(FILE_LIST_DIRECTORY.0).custom_flags(FILE_FLAG_BACKUP_SEMANTICS.0).open(folder)?;
        let is_over = Arc::new(AtomicBool::new(false));
        let (sender, changes) = unbounded_channel();
        let over = is_over.clone();
        let thread = std::thread::spawn(move || run(&folder, &over, &sender));
        Ok(Self { is_over, thread: Some(thread), changes })
    }
}

impl Drop for Watch {
    fn drop(&mut self) {
        self.is_over.store(true, Ordering::Relaxed);
        let thread = self.thread.take().expect("it is only dropped once");
        while !thread.is_finished() {
            // It may be just about to wait, so once is not enough.
            let _ = unsafe { CancelSynchronousIo(HANDLE(thread.as_raw_handle())) };
            std::thread::sleep(Duration::from_millis(5));
        }
        let _ = thread.join();
    }
}

fn run(folder: &File, is_over: &AtomicBool, changes: &UnboundedSender<Option<Vec<PathBuf>>>) {
    let mut buffer = vec![0u32; 16 * 1024];
    while !is_over.load(Ordering::Relaxed) {
        let (start, size, mut read) = (buffer.as_mut_ptr() as *mut _, size_of_val(&buffer[..]) as u32, 0);
        let handle = HANDLE(folder.as_raw_handle());
        let waited = unsafe { ReadDirectoryChangesW(handle, start, size, true, ALL, Some(&mut read), None, None) };
        if is_over.load(Ordering::Relaxed) {
            return;
        }
        if waited.is_err() {
            std::thread::sleep(Duration::from_secs(1));
        }
        let heard = if waited.is_err() || read == 0 { None } else { Some(paths(&buffer, read as usize)) };
        if changes.send(heard).is_err() {
            return;
        }
    }
}

fn paths(buffer: &[u32], length: usize) -> Vec<PathBuf> {
    let bytes = unsafe { std::slice::from_raw_parts(buffer.as_ptr() as *const u8, length) };
    let number = |at: usize| u32::from_le_bytes(bytes[at..at + 4].try_into().expect("it has four bytes")) as usize;
    let mut paths = Vec::new();
    let mut at = 0;
    loop {
        let name = at + offset_of!(FILE_NOTIFY_INFORMATION, FileName);
        let name = &bytes[name..name + number(at + offset_of!(FILE_NOTIFY_INFORMATION, FileNameLength))];
        let name: Vec<u16> = name.as_chunks().0.iter().map(|c| u16::from_le_bytes(*c)).collect();
        paths.push(String::from_utf16_lossy(&name).into());
        match number(at + offset_of!(FILE_NOTIFY_INFORMATION, NextEntryOffset)) {
            0 => return paths,
            next => at += next,
        }
    }
}
