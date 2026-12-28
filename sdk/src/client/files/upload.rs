//! Uploading files and folders.
//!
//! One engine does it all: a single file is a batch of one. The steps are
//!
//! 1. **Plan.** The whole tree goes to the server in pages. It checks access,
//!    settles names, creates the folders and returns a ticket for every file.
//! 2. **Upload.** Files are hashed in windows of chunks, and the windows of
//!    several files share one presign call. Only chunks the server does not
//!    already hold are sent.
//! 3. **Commit.** Finished files are committed in groups, with the receipts
//!    the server issued for their chunks.
//!
//! A failure belongs to the file it happened to. The rest of the batch carries
//! on, and the result says what became of every file.

use crate::errors::PlatriumError;
use crate::fs::chunks::{CHUNK_SIZE_BYTES, ChunkProcessor};
use crate::net::manager::Limits;
use crate::net::transfers::{TransferDirection, TransferMetadata};
use crate::xplat::file::XPlatFile;
#[cfg(not(target_arch = "wasm32"))]
use crate::xplat::file::{Descriptor, from_descriptor};
use futures::stream::{FuturesUnordered, StreamExt};
use platrium_restapi::apis::files_api;
use platrium_restapi::models;
use serde::{Deserialize, Serialize};
use std::collections::{HashMap, VecDeque};
#[cfg(not(target_arch = "wasm32"))]
use std::sync::Arc;
use std::sync::Mutex;

use super::tree::{self, InEntry, Item, Kind, PLAN_PAGE};
use super::{Api, ApiInner};

// The limits below are smaller in tests, so that windows, groups and commit batches
// all come into play with files of a few chunks instead of gigabytes.

/// Chunks hashed per file before its presign call.
const WINDOW_CHUNKS: usize = if cfg!(test) { 3 } else { 128 };
/// Most hashes in one presign call (the server's cap).
const PRESIGN_HASHES: usize = 512;
/// Most files in one presign group, so only this many files are open at once.
const FILES_PER_GROUP: usize = if cfg!(test) { 4 } else { 32 };
/// Finished files are committed once this many are waiting, or the work runs out.
const COMMIT_FILES: usize = if cfg!(test) { 6 } else { 64 };
/// ...or once this many bytes are waiting, so a big file is not held behind a long queue.
const COMMIT_BYTES: u64 = 256 * 1024 * 1024;
/// Most chunk receipts in one commit request.
const COMMIT_RECEIPTS: usize = 100_000;

#[cfg(test)]
pub(crate) const WINDOW_CHUNKS_FOR_TESTS: usize = WINDOW_CHUNKS;
#[cfg(test)]
pub(crate) const FILES_PER_GROUP_FOR_TESTS: usize = FILES_PER_GROUP;
#[cfg(test)]
pub(crate) const COMMIT_FILES_FOR_TESTS: usize = COMMIT_FILES;

/// Options for an upload.
#[derive(Clone, Debug, Default, Serialize, Deserialize, uniffi::Record)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(from_wasm_abi))]
#[serde(rename_all = "camelCase", default)]
pub struct UploadOptions {
    /// A label for each version the upload creates, such as "Sent to client".
    pub version_name: Option<String>,
    /// What to call the transfer in progress events. Defaults to the folder's or file's name.
    pub label: Option<String>,
    /// The ID progress events carry, to tell which upload they belong to and to cancel it.
    /// Must be unique. Defaults to a random one.
    #[uniffi(default = None)]
    pub transfer_id: Option<String>,
}

/// What became of one file or folder of an upload.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, uniffi::Enum)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
#[serde(rename_all = "snake_case")]
pub enum UploadStatus {
    Uploaded,
    Failed,
}

/// Why a file could not be uploaded.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, uniffi::Enum)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
#[serde(rename_all = "snake_case")]
pub enum FailureKind {
    NotFound,
    Forbidden,
    /// The file changed since the version it was based on.
    Conflict,
    /// The drive, or the whole organization, has not enough space left.
    StorageFull,
    Invalid,
    /// The file could not be read, or opened, on this device.
    Io,
    /// A transfer to or from storage failed.
    Network,
    Cancelled,
    Internal,
}

impl From<models::FilesEntryErrorCode> for FailureKind {
    fn from(c: models::FilesEntryErrorCode) -> Self {
        match c {
            models::FilesEntryErrorCode::NotFound => Self::NotFound,
            models::FilesEntryErrorCode::Forbidden => Self::Forbidden,
            models::FilesEntryErrorCode::Conflict => Self::Conflict,
            models::FilesEntryErrorCode::StorageFull => Self::StorageFull,
            models::FilesEntryErrorCode::Invalid => Self::Invalid,
            models::FilesEntryErrorCode::Internal => Self::Internal,
        }
    }
}

/// The outcome for one file or folder.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize, uniffi::Record)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
#[serde(rename_all = "camelCase")]
pub struct UploadOutcome {
    /// The path as it was given, relative to the folder uploaded into.
    pub path: String,
    pub status: UploadStatus,
    pub name: Option<String>,
    pub file_id: Option<String>,
    pub version_id: Option<String>,
    pub failure: Option<FailureKind>,
    pub message: Option<String>,
}

impl UploadOutcome {
    fn failed(path: &str, kind: FailureKind, message: impl Into<String>) -> Self {
        Self {
            path: path.to_string(),
            status: UploadStatus::Failed,
            name: None,
            file_id: None,
            version_id: None,
            failure: Some(kind),
            message: Some(message.into()),
        }
    }
}

/// The result of an upload: one outcome per file, plus any folder that failed.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize, uniffi::Record)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
#[serde(rename_all = "camelCase")]
pub struct BatchUploadResult {
    pub outcomes: Vec<UploadOutcome>,
    pub uploaded: u32,
    pub failed: u32,
    /// How many folders were created.
    pub folders_created: u32,
    /// Every folder the upload created, with its ID, so a client can open it or
    /// start a download from it.
    pub folders: Vec<UploadedFolder>,
}

/// A folder the upload created.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize, uniffi::Record)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
#[serde(rename_all = "camelCase")]
pub struct UploadedFolder {
    /// The path as it was given, relative to the folder uploaded into.
    pub path: String,
    pub folder_id: String,
}

/// What a single-file upload produced.
#[derive(Clone, Debug, Serialize, Deserialize, uniffi::Record)]
#[serde(rename_all = "camelCase")]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
pub struct UploadResult {
    /// The new file, or the file that got a new version.
    pub file_id: String,
    /// The version this upload created. Pass it as `base_version_id` to upload the next one.
    pub version_id: String,
}

macro_rules! into_js_value {
    ($($t:ty),*) => {$(
        /// Async functions resolve through `Into<JsValue>`, which `tsify` does not provide.
        #[cfg(target_arch = "wasm32")]
        impl From<$t> for wasm_bindgen::JsValue {
            fn from(v: $t) -> Self {
                serde_wasm_bindgen::to_value(&v).unwrap_or(wasm_bindgen::JsValue::NULL)
            }
        }
    )*};
}
into_js_value!(UploadResult, BatchUploadResult);

// ---------------------------------------------------------------------------
// Where a file's bytes come from
// ---------------------------------------------------------------------------

/// Opens files on demand. The platform implements this, so the SDK holds a file
/// open only while it is uploading it: operating systems cap open descriptors,
/// and a folder can hold far more files than that.
#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export(callback_interface)]
pub trait FileOpener: Send + Sync {
    /// Opens the file registered under `token` for reading and returns its
    /// descriptor, which the SDK then owns and closes. Returns -1 if it cannot.
    fn open_file(&self, token: String) -> Descriptor;
}

#[derive(Clone)]
pub(crate) enum FileSource {
    /// Opened by the platform when the SDK gets to it.
    #[cfg(not(target_arch = "wasm32"))]
    Opener { opener: Arc<dyn FileOpener>, token: String },
    /// Already open (the single-file API).
    Ready(XPlatFile),
}

impl FileSource {
    /// How many chunks to hash before their presign call. Those of a stream stay in memory
    /// until they are sent, because it can't be read again.
    fn window(&self, _limits: &Limits) -> usize {
        match self {
            #[cfg(not(target_arch = "wasm32"))]
            FileSource::Ready(f) if f.is_stream() => _limits.upload_window.clamp(1, WINDOW_CHUNKS),
            _ => WINDOW_CHUNKS,
        }
    }

    async fn open(&self) -> Result<XPlatFile, String> {
        match self {
            #[cfg(not(target_arch = "wasm32"))]
            FileSource::Opener { opener, token } => {
                let fd = opener.open_file(token.clone());
                if fd < 0 {
                    return Err("the platform could not open the file".to_string());
                }
                // SAFETY: the platform hands over a descriptor it no longer uses, per `FileOpener::open`.
                let file = unsafe { from_descriptor(fd) };
                Ok(XPlatFile::new(file))
            }
            FileSource::Ready(f) => Ok(f.clone()),
        }
    }
}

/// A set of files and folders to upload together.
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
#[derive(uniffi::Object)]
pub struct UploadBatch {
    entries: Mutex<Vec<InEntry<FileSource>>>,
    #[cfg(not(target_arch = "wasm32"))]
    opener: Arc<dyn FileOpener>,
}

impl UploadBatch {
    fn push(&self, e: InEntry<FileSource>) {
        self.entries.lock().expect("batch lock").push(e);
    }
}

#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export]
impl UploadBatch {
    /// Starts an empty batch. `opener` is asked for each file when its turn comes.
    #[uniffi::constructor]
    pub fn new(opener: Box<dyn FileOpener>) -> Arc<Self> {
        Arc::new(Self { entries: Mutex::new(Vec::new()), opener: Arc::from(opener) })
    }

    /// Adds a folder, so an empty one is created too. Files imply their folders already.
    pub fn add_directory(&self, path: String) {
        self.push(InEntry { path, kind: Kind::Dir, size: 0, source: None });
    }

    /// Adds a file. `path` is relative to the folder being uploaded into, such as
    /// "Photos/Trip/a.jpg". `token` is handed back to the opener to open it.
    pub fn add_file(&self, path: String, size: u64, token: String) {
        self.push(InEntry { path, kind: Kind::File, size, source: Some(FileSource::Opener { opener: self.opener.clone(), token }) });
    }
}

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen]
impl UploadBatch {
    #[wasm_bindgen(constructor)]
    pub fn new() -> UploadBatch {
        UploadBatch { entries: Mutex::new(Vec::new()) }
    }

    /// Adds a folder, so an empty one is created too. Files imply their folders already.
    #[wasm_bindgen(js_name = addDirectory)]
    pub fn add_directory(&self, path: String) {
        self.push(InEntry { path, kind: Kind::Dir, size: 0, source: None });
    }

    /// Adds a file at `path`, relative to the folder being uploaded into, such as
    /// "Photos/Trip/a.jpg" (a `File` from a folder picker has it as `webkitRelativePath`).
    #[wasm_bindgen(js_name = addFile)]
    pub fn add_file(&self, path: String, file: web_sys::File) {
        self.push(InEntry { path, kind: Kind::File, size: file.size() as u64, source: Some(FileSource::Ready(XPlatFile::new(file))) });
    }
}

/// A single file to upload with `upload`, `uploadVersion` or `overwrite`.
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
#[derive(uniffi::Object)]
pub struct UploadSource {
    pub(crate) file_name: String,
    pub(crate) xplat: XPlatFile,
}

#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export]
impl UploadSource {
    #[uniffi::constructor]
    pub fn new(file_name: String, fd: Descriptor) -> Self {
        let file = unsafe { from_descriptor(fd) };
        Self { file_name, xplat: XPlatFile::new(file) }
    }
}

/// For Rust programs. The apps upload files.
#[cfg(not(target_arch = "wasm32"))]
impl UploadSource {
    /// A file whose content arrives as a stream of exactly `size` bytes. If it turns out shorter
    /// or longer, or fails, the upload fails and nothing is saved. It can be uploaded once.
    pub fn from_stream<S, E>(file_name: String, size: u64, content: S) -> Self
    where
        S: futures::Stream<Item = Result<bytes::Bytes, E>> + Send + 'static,
        E: std::fmt::Display,
    {
        Self { file_name, xplat: XPlatFile::new_read_stream(size, content) }
    }
}

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen]
impl UploadSource {
    #[wasm_bindgen(constructor)]
    pub fn new(file_name: String, file: web_sys::File) -> Self {
        Self { file_name, xplat: XPlatFile::new(file) }
    }
}

// ---------------------------------------------------------------------------
// The engine
// ---------------------------------------------------------------------------

/// Where an upload goes.
pub(crate) enum Target {
    /// New files and folders under a folder.
    Folder(String),
    /// The next version of an existing file. Unless `force` is set, the server
    /// refuses the commit if the file has moved on. A lock replaces the other two.
    Version { file_id: String, base_version_id: Option<String>, force: bool, lock_id: Option<String> },
}

/// A file with a ticket, being uploaded.
struct Job {
    item: usize,
    ticket: String,
    file_id: String,
    version_id: String,
    name: String,
    size: u64,
    total_chunks: usize,
    source: FileSource,
    handle: Option<XPlatFile>,
    /// The type found in the file's first bytes, reported at commit.
    mime: Option<String>,
    next_chunk: usize,
    /// (hash, receipt) of every chunk done so far, in file order.
    receipts: Vec<(String, String)>,
    failure: Option<(FailureKind, String)>,
}

impl Job {
    fn fail(&mut self, kind: FailureKind, message: impl Into<String>) {
        if self.failure.is_none() {
            self.failure = Some((kind, message.into()));
        }
    }

    /// Size in bytes of chunk `index`.
    fn chunk_len(&self, index: usize) -> u64 {
        let start = index as u64 * CHUNK_SIZE_BYTES;
        (self.size - start).min(CHUNK_SIZE_BYTES)
    }
}

/// A run of one file's chunks to hash and presign together.
struct Window {
    job: usize,
    start: usize,
    count: usize,
    hashes: Vec<String>,
}

impl ApiInner {
    /// Uploads a tree, or one file as a new version, and reports what became of every file.
    pub(crate) async fn run_upload(
        &self,
        target: Target,
        entries: Vec<InEntry<FileSource>>,
        options: &UploadOptions,
    ) -> Result<BatchUploadResult, PlatriumError> {
        let items: Vec<Item<FileSource>> = match &target {
            Target::Folder(_) => tree::build_items(entries).map_err(|e| PlatriumError::BadRequest(e.to_string()))?,
            Target::Version { .. } => {
                let e = entries
                    .into_iter()
                    .find(|e| e.kind == Kind::File)
                    .ok_or_else(|| PlatriumError::BadRequest("a new version needs a file".into()))?;
                vec![Item {
                    kind: Kind::File,
                    name: e.path.clone(),
                    path: e.path,
                    parent: None,
                    size: e.size,
                    source: e.source,
                }]
            }
        };
        let n = items.len();
        let files_total = items.iter().filter(|i| i.kind == Kind::File).count() as u32;
        let total_bytes: u64 = items.iter().map(|i| i.size).sum();

        // One transfer for the whole upload, so the UI shows one card.
        let (folder_id, label) = match &target {
            Target::Folder(id) => (id.clone(), options.label.clone().unwrap_or_else(|| label_for(&items))),
            Target::Version { file_id, .. } => (file_id.clone(), options.label.clone().unwrap_or_else(|| items[0].name.clone())),
        };
        let metadata = match &target {
            Target::Version { file_id, .. } => TransferMetadata::FileVersionUploadEvent {
                file_id: file_id.clone(),
                file_name: items[0].name.clone(),
            },
            Target::Folder(_) if n == 1 && files_total == 1 => TransferMetadata::FileUploadEvent {
                folder_id: folder_id.clone(),
                file_name: items[0].name.clone(),
            },
            Target::Folder(_) => TransferMetadata::BatchUploadEvent { folder_id: folder_id.clone(), label },
        };
        let transfer_id = options.transfer_id.clone().unwrap_or_else(|| uuid::Uuid::new_v4().to_string());
        let transfer = self
            .transfer_manager
            .init_batch_transfer(&transfer_id, TransferDirection::Upload, total_bytes, files_total.max(1), metadata);

        match self.run_upload_inner(&transfer_id, &transfer.cancel, &target, items, options).await {
            Ok(result) => {
                self.transfer_manager.complete_transfer(&transfer_id);
                Ok(result)
            }
            Err(e) => {
                self.transfer_manager.emit_error(&transfer_id, e.to_string());
                Err(e)
            }
        }
    }

    async fn run_upload_inner(
        &self,
        transfer_id: &str,
        cancel: &tokio_util::sync::CancellationToken,
        target: &Target,
        items: Vec<Item<FileSource>>,
        options: &UploadOptions,
    ) -> Result<BatchUploadResult, PlatriumError> {
        let n = items.len();
        let mut folder_ids: Vec<Option<String>> = vec![None; n];
        let mut outcomes: Vec<Option<UploadOutcome>> = (0..n).map(|_| None).collect();
        let mut jobs: Vec<Job> = Vec::new();
        let mut folders_created = 0u32;
        let mut folders: Vec<UploadedFolder> = Vec::new();

        // Stage 1: plan, a page at a time. A failure of the whole call fails the batch.
        let root_id = match target {
            Target::Folder(id) => id.clone(),
            Target::Version { .. } => String::new(),
        };
        for start in (0..n).step_by(PLAN_PAGE) {
            if cancel.is_cancelled() {
                return Err(PlatriumError::InternalError("Transfer cancelled".into()));
            }
            let range = start..(start + PLAN_PAGE).min(n);
            let page = if let Target::Version { file_id, base_version_id, force, lock_id } = target {
                let it = &items[0];
                let mut e = models::FilesUploadEntry::new("0".into(), models::FilesUploadEntryKind::File);
                e.name = Some(it.name.clone());
                e.file_size = Some(it.size as i64);
                e.file_id = Some(file_id.clone());
                e.base_version_id = base_version_id.clone();
                e.force = force.then_some(true);
                e.lock_id = lock_id.clone();
                e.version_name = options.version_name.clone();
                tree::Page { entries: vec![e], items: vec![0], orphans: vec![] }
            } else {
                tree::plan_page(&items, range, &root_id, &folder_ids)
            };

            for &i in &page.orphans {
                outcomes[i] = Some(UploadOutcome::failed(&items[i].path, FailureKind::NotFound, "its folder could not be created"));
            }
            if page.entries.is_empty() {
                continue;
            }
            let req = models::FilesUploadSessionInitRequest::new(page.entries);
            let resp = files_api::upload_session_initialize(&self.api_config, req)
                .await
                .map_err(PlatriumError::from_api)?;

            for (k, plan) in resp.entries.into_iter().enumerate() {
                let Some(&i) = page.items.get(k) else { break };
                let item = &items[i];
                match plan.status {
                    models::FilesUploadEntryStatus::Error => {
                        let kind = plan.error_code.map(FailureKind::from).unwrap_or(FailureKind::Internal);
                        outcomes[i] = Some(UploadOutcome::failed(&item.path, kind, plan.error.unwrap_or_default()));
                    }
                    models::FilesUploadEntryStatus::Ok => match item.kind {
                        Kind::Dir => {
                            if let Some(id) = &plan.id {
                                folders.push(UploadedFolder { path: item.path.clone(), folder_id: id.clone() });
                                folders_created += 1;
                            }
                            folder_ids[i] = plan.id;
                        }
                        Kind::File => {
                            let (Some(ticket), Some(file_id), Some(version_id), Some(source)) =
                                (plan.ticket, plan.id, plan.version_id, item.source.clone())
                            else {
                                outcomes[i] = Some(UploadOutcome::failed(&item.path, FailureKind::Internal, "the server's plan was incomplete"));
                                continue;
                            };
                            jobs.push(Job {
                                item: i,
                                ticket,
                                file_id,
                                version_id,
                                name: plan.name.unwrap_or_else(|| item.name.clone()),
                                size: item.size,
                                total_chunks: item.size.div_ceil(CHUNK_SIZE_BYTES) as usize,
                                source,
                                handle: None,
                                mime: None,
                                next_chunk: 0,
                                receipts: Vec::new(),
                                failure: None,
                            });
                        }
                    },
                }
            }
        }
        self.transfer_manager.start_transfer(transfer_id);

        // Files that were planned but fail before upload still count as finished.
        for (i, o) in outcomes.iter().enumerate() {
            if o.is_some() && items[i].kind == Kind::File {
                self.transfer_manager.file_finished(transfer_id);
            }
        }

        // Stages 2 and 3: upload and commit.
        self.upload_jobs(transfer_id, cancel, &items, &mut jobs, &mut outcomes).await?;

        // Gather the result.
        let mut result = BatchUploadResult { outcomes: Vec::new(), uploaded: 0, failed: 0, folders_created, folders };
        for (i, o) in outcomes.into_iter().enumerate() {
            let Some(o) = o else { continue };
            if items[i].kind == Kind::File {
                match o.status {
                    UploadStatus::Uploaded => result.uploaded += 1,
                    UploadStatus::Failed => result.failed += 1,
                }
            }
            result.outcomes.push(o);
        }
        Ok(result)
    }

    /// Hashes, presigns, uploads and commits the planned files.
    async fn upload_jobs(
        &self,
        transfer_id: &str,
        cancel: &tokio_util::sync::CancellationToken,
        items: &[Item<FileSource>],
        jobs: &mut [Job],
        outcomes: &mut [Option<UploadOutcome>],
    ) -> Result<(), PlatriumError> {
        let mut queue: VecDeque<usize> = VecDeque::new();
        let mut ready: Vec<usize> = Vec::new();
        for (j, job) in jobs.iter_mut().enumerate() {
            if job.total_chunks == 0 {
                #[cfg(not(target_arch = "wasm32"))]
                if let FileSource::Ready(file) = &job.source {
                    if let Err(e) = file.load(0).await {
                        job.fail(FailureKind::Io, e);
                    }
                }
                ready.push(j); // an empty file has nothing to upload
            } else {
                queue.push_back(j);
            }
        }

        loop {
            if cancel.is_cancelled() {
                return Err(PlatriumError::InternalError("Transfer cancelled".into()));
            }

            // A group: a window of chunks from each of several files, at most 512 hashes in all.
            let mut group: Vec<Window> = Vec::new();
            let mut budget = 0;
            while let Some(&j) = queue.front() {
                if group.len() >= FILES_PER_GROUP || budget >= PRESIGN_HASHES {
                    break;
                }
                let job = &jobs[j];
                let count = (job.total_chunks - job.next_chunk).min(job.source.window(&self.transfer_manager.limits)).min(PRESIGN_HASHES - budget);
                group.push(Window { job: j, start: job.next_chunk, count, hashes: Vec::new() });
                budget += count;
                queue.pop_front();
            }
            if group.is_empty() {
                break;
            }

            self.process_group(transfer_id, cancel, &mut group, jobs).await?;

            // Unfinished files go back to the front, keeping their place in line.
            for w in group.iter().rev() {
                let job = &mut jobs[w.job];
                if job.failure.is_some() {
                    job.handle = None;
                    ready.push(w.job); // commit_ready records the failure
                } else if job.next_chunk >= job.total_chunks {
                    job.handle = None; // closes the file
                    ready.push(w.job);
                } else {
                    queue.push_front(w.job);
                }
            }
            let waiting: u64 = ready.iter().map(|&j| jobs[j].size).sum();
            if ready.len() >= COMMIT_FILES || waiting >= COMMIT_BYTES || queue.is_empty() {
                self.commit_ready(transfer_id, items, jobs, &mut ready, outcomes).await?;
            }
        }
        self.commit_ready(transfer_id, items, jobs, &mut ready, outcomes).await?;
        // Nothing should be left without an outcome; if something is, say so rather than lose it.
        for job in jobs.iter() {
            if outcomes[job.item].is_none() {
                outcomes[job.item] = Some(UploadOutcome::failed(&items[job.item].path, FailureKind::Internal, "the file was not uploaded"));
                self.transfer_manager.file_finished(transfer_id);
            }
        }
        Ok(())
    }

    /// Hashes each window, asks for upload targets for all of them at once, and
    /// uploads the chunks the server does not already hold.
    async fn process_group(
        &self,
        transfer_id: &str,
        cancel: &tokio_util::sync::CancellationToken,
        group: &mut Vec<Window>,
        jobs: &mut [Job],
    ) -> Result<(), PlatriumError> {
        // Hash. Opening a file is the first thing that can go wrong on this device.
        for w in group.iter_mut() {
            let job = &mut jobs[w.job];
            if job.failure.is_some() {
                continue;
            }
            if job.handle.is_none() {
                match job.source.open().await {
                    Ok(h) => {
                        job.mime = Some(h.get_mime_type().await);
                        job.handle = Some(h);
                    }
                    Err(e) => {
                        job.fail(FailureKind::Io, e);
                        continue;
                    }
                }
            }
            let file = job.handle.as_ref().expect("opened above");
            let processor = ChunkProcessor::new(file);
            match processor.scan_chunk_hashes(w.start, w.count, &self.transfer_manager).await {
                Ok(scanned) => w.hashes = scanned.into_iter().map(|c| c.hash).collect(),
                Err(e) => job.fail(FailureKind::Io, e),
            }
        }

        // Presign every window that is still good, in one call.
        let live: Vec<usize> = (0..group.len()).filter(|&k| jobs[group[k].job].failure.is_none()).collect();
        if live.is_empty() {
            return Ok(());
        }
        let items: Vec<models::FilesUploadChunksItem> = live
            .iter()
            .map(|&k| {
                let w = &group[k];
                let job = &jobs[w.job];
                let mut it = models::FilesUploadChunksItem::new(job.ticket.clone(), w.hashes.clone());
                // The window holding the file's last chunk ends the file.
                it.contains_eof_chunk = Some(w.start + w.count >= job.total_chunks);
                it
            })
            .collect();
        let resp = match files_api::upload_session_chunks(&self.api_config, models::FilesUploadSessionChunksRequest::new(items)).await {
            Ok(r) => r,
            Err(e) => {
                // The call failed as a whole, so every file in it fails, and the batch carries on.
                let err = PlatriumError::from_api(e);
                if matches!(err, PlatriumError::Unauthorized(_)) {
                    return Err(err);
                }
                for &k in &live {
                    jobs[group[k].job].fail(FailureKind::Network, err.to_string());
                }
                return Ok(());
            }
        };
        for (r, &k) in resp.items.iter().zip(&live) {
            let w = &group[k];
            if w.hashes.iter().any(|h| !r.receipts.contains_key(h)) {
                jobs[w.job].fail(FailureKind::Internal, "the server did not issue a receipt for every chunk");
            }
        }

        // Upload the chunks that are missing, once each, however many files share them.
        let mut source_of: HashMap<&str, (usize, usize)> = HashMap::new(); // hash -> (job, chunk index)
        for &k in &live {
            let w = &group[k];
            if jobs[w.job].failure.is_some() {
                continue;
            }
            for (i, h) in w.hashes.iter().enumerate() {
                source_of.entry(h.as_str()).or_insert((w.job, w.start + i));
            }
        }
        // Not the API's client: the URL is the permission, and storage must not see a token.
        let client = &self.http_client;
        let manager = &self.transfer_manager;
        let mut uploads = FuturesUnordered::new();
        for (hash, upload) in &resp.uploads {
            let Some(&(j, index)) = source_of.get(hash.as_str()) else { continue };
            let job = &jobs[j];
            let Some(file) = job.handle.clone() else { continue };
            let len = job.chunk_len(index);
            let cancel = cancel.clone();
            let hash = hash.clone();
            uploads.push(async move {
                let one = async {
                    let _slot = manager.acquire_slot().await;
                    let processor = ChunkProcessor::new(&file);
                    let bytes = processor.read_single_chunk(index).await.map_err(|e| (FailureKind::Io, e))?;
                    let mut put = client.put(&upload.url).body(bytes);
                    for (name, value) in &upload.headers {
                        put = put.header(name, value);
                    }
                    let put = put.send();
                    let res = tokio::select! {
                        _ = cancel.cancelled() => return Err((FailureKind::Cancelled, "Transfer cancelled".to_string())),
                        r = put => r.map_err(|e| (FailureKind::Network, format!("chunk PUT failed: {}", e.without_url())))?,
                    };
                    if !res.status().is_success() {
                        let status = res.status();
                        let body = res.text().await.unwrap_or_default();
                        return Err((FailureKind::Network, format!("chunk PUT HTTP {status}: {body}")));
                    }
                    manager.add_transferred_bytes(transfer_id, len);
                    Ok(())
                };
                one.await.map_err(|(kind, msg)| (hash, kind, msg))
            });
        }
        // A failed chunk fails every file in the group that holds it.
        let mut failed_hashes: HashMap<String, (FailureKind, String)> = HashMap::new();
        while let Some(r) = uploads.next().await {
            if let Err((hash, kind, msg)) = r {
                if kind == FailureKind::Cancelled {
                    return Err(PlatriumError::InternalError("Transfer cancelled".into()));
                }
                failed_hashes.insert(hash, (kind, msg));
            }
        }
        drop(uploads);

        // Chunks the server already had need no upload but still count as progress.
        for &k in &live {
            let w = &group[k];
            let missing = |h: &String| resp.uploads.contains_key(h);
            for (i, h) in w.hashes.iter().enumerate() {
                if !missing(h) && jobs[w.job].failure.is_none() {
                    let len = jobs[w.job].chunk_len(w.start + i);
                    self.transfer_manager.add_transferred_bytes(transfer_id, len);
                }
            }
        }

        // Record the receipts, or the failure, of each window.
        for (r, &k) in resp.items.iter().zip(&live) {
            let w = &group[k];
            let job = &mut jobs[w.job];
            if job.failure.is_some() {
                continue;
            }
            if let Some((kind, msg)) = w.hashes.iter().find_map(|h| failed_hashes.get(h)) {
                job.fail(*kind, msg.clone());
                continue;
            }
            for h in &w.hashes {
                job.receipts.push((h.clone(), r.receipts[h].clone()));
            }
            job.next_chunk = w.start + w.count;
            #[cfg(not(target_arch = "wasm32"))]
            if let Some(file) = &job.handle {
                file.release(job.next_chunk as u64 * CHUNK_SIZE_BYTES).await;
            }
        }
        Ok(())
    }

    /// Commits the finished files, and records what became of each.
    async fn commit_ready(
        &self,
        transfer_id: &str,
        items: &[Item<FileSource>],
        jobs: &mut [Job],
        ready: &mut Vec<usize>,
        outcomes: &mut [Option<UploadOutcome>],
    ) -> Result<(), PlatriumError> {
        let mut pending: Vec<usize> = Vec::new();
        for j in ready.drain(..) {
            if let Some((kind, msg)) = jobs[j].failure.clone() {
                outcomes[jobs[j].item] = Some(UploadOutcome::failed(&items[jobs[j].item].path, kind, msg));
                self.transfer_manager.file_finished(transfer_id);
            } else {
                pending.push(j);
            }
        }

        // Split so no request is huge.
        let mut batches: Vec<Vec<usize>> = Vec::new();
        let (mut cur, mut receipts) = (Vec::new(), 0usize);
        for j in pending {
            let r = jobs[j].receipts.len();
            if !cur.is_empty() && (cur.len() >= 1000 || receipts + r > COMMIT_RECEIPTS) {
                batches.push(std::mem::take(&mut cur));
                receipts = 0;
            }
            receipts += r;
            cur.push(j);
        }
        if !cur.is_empty() {
            batches.push(cur);
        }

        for batch in batches {
            let files: Vec<models::FilesUploadCommitItem> = batch
                .iter()
                .map(|&j| {
                    let job = &jobs[j];
                    let mut item = models::FilesUploadCommitItem::new(
                        job.ticket.clone(),
                        job.receipts
                            .iter()
                            .map(|(h, r)| models::FilesUploadSessionCommitChunk::new(h.clone(), r.clone()))
                            .collect(),
                    );
                    item.mime_type = job.mime.clone();
                    item
                })
                .collect();
            let resp = match files_api::upload_session_commit(&self.api_config, models::FilesUploadSessionCommitRequest::new(files)).await {
                Ok(r) => r,
                Err(e) => {
                    // As in `process_group`: these files fail, and those already committed are still reported.
                    let err = PlatriumError::from_api(e);
                    if matches!(err, PlatriumError::Unauthorized(_)) {
                        return Err(err);
                    }
                    for &j in &batch {
                        let item_idx = jobs[j].item;
                        outcomes[item_idx] = Some(UploadOutcome::failed(&items[item_idx].path, FailureKind::Network, err.to_string()));
                        self.transfer_manager.file_finished(transfer_id);
                    }
                    continue;
                }
            };
            for (k, &j) in batch.iter().enumerate() {
                let item_idx = jobs[j].item;
                let path = &items[item_idx].path;
                let outcome = match resp.results.get(k) {
                    Some(r) if r.ok => UploadOutcome {
                        path: path.clone(),
                        status: UploadStatus::Uploaded,
                        name: Some(jobs[j].name.clone()),
                        file_id: r.file_id.clone().or_else(|| Some(jobs[j].file_id.clone())),
                        version_id: r.version_id.clone().or_else(|| Some(jobs[j].version_id.clone())),
                        failure: None,
                        message: None,
                    },
                    Some(r) => UploadOutcome::failed(
                        path,
                        r.error_code.map(FailureKind::from).unwrap_or(FailureKind::Internal),
                        r.error.clone().unwrap_or_default(),
                    ),
                    None => UploadOutcome::failed(path, FailureKind::Internal, "the server returned no result for this file"),
                };
                outcomes[item_idx] = Some(outcome);
                jobs[j].receipts = Vec::new(); // done with them
                self.transfer_manager.file_finished(transfer_id);
            }
        }
        Ok(())
    }
}

/// What to call a batch in progress events: the folder's name when everything is
/// inside one top-level folder, else "N files".
fn label_for(items: &[Item<FileSource>]) -> String {
    let mut top: Option<&str> = None;
    for it in items {
        let first = it.path.split('/').next().unwrap_or("");
        if it.parent.is_none() && it.kind == Kind::File {
            return format!("{} files", items.iter().filter(|i| i.kind == Kind::File).count());
        }
        match top {
            None => top = Some(first),
            Some(t) if t == first => {}
            Some(_) => return format!("{} files", items.iter().filter(|i| i.kind == Kind::File).count()),
        }
    }
    top.map(str::to_string).unwrap_or_else(|| "upload".to_string())
}

// ---------------------------------------------------------------------------
// The public API
// ---------------------------------------------------------------------------

/// Turns the one outcome of a single-file upload into the result or typed error callers expect.
pub(crate) fn single(result: BatchUploadResult) -> Result<UploadResult, PlatriumError> {
    let Some(o) = result.outcomes.into_iter().next() else {
        return Err(PlatriumError::InternalError("the upload produced no result".into()));
    };
    match o.status {
        UploadStatus::Uploaded => Ok(UploadResult {
            file_id: o.file_id.unwrap_or_default(),
            version_id: o.version_id.unwrap_or_default(),
        }),
        UploadStatus::Failed => {
            let msg = o.message.unwrap_or_default();
            Err(match o.failure {
                Some(FailureKind::Conflict) => PlatriumError::Conflict(msg),
                Some(FailureKind::StorageFull) => PlatriumError::StorageFull(msg),
                Some(FailureKind::Forbidden) => PlatriumError::Forbidden(msg),
                Some(FailureKind::NotFound) => PlatriumError::NotFound(msg),
                Some(FailureKind::Invalid) => PlatriumError::BadRequest(msg),
                Some(FailureKind::Cancelled) => PlatriumError::InternalError("Transfer cancelled".into()),
                _ => PlatriumError::ApiError(msg),
            })
        }
    }
}

/// A source's one file as a batch entry.
pub(crate) fn entry_of(source: &UploadSource) -> InEntry<FileSource> {
    InEntry {
        path: source.file_name.clone(),
        kind: Kind::File,
        size: source.xplat.size(),
        source: Some(FileSource::Ready(source.xplat.clone())),
    }
}

#[cfg_attr(not(target_arch = "wasm32"), uniffi::export(async_runtime = "tokio"))]
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
impl Api {
    /// Uploads a batch of files and folders into a folder, in one transfer.
    ///
    /// Access is checked once for the whole batch, folders are created, and files
    /// whose bytes the server already has are not sent again. Names need not be unique. A failure belongs
    /// to its file: the result says what became of each. The call itself fails only
    /// for something that stops the whole batch, such as being signed out.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = uploadBatch))]
    pub async fn upload_batch(
        &self,
        parent_id: String,
        batch: &UploadBatch,
        options: UploadOptions,
    ) -> Result<BatchUploadResult, PlatriumError> {
        let entries = batch.entries.lock().expect("batch lock").clone();
        if entries.is_empty() {
            return Err(PlatriumError::BadRequest("nothing to upload".into()));
        }
        let inner = self.0.clone();
        inner.run_upload(Target::Folder(parent_id), entries, &options).await
    }

    /// Uploads a file as a new file under a folder. `version_name` optionally labels its first version.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = upload))]
    pub async fn upload(
        &self,
        parent_id: String,
        source: &UploadSource,
        version_name: Option<String>,
    ) -> Result<UploadResult, PlatriumError> {
        let inner = self.0.clone();
        let opts = UploadOptions { version_name, ..Default::default() };
        let result = inner.run_upload(Target::Folder(parent_id), vec![entry_of(source)], &opts).await?;
        single(result)
    }

    /// Uploads new content as the next version of an existing file.
    ///
    /// `base_version_id` is the version the new content was made from. If the file has a newer
    /// version by the time the upload finishes, nothing is changed and the call fails with
    /// `Conflict`. The file keeps its name; `source`'s name is not used.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = uploadVersion))]
    pub async fn upload_version(
        &self,
        file_id: String,
        base_version_id: String,
        source: &UploadSource,
        version_name: Option<String>,
    ) -> Result<UploadResult, PlatriumError> {
        let inner = self.0.clone();
        let opts = UploadOptions { version_name, ..Default::default() };
        let target = Target::Version { file_id, base_version_id: Some(base_version_id), force: false, lock_id: None };
        single(inner.run_upload(target, vec![entry_of(source)], &opts).await?)
    }

    /// Uploads new content as the next version of an existing file, replacing whatever is
    /// current. Use it to resolve a `Conflict` in favor of this upload.
    ///
    /// `base_version_id` is the version the new content was made from, if that is known. If
    /// another one is current, that one is marked in the file's history as replaced without
    /// having been seen.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = overwrite))]
    pub async fn overwrite(
        &self,
        file_id: String,
        source: &UploadSource,
        version_name: Option<String>,
        base_version_id: Option<String>,
    ) -> Result<UploadResult, PlatriumError> {
        let inner = self.0.clone();
        let opts = UploadOptions { version_name, ..Default::default() };
        let target = Target::Version { file_id, base_version_id, force: true, lock_id: None };
        single(inner.run_upload(target, vec![entry_of(source)], &opts).await?)
    }

    /// Cancels a running transfer, upload or download, by the ID its events carry.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = cancelUpload))]
    pub async fn cancel_upload(&self, client_file_id: String) {
        let inner = self.0.clone();
        inner.transfer_manager.cancel_transfer(&client_file_id);
    }
}
