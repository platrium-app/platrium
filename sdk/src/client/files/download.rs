//! Downloading files and folders.
//!
//! Everything starts from a listing: the server expands what was asked for into
//! files (each with a signed ticket) and folders, a page at a time. A ticket is
//! the right to read one version of one file, so after the listing the server
//! is only asked for chunk URLs, and those can be reused until they expire.
//! Tickets are short-lived and renewed as a download goes on.
//!
//! Where the bytes go depends on the destination:
//!
//! * a **file**: one file, written wherever each chunk lands (natively) or in order (in a browser);
//! * a **zip**: any number of files as one archive, written in order, which is all a browser stream allows;
//! * a **tree** (native): the platform creates the folders and files and hands back a descriptor for each.

use crate::errors::PlatriumError;
use crate::fs::chunks::CHUNK_SIZE_BYTES;
use crate::net::manager::NetworkTransferManager;
use crate::net::transfers::{TransferDirection, TransferMetadata};
use crate::xplat::file::XPlatFile;
#[cfg(not(target_arch = "wasm32"))]
use crate::xplat::file::{Descriptor, from_descriptor};
use futures::stream::{FuturesOrdered, FuturesUnordered, StreamExt};
use platrium_restapi::apis::configuration::Configuration;
use platrium_restapi::apis::files_api;
use platrium_restapi::models;
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, HashMap, HashSet};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use super::zip::{self, ZipWriter};
use super::Api;

/// A boxed future. Native futures must be `Send` to run on the multi-threaded runtime; a
/// browser is single threaded and its futures are not.
#[cfg(not(target_arch = "wasm32"))]
type BoxFut<'a, T> = std::pin::Pin<Box<dyn std::future::Future<Output = T> + Send + 'a>>;
#[cfg(target_arch = "wasm32")]
type BoxFut<'a, T> = std::pin::Pin<Box<dyn std::future::Future<Output = T> + 'a>>;

/// Chunk fetches in flight at once during a bulk download: 8 x 4 MiB of memory at most.
const WINDOW: usize = 8;
/// Entries per listing page.
const LIST_PAGE: i32 = 500;
/// A presigned URL with less than this left is treated as expired.
const URL_SLACK_SECS: i64 = 60;
/// Renew tickets once they have less than this left.
const TICKET_SLACK_SECS: i64 = 300;
/// Most chunk indices in one presign call (the server's cap).
const PRESIGN_INDICES: usize = 512;

/// How long a download waits, in all, for storage to confirm chunks that were just uploaded.
const PROCESSING_WAIT: Duration = Duration::from_secs(30);

/// How long a download still waits for chunks that storage hasn't confirmed, a little longer each
/// time it asks.
struct Patience {
    left: Duration,
    next: Duration,
}

impl Patience {
    fn new() -> Self {
        Self { left: PROCESSING_WAIT, next: Duration::from_millis(250) }
    }

    /// Waits before the next try. False if the time is up.
    async fn wait(&mut self) -> bool {
        if self.left.is_zero() {
            return false;
        }
        let pause = self.next.min(self.left);
        self.left -= pause;
        self.next = (self.next * 2).min(Duration::from_secs(4));
        sleep(pause).await;
        true
    }
}

fn still_processing() -> PlatriumError {
    PlatriumError::Processing("the file was just uploaded and is still being processed; try again in a moment".into())
}

async fn sleep(time: Duration) {
    #[cfg(not(target_arch = "wasm32"))]
    tokio::time::sleep(time).await;
    #[cfg(target_arch = "wasm32")]
    {
        // A window and a worker both have it, but they share no type that says so.
        let done = js_sys::Promise::new(&mut |resolve, _| {
            use wasm_bindgen::JsCast;
            let global = js_sys::global();
            let set_timeout: js_sys::Function = js_sys::Reflect::get(&global, &"setTimeout".into()).expect("setTimeout").unchecked_into();
            let _ = set_timeout.call2(&global, &resolve, &(time.as_millis() as f64).into());
        });
        let _ = wasm_bindgen_futures::JsFuture::from(done).await;
    }
}

fn now_secs() -> i64 {
    #[cfg(not(target_arch = "wasm32"))]
    {
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_secs() as i64)
            .unwrap_or(0)
    }
    #[cfg(target_arch = "wasm32")]
    {
        (js_sys::Date::now() / 1000.0) as i64
    }
}

// ---------------------------------------------------------------------------
// Destinations
// ---------------------------------------------------------------------------

/// Creates the folders and files of a downloaded tree. The platform implements
/// this, so it decides where things go and how (a directory path, a
/// document-provider URI, a sandbox).
#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export(callback_interface)]
pub trait DownloadSink: Send + Sync {
    /// Creates the folder at `path`, relative to the root of the download, and any
    /// missing parents. Returns false if it cannot.
    fn create_dir(&self, path: String) -> bool;
    /// Opens the file at `path` for writing, creating or replacing it, and any missing
    /// parents. The SDK owns the descriptor and closes it. Returns -1 if it cannot.
    fn open_for_write(&self, path: String, size: u64) -> Descriptor;
    /// Called once a file is completely written (`ok`), or has failed and should be discarded.
    fn finished(&self, path: String, ok: bool);
}

#[derive(Clone)]
pub(crate) enum DestKind {
    /// One file.
    File(XPlatFile),
    /// An archive of many files, written in order.
    Zip(XPlatFile),
    /// A tree the platform creates.
    #[cfg(not(target_arch = "wasm32"))]
    Tree(Arc<dyn DownloadSink>),
}

/// Where a download's bytes go.
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
#[derive(uniffi::Object, Clone)]
pub struct DownloadDestination {
    pub(crate) kind: DestKind,
}

#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export]
impl DownloadDestination {
    /// One file, written to an open descriptor.
    #[uniffi::constructor]
    pub fn new(fd: Descriptor) -> Self {
        let file = unsafe { from_descriptor(fd) };
        Self { kind: DestKind::File(XPlatFile::new(file)) }
    }

    /// Any number of files as one zip archive, written to an open descriptor.
    #[uniffi::constructor]
    pub fn zip(fd: Descriptor) -> Self {
        let file = unsafe { from_descriptor(fd) };
        Self { kind: DestKind::Zip(XPlatFile::new(file)) }
    }

    /// A folder tree, created by the platform through `sink`.
    #[uniffi::constructor]
    pub fn tree(sink: Box<dyn DownloadSink>) -> Self {
        Self { kind: DestKind::Tree(Arc::from(sink)) }
    }
}

/// For Rust programs. The apps download to files.
#[cfg(not(target_arch = "wasm32"))]
impl DownloadDestination {
    /// One file, or a range of it, handed on in order as it arrives. The stream ends when the
    /// destination is dropped, so whoever reads it has to ask the download whether it worked.
    /// A slow reader slows the download down.
    pub fn stream() -> (Self, impl futures::Stream<Item = bytes::Bytes> + Send + Unpin + 'static) {
        let (file, mut content) = XPlatFile::new_write_stream();
        (Self { kind: DestKind::File(file) }, futures::stream::poll_fn(move |cx| content.poll_recv(cx)))
    }
}

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen]
impl DownloadDestination {
    /// One file, written to a stream.
    #[wasm_bindgen(constructor)]
    pub fn new(stream: web_sys::WritableStream) -> Self {
        Self { kind: DestKind::File(XPlatFile::new_write_stream(stream)) }
    }

    /// Any number of files as one zip archive, written to a stream.
    pub fn zip(stream: web_sys::WritableStream) -> Self {
        Self { kind: DestKind::Zip(XPlatFile::new_write_stream(stream)) }
    }
}

/// Writes in order to a file or stream, tracking the offset a file needs.
struct SeqWriter {
    file: XPlatFile,
    #[cfg(not(target_arch = "wasm32"))]
    offset: u64,
}

impl SeqWriter {
    fn new(file: XPlatFile) -> Self {
        Self {
            file,
            #[cfg(not(target_arch = "wasm32"))]
            offset: 0,
        }
    }

    async fn write(&mut self, bytes: bytes::Bytes) -> Result<(), PlatriumError> {
        if bytes.is_empty() {
            return Ok(());
        }
        #[cfg(not(target_arch = "wasm32"))]
        if !self.file.is_stream() {
            self.file
                .write_exact_at(self.offset, &bytes)
                .await
                .map_err(|e| PlatriumError::InternalError(format!("Failed to write: {e}")))?;
            self.offset += bytes.len() as u64;
            return Ok(());
        }
        self.file
            .write_sequentially(bytes)
            .await
            .map_err(|e| PlatriumError::InternalError(format!("Failed to write: {e}")))
    }
}

// ---------------------------------------------------------------------------
// Fetching chunks
// ---------------------------------------------------------------------------

/// Why a chunk fetch failed.
enum FetchError {
    /// The presigned URL doesn't work any more: it has expired, or the chunk moved to other
    /// storage.
    UrlExpired,
    Other(PlatriumError),
}

/// Fetches bytes `start..=end` of a chunk from its presigned URL.
async fn fetch_range(client: &reqwest::Client, url: &str, start: u64, end: u64) -> Result<bytes::Bytes, FetchError> {
    let res = client
        .get(url)
        .header("Range", format!("bytes={start}-{end}"))
        .send()
        .await
        .map_err(|e| FetchError::Other(PlatriumError::ApiError(format!("Chunk GET failed: {:?}", e.without_url()))))?;
    let status = res.status();
    if matches!(status, reqwest::StatusCode::UNAUTHORIZED | reqwest::StatusCode::FORBIDDEN | reqwest::StatusCode::NOT_FOUND) {
        return Err(FetchError::UrlExpired);
    }
    let body = res
        .bytes()
        .await
        .map_err(|e| FetchError::Other(PlatriumError::ApiError(format!("Failed to read chunk bytes: {:?}", e.without_url()))))?;
    match status {
        reqwest::StatusCode::PARTIAL_CONTENT => Ok(body),
        reqwest::StatusCode::OK => {
            // The backend ignored the Range header, so cut the piece out ourselves.
            let (s, e) = (start as usize, end as usize);
            Ok(if body.len() > e {
                body.slice(s..=e)
            } else if body.len() > s {
                body.slice(s..)
            } else {
                body.slice(0..0)
            })
        }
        other => Err(FetchError::Other(PlatriumError::ApiError(format!("Chunk GET HTTP {other}")))),
    }
}

/// A ticket that has lapsed is refused with this message.
fn ticket_expired(e: &PlatriumError) -> bool {
    matches!(e, PlatriumError::Unauthorized(m) if m.contains("ticket expired"))
}

/// Asks for URLs of `indices` of the file the ticket is for.
async fn presign(config: &Configuration, items: Vec<(&str, Vec<i32>)>) -> Result<Vec<models::FilesDownloadChunksItemResult>, PlatriumError> {
    let items = items.into_iter().map(|(t, i)| models::FilesDownloadChunksItem::new(t.to_string(), i)).collect();
    let resp = files_api::download_session_chunks(config, models::FilesDownloadSessionChunksRequest::new(items))
        .await
        .map_err(PlatriumError::from_api)?;
    Ok(resp.items)
}

/// Asks for a fresh URL for one chunk.
async fn presign_one(config: &Configuration, ticket: &str, index: usize) -> Result<String, PlatriumError> {
    let mut r = presign(config, vec![(ticket, vec![index as i32])]).await?;
    r.pop()
        .and_then(|mut r| r.chunks.remove(&index.to_string()))
        .map(|c| c.download_url)
        .ok_or_else(|| PlatriumError::ApiError(format!("chunk {index} of the file is not available")))
}

/// Fetches bytes of a chunk. If the URL is refused, `fresh` supplies a new one and the
/// fetch is tried once more.
async fn fetch_chunk_range<F, Fut>(client: &reqwest::Client, url: &str, start: u64, end: u64, fresh: F) -> Result<bytes::Bytes, PlatriumError>
where
    F: FnOnce() -> Fut,
    Fut: std::future::Future<Output = Result<String, PlatriumError>>,
{
    match fetch_range(client, url, start, end).await {
        Ok(b) => Ok(b),
        Err(FetchError::Other(e)) => Err(e),
        Err(FetchError::UrlExpired) => {
            let url = fresh().await?;
            match fetch_range(client, &url, start, end).await {
                Ok(b) => Ok(b),
                Err(FetchError::UrlExpired) => Err(PlatriumError::ApiError("the storage doesn't have a chunk, or refused its URL twice".into())),
                Err(FetchError::Other(e)) => Err(e),
            }
        }
    }
}

/// Renews tickets, returning the new ones in the order given (`None` where access is gone).
async fn refresh_tickets(config: &Configuration, tickets: Vec<String>) -> Result<Vec<Option<String>>, PlatriumError> {
    let resp = files_api::download_session_refresh(config, models::FilesDownloadRefreshRequest::new(tickets))
        .await
        .map_err(PlatriumError::from_api)?;
    Ok(resp.tickets.into_iter().map(|t| t.ticket).collect())
}

// ---------------------------------------------------------------------------
// One file
// ---------------------------------------------------------------------------

struct DownloadSessionInner {
    session_id: String,
    file_id: String,
    version_id: String,
    file_name: String,
    file_size: u64,
    mime_type: String,
    ticket: Mutex<String>,
    /// Presigned URLs by chunk index, with the Unix time they expire.
    urls: Mutex<HashMap<usize, (String, i64)>>,
    api_config: Arc<Configuration>,
    transfer_manager: Arc<NetworkTransferManager>,
    http_client: reqwest::Client,
}

/// A file opened for download. It holds the file's ticket and the chunk URLs it
/// has been given, and reuses them for as many reads as you make.
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
#[derive(Clone, uniffi::Object)]
pub struct DownloadSession(Arc<DownloadSessionInner>);

impl DownloadSessionInner {
    fn ticket(&self) -> String {
        self.ticket.lock().expect("ticket lock").clone()
    }

    fn remember(&self, chunks: HashMap<String, models::FilesDownloadSessionPresignedChunk>) {
        let mut urls = self.urls.lock().expect("url lock");
        for (idx, c) in chunks {
            if let Ok(i) = idx.parse::<usize>() {
                urls.insert(i, (c.download_url, c.expires_at));
            }
        }
    }

    /// Renews this file's ticket. Fails if access is gone.
    async fn renew_ticket(&self) -> Result<(), PlatriumError> {
        let renewed = refresh_tickets(&self.api_config, vec![self.ticket()]).await?;
        match renewed.into_iter().next().flatten() {
            Some(t) => {
                *self.ticket.lock().expect("ticket lock") = t;
                Ok(())
            }
            None => Err(PlatriumError::NotFound("the file is no longer available".into())),
        }
    }

    /// URLs for `indices`, but at least for the first, which it waits for if storage hasn't
    /// confirmed that chunk yet. If there is none for the first, that is an error, never a
    /// silently missing piece of the file.
    async fn urls_for(&self, indices: &[usize]) -> Result<HashMap<usize, String>, PlatriumError> {
        let mut patience = Patience::new();
        loop {
            let (got, processing) = self.ask_urls(indices).await?;
            match indices.first() {
                Some(first) if !got.contains_key(first) => {
                    if !processing.contains(first) {
                        return Err(PlatriumError::ApiError(format!("chunk {first} of the file is not available")));
                    }
                    if !patience.wait().await {
                        return Err(still_processing());
                    }
                }
                _ => return Ok(got),
            }
        }
    }

    /// The URLs for `indices` that there are, from what the session already holds and from the
    /// server for the rest, and which of `indices` storage hasn't confirmed yet.
    async fn ask_urls(&self, indices: &[usize]) -> Result<(HashMap<usize, String>, HashSet<usize>), PlatriumError> {
        let now = now_secs();
        let mut got = HashMap::new();
        let mut processing = HashSet::new();
        {
            let urls = self.urls.lock().expect("url lock");
            for &i in indices {
                if let Some((u, exp)) = urls.get(&i) {
                    if *exp > now + URL_SLACK_SECS {
                        got.insert(i, u.clone());
                    }
                }
            }
        }
        let missing: Vec<i32> = indices.iter().filter(|i| !got.contains_key(i)).map(|&i| i as i32).collect();
        for batch in missing.chunks(PRESIGN_INDICES) {
            let mut renewed = false;
            let answer = loop {
                match presign(&self.api_config, vec![(&self.ticket(), batch.to_vec())]).await {
                    Ok(mut r) => {
                        break r.pop().ok_or_else(|| PlatriumError::ApiError("the server said nothing about the file".into()))?;
                    }
                    Err(e) if ticket_expired(&e) && !renewed => {
                        self.renew_ticket().await?;
                        renewed = true;
                    }
                    Err(e) => return Err(e),
                }
            };
            for (idx, c) in &answer.chunks {
                if let Ok(i) = idx.parse::<usize>() {
                    got.insert(i, c.download_url.clone());
                }
            }
            processing.extend(answer.processing.iter().map(|&i| i as usize));
            self.remember(answer.chunks);
        }
        Ok((got, processing))
    }

    /// Fetches bytes of one chunk, asking for a fresh URL once if the held one was refused.
    async fn fetch_chunk(&self, index: usize, url: &str, start: u64, end: u64) -> Result<bytes::Bytes, PlatriumError> {
        fetch_chunk_range(&self.http_client, url, start, end, || async {
            self.urls.lock().expect("url lock").remove(&index);
            let fresh = self.urls_for(&[index]).await?;
            fresh.get(&index).cloned().ok_or_else(|| PlatriumError::ApiError(format!("no URL for chunk {index}")))
        })
        .await
    }

    pub(crate) async fn stream_range_to_impl(
        &self,
        destination: &DownloadDestination,
        range_start_byte: u64,
        range_end_byte: u64,
    ) -> Result<(), PlatriumError> {
        let DestKind::File(target) = &destination.kind else {
            return Err(PlatriumError::BadRequest("a single file needs a file destination; use downloadBatch for zip or tree".into()));
        };
        if range_start_byte > range_end_byte || range_end_byte >= self.file_size {
            return Err(PlatriumError::InternalError("Invalid byte range for download stream".to_string()));
        }

        let total_bytes_to_transfer = range_end_byte.saturating_sub(range_start_byte) + 1;
        let transfer = self
            .transfer_manager
            .init_transfer(
                &self.session_id,
                TransferDirection::Download,
                total_bytes_to_transfer,
                TransferMetadata::FileDownloadEvent { file_id: self.file_id.clone() },
            );
        self.transfer_manager.start_transfer(&self.session_id);

        match self.stream_chunks(target, range_start_byte, range_end_byte, &transfer.cancel).await {
            Ok(()) => {
                self.transfer_manager.complete_transfer(&self.session_id);
                Ok(())
            }
            Err(e) => {
                self.transfer_manager.emit_error(&self.session_id, format!("{e:?}"));
                Err(e)
            }
        }
    }

    async fn stream_chunks(
        &self,
        target: &XPlatFile,
        range_start_byte: u64,
        range_end_byte: u64,
        cancel_token: &tokio_util::sync::CancellationToken,
    ) -> Result<(), PlatriumError> {
        let indices: Vec<usize> = crate::fs::chunks::byte_range_to_chunk_indices(range_start_byte, range_end_byte).collect();

        // Only a few chunks are ever in flight. A player asks for "from here to the end" and then
        // reads as it plays, so fetching the whole range at once would buffer the file ahead of it
        // (in a browser, in memory), compete with the next seek for bandwidth, and be wasted when
        // the player cancels. A file takes writes anywhere, so its chunks are written as they
        // arrive; a stream needs them in order.
        let in_order = target.is_stream();
        let window = self.transfer_manager.limits.download_window.max(1);
        let mut fetches = FuturesUnordered::new();
        // What arrived and isn't written yet, by its place in `indices`.
        let mut arrived: BTreeMap<usize, Result<bytes::Bytes, PlatriumError>> = BTreeMap::new();
        let mut written = 0;

        let mut urls: HashMap<usize, String> = HashMap::new();
        let mut next = 0;
        loop {
            while fetches.len() + arrived.len() < window && next < indices.len() {
                if cancel_token.is_cancelled() {
                    return Err(PlatriumError::InternalError("Transfer cancelled".to_string()));
                }
                let place = next;
                let chunk_idx = indices[place];
                next += 1;
                if !urls.contains_key(&chunk_idx) {
                    // URLs for the next stretch of chunks, in one call.
                    let upcoming = &indices[place..(place + PRESIGN_INDICES).min(indices.len())];
                    urls = tokio::select! {
                        _ = cancel_token.cancelled() => return Err(PlatriumError::InternalError("Transfer cancelled".to_string())),
                        r = self.urls_for(upcoming) => r?,
                    };
                }
                let url = urls
                    .remove(&chunk_idx)
                    .ok_or_else(|| PlatriumError::ApiError(format!("no URL for chunk {chunk_idx}")))?;
                let (start_off, end_off) = crate::fs::chunks::get_chunk_local_range(range_start_byte, range_end_byte, chunk_idx);
                let transfer_manager = self.transfer_manager.clone();
                let cancel_token = cancel_token.clone();
                let this = self;
                fetches.push(async move {
                    let _slot = transfer_manager.acquire_slot().await;
                    let payload = tokio::select! {
                        _ = cancel_token.cancelled() => Err(PlatriumError::InternalError("Transfer cancelled".to_string())),
                        r = this.fetch_chunk(chunk_idx, &url, start_off, end_off) => r,
                    };
                    (place, payload)
                });
            }

            let ready = if in_order { arrived.remove_entry(&written) } else { arrived.pop_first() };
            #[cfg_attr(target_arch = "wasm32", allow(unused_variables))] // a browser has only streams here
            let Some((place, payload)) = ready else {
                let Some((place, payload)) = fetches.next().await else { break };
                arrived.insert(place, payload);
                continue;
            };
            let payload = payload?;
            written += 1;
            if payload.is_empty() {
                continue;
            }

            let len = payload.len() as u64;
            let write = async {
                #[cfg(not(target_arch = "wasm32"))]
                if !in_order {
                    let chunk_idx = indices[place];
                    let (start_off, _) = crate::fs::chunks::get_chunk_local_range(range_start_byte, range_end_byte, chunk_idx);
                    return target.write_exact_at(chunk_idx as u64 * CHUNK_SIZE_BYTES + start_off, &payload).await;
                }
                target.write_sequentially(payload).await
            };
            let mut write = std::pin::pin!(write);
            loop {
                // The fetches go on meanwhile. Otherwise they would keep their slots, which
                // everyone shares, for as long as this reader takes.
                tokio::select! {
                    biased;
                    r = &mut write => {
                        r.map_err(|e| PlatriumError::InternalError(format!("Failed to write chunk: {e}")))?;
                        break;
                    }
                    Some((place, payload)) = fetches.next() => { arrived.insert(place, payload); }
                }
            }
            self.transfer_manager.add_transferred_bytes(&self.session_id, len);
        }
        Ok(())
    }
}

#[cfg_attr(not(target_arch = "wasm32"), uniffi::export(async_runtime = "tokio"))]
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
impl DownloadSession {
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(getter, js_name = sessionId))]
    pub fn session_id(&self) -> String {
        self.0.session_id.clone()
    }

    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(getter, js_name = fileName))]
    pub fn file_name(&self) -> String {
        self.0.file_name.clone()
    }

    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(getter, js_name = fileSize))]
    pub fn file_size(&self) -> u64 {
        self.0.file_size
    }

    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(getter, js_name = mimeType))]
    pub fn mime_type(&self) -> String {
        self.0.mime_type.clone()
    }

    /// The ID of the version being downloaded.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(getter, js_name = versionId))]
    pub fn version_id(&self) -> String {
        self.0.version_id.clone()
    }

    /// Streams the entire file to the destination.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = streamTo))]
    pub async fn stream_to(&self, destination: &DownloadDestination) -> Result<(), PlatriumError> {
        let inner = self.0.clone();
        let range_end_byte = inner.file_size.saturating_sub(1);
        inner.stream_range_to_impl(destination, 0, range_end_byte).await
    }

    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = streamRangeTo))]
    pub async fn stream_range_to(
        &self,
        destination: &DownloadDestination,
        range_start_byte: u64,
        range_end_byte: u64,
    ) -> Result<(), PlatriumError> {
        let inner = self.0.clone();
        inner.stream_range_to_impl(destination, range_start_byte, range_end_byte).await
    }
}

#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export(async_runtime = "tokio")]
impl DownloadSession {
    /// Reads bytes `start..=end` into memory, for a player that asks for small pieces as it
    /// goes. Not a transfer: it sends no progress events, and any number can run at once.
    /// Stops early if the file does.
    pub async fn read_range(&self, start: u64, end: u64) -> Result<Vec<u8>, PlatriumError> {
        let inner = &self.0;
        if start > end || start >= inner.file_size {
            return Err(PlatriumError::BadRequest("the range is outside the file".into()));
        }
        let end = end.min(inner.file_size - 1);
        let indices: Vec<usize> = crate::fs::chunks::byte_range_to_chunk_indices(start, end).collect();
        let mut out = Vec::with_capacity((end - start + 1) as usize);
        let mut urls = inner.urls_for(&indices).await?;
        for index in indices {
            let (from, to) = crate::fs::chunks::get_chunk_local_range(start, end, index);
            if !urls.contains_key(&index) {
                urls = inner.urls_for(&[index]).await?;
            }
            let _slot = inner.transfer_manager.acquire_slot().await;
            out.extend_from_slice(&inner.fetch_chunk(index, &urls[&index], from, to).await?);
        }
        Ok(out)
    }
}

// ---------------------------------------------------------------------------
// Many files
// ---------------------------------------------------------------------------

/// One file or folder to download.
#[derive(Clone, Debug, Serialize, Deserialize, uniffi::Record)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(from_wasm_abi))]
#[serde(rename_all = "camelCase")]
pub struct DownloadItem {
    /// A file or folder ID. A folder is downloaded with everything in it.
    pub id: String,
    /// An older version of a file, instead of the current one. Ignored for a folder.
    #[cfg_attr(target_arch = "wasm32", tsify(optional))]
    #[serde(default)]
    pub version_id: Option<String>,
}

/// What to download.
#[derive(Clone, Debug, Serialize, Deserialize, uniffi::Record)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(from_wasm_abi))]
#[serde(rename_all = "camelCase")]
pub struct DownloadRequest {
    pub items: Vec<DownloadItem>,
    /// What to call the transfer in progress events. Defaults to the item's or "N items".
    #[cfg_attr(target_arch = "wasm32", tsify(optional))]
    #[serde(default)]
    pub label: Option<String>,
    /// The ID progress events carry, to tell which download they belong to and to cancel it.
    /// Must be unique. Defaults to a random one.
    #[cfg_attr(target_arch = "wasm32", tsify(optional))]
    #[serde(default)]
    #[uniffi(default = None)]
    pub transfer_id: Option<String>,
}

/// A file that could not be downloaded.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize, uniffi::Record)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
#[serde(rename_all = "camelCase")]
pub struct DownloadFailure {
    pub path: String,
    pub message: String,
}

/// What a bulk download did.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize, uniffi::Record)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
#[serde(rename_all = "camelCase")]
pub struct BatchDownloadResult {
    pub files_downloaded: u32,
    pub files_failed: u32,
    pub folders: u32,
    /// Files and folders left out because the caller may see them but not download them.
    pub skipped: u32,
    pub bytes: u64,
    pub failures: Vec<DownloadFailure>,
}

#[cfg(target_arch = "wasm32")]
impl From<BatchDownloadResult> for wasm_bindgen::JsValue {
    fn from(v: BatchDownloadResult) -> Self {
        serde_wasm_bindgen::to_value(&v).unwrap_or(wasm_bindgen::JsValue::NULL)
    }
}

/// A file in a listing, with the ticket to read it.
struct Ticketed {
    path: String,
    size: u64,
    ticket: String,
    chunks: usize,
    /// Set if the file cannot be downloaded: it failed to open, or its access was lost.
    failed: Option<String>,
}

/// The work of one page, in the order the archive needs it.
enum Step {
    Dir(String),
    /// A file with no content.
    Empty(usize),
    Chunk(usize, usize),
}

/// The state of a download while it runs.
struct BulkState {
    files: Vec<Ticketed>,
    /// Presigned URLs by (file, chunk), with their expiry.
    urls: HashMap<(usize, usize), (String, i64)>,
    /// Chunks that storage hadn't confirmed when last asked, by (file, chunk).
    processing: HashSet<(usize, usize)>,
    tickets_expire_at: i64,
}

/// What is being written to.
enum Writer {
    #[cfg(not(target_arch = "wasm32"))]
    Tree {
        sink: Arc<dyn DownloadSink>,
        /// Files being written, by file index.
        open: HashMap<usize, XPlatFile>,
    },
    Zip {
        out: SeqWriter,
        zip: ZipWriter,
    },
}

impl BulkState {
    /// Renews the tickets of every file in the page that has not finished, if they are about to lapse.
    async fn renew_if_due(&mut self, config: &Configuration, from_file: usize) -> Result<(), PlatriumError> {
        if self.tickets_expire_at - now_secs() > TICKET_SLACK_SECS {
            return Ok(());
        }
        let idx: Vec<usize> = (from_file..self.files.len()).filter(|&i| self.files[i].failed.is_none() && self.files[i].chunks > 0).collect();
        for part in idx.chunks(1000) {
            let renewed = refresh_tickets(config, part.iter().map(|&i| self.files[i].ticket.clone()).collect()).await?;
            for (&i, t) in part.iter().zip(renewed) {
                match t {
                    Some(t) => self.files[i].ticket = t,
                    None => self.files[i].failed = Some("no longer available".into()),
                }
            }
        }
        self.tickets_expire_at = now_secs() + 25 * 60;
        Ok(())
    }

    /// The URL for chunk `c` of file `f`, which is at `steps[pos]`, asking for it (and the chunks
    /// after it) if it is not held, and waiting if storage hasn't confirmed it yet. The inner error
    /// is why there is none.
    async fn url_for(
        &mut self,
        config: &Configuration,
        steps: &[Step],
        pos: usize,
        patience: &mut Patience,
    ) -> Result<Result<String, PlatriumError>, PlatriumError> {
        let Step::Chunk(f, c) = steps[pos] else { unreachable!("only chunks have URLs") };
        let held = |s: &BulkState| s.urls.get(&(f, c)).filter(|(_, exp)| *exp > now_secs() + URL_SLACK_SECS).map(|(u, _)| u.clone());
        loop {
            if let Some(url) = held(self) {
                return Ok(Ok(url));
            }
            self.ensure_urls(config, steps, pos).await?;
            if held(self).is_none() {
                if !self.processing.contains(&(f, c)) {
                    return Ok(Err(PlatriumError::ApiError(format!("chunk {c} of {} is not available", self.files[f].path))));
                }
                if !patience.wait().await {
                    return Ok(Err(still_processing()));
                }
            }
        }
    }

    /// Makes sure URLs are held for the next chunks in `steps` from `pos`, asking for as many as one call allows.
    async fn ensure_urls(&mut self, config: &Configuration, steps: &[Step], pos: usize) -> Result<(), PlatriumError> {
        let now = now_secs();
        let mut want: Vec<(usize, Vec<i32>)> = Vec::new(); // file -> indices
        let mut total = 0;
        for step in &steps[pos..] {
            if total >= PRESIGN_INDICES {
                break;
            }
            let Step::Chunk(f, c) = *step else { continue };
            if self.files[f].failed.is_some() {
                continue;
            }
            if matches!(self.urls.get(&(f, c)), Some((_, exp)) if *exp > now + URL_SLACK_SECS) {
                continue;
            }
            match want.last_mut() {
                Some((lf, idx)) if *lf == f => idx.push(c as i32),
                _ => want.push((f, vec![c as i32])),
            }
            total += 1;
        }
        if want.is_empty() {
            return Ok(());
        }
        let items: Vec<(&str, Vec<i32>)> = want.iter().map(|(f, idx)| (self.files[*f].ticket.as_str(), idx.clone())).collect();
        let results = presign(config, items).await?;
        self.processing.clear();
        for ((f, _), answer) in want.iter().zip(results) {
            self.processing.extend(answer.processing.iter().map(|&i| (*f, i as usize)));
            for (idx, c) in answer.chunks {
                if let Ok(i) = idx.parse::<usize>() {
                    self.urls.insert((*f, i), (c.download_url, c.expires_at));
                }
            }
        }
        Ok(())
    }
}

impl super::ApiInner {
    pub(crate) async fn run_download(&self, request: DownloadRequest, destination: &DownloadDestination) -> Result<BatchDownloadResult, PlatriumError> {
        if request.items.is_empty() {
            return Err(PlatriumError::BadRequest("nothing to download".into()));
        }
        let label = request.label.clone().unwrap_or_else(|| {
            if request.items.len() == 1 { "download".to_string() } else { format!("{} items", request.items.len()) }
        });
        let transfer_id = request.transfer_id.clone().unwrap_or_else(|| uuid::Uuid::new_v4().to_string());
        let transfer = self
            .transfer_manager
            .init_batch_transfer(&transfer_id, TransferDirection::Download, 0, 0, TransferMetadata::BatchDownloadEvent { label });
        match self.run_download_inner(&transfer_id, &transfer.cancel, request, destination).await {
            Ok(r) => {
                self.transfer_manager.complete_transfer(&transfer_id);
                Ok(r)
            }
            Err(e) => {
                self.transfer_manager.emit_error(&transfer_id, e.to_string());
                Err(e)
            }
        }
    }

    async fn run_download_inner(
        &self,
        transfer_id: &str,
        cancel: &tokio_util::sync::CancellationToken,
        request: DownloadRequest,
        destination: &DownloadDestination,
    ) -> Result<BatchDownloadResult, PlatriumError> {
        let mut writer = match &destination.kind {
            #[cfg(not(target_arch = "wasm32"))]
            DestKind::Tree(sink) => Writer::Tree { sink: sink.clone(), open: HashMap::new() },
            DestKind::Zip(out) => Writer::Zip {
                out: SeqWriter::new(out.clone()),
                zip: ZipWriter::new(zip::dos_from_unix(now_secs())),
            },
            DestKind::File(_) => {
                return Err(PlatriumError::BadRequest("a bulk download needs a zip or tree destination".into()));
            }
        };

        let selection: Vec<models::FilesDownloadSelection> = request
            .items
            .iter()
            .map(|i| {
                let mut s = models::FilesDownloadSelection::new(i.id.clone());
                s.version_id = i.version_id.clone();
                s
            })
            .collect();

        let mut result = BatchDownloadResult { files_downloaded: 0, files_failed: 0, folders: 0, skipped: 0, bytes: 0, failures: Vec::new() };
        let mut cursor: Option<String> = None;
        // Names are not unique on the server, but a destination holds one thing per path.
        let mut used_paths: std::collections::HashSet<String> = std::collections::HashSet::new();
        let mut seen_dirs: std::collections::HashSet<String> = std::collections::HashSet::new();
        // One for the whole download, so that many such files don't add up.
        let mut patience = Patience::new();
        self.transfer_manager.start_transfer(transfer_id);

        loop {
            if cancel.is_cancelled() {
                return Err(PlatriumError::InternalError("Transfer cancelled".into()));
            }
            let mut req = models::FilesDownloadSessionInitRequest::new(selection.clone());
            req.cursor = cursor.take();
            req.limit = Some(LIST_PAGE);
            let page = files_api::download_session_initialize(&self.api_config, req)
                .await
                .map_err(PlatriumError::from_api)?;

            result.skipped += page.skipped.max(0) as u32;
            let mut state = BulkState { files: Vec::new(), urls: HashMap::new(), processing: HashSet::new(), tickets_expire_at: page.tickets_expire_at };
            let mut steps: Vec<Step> = Vec::new();
            let mut page_bytes = 0u64;
            for entry in page.entries {
                match entry.kind {
                    models::FilesDownloadEntryKind::Folder => {
                        // Two folders of one name are one folder when written out.
                        if seen_dirs.insert(entry.path.to_lowercase()) {
                            steps.push(Step::Dir(entry.path));
                        }
                    }
                    models::FilesDownloadEntryKind::File => {
                        let size = entry.size.unwrap_or(0).max(0) as u64;
                        let Some(ticket) = entry.ticket else { continue };
                        let f = state.files.len();
                        let chunks = size.div_ceil(CHUNK_SIZE_BYTES) as usize;
                        let path = super::tree::unique_path(&mut used_paths, &entry.path);
                        state.files.push(Ticketed { path, size, ticket, chunks, failed: None });
                        page_bytes += size;
                        if chunks == 0 {
                            steps.push(Step::Empty(f));
                        } else {
                            steps.extend((0..chunks).map(|c| Step::Chunk(f, c)));
                        }
                    }
                }
            }
            self.transfer_manager.grow_transfer(transfer_id, page_bytes, state.files.len() as u32);

            self.download_page(transfer_id, cancel, &mut state, steps, &mut patience, &mut writer, &mut result).await?;

            match page.next_cursor {
                Some(c) => cursor = Some(c),
                None => break,
            }
        }

        // An archive ends with its directory of contents.
        #[allow(irrefutable_let_patterns)] // a browser build has only the zip writer
        if let Writer::Zip { out, zip } = &mut writer {
            let tail = zip.finish().map_err(|e| PlatriumError::InternalError(e.to_string()))?;
            out.write(tail.into()).await?;
        }
        Ok(result)
    }

    /// Downloads one page: its folders, empty files and chunks, in order.
    async fn download_page(
        &self,
        transfer_id: &str,
        cancel: &tokio_util::sync::CancellationToken,
        state: &mut BulkState,
        steps: Vec<Step>,
        patience: &mut Patience,
        writer: &mut Writer,
        result: &mut BatchDownloadResult,
    ) -> Result<(), PlatriumError> {
        let manager = &self.transfer_manager;
        let client = &self.http_client;
        let zip_mode = matches!(writer, Writer::Zip { .. });

        // Each chunk is fetched in a future; futures finish in the order they were started,
        // so what is written is in order however the network behaves.
        type Fetched = Result<(usize, usize, Option<bytes::Bytes>), (usize, PlatriumError)>;
        let mut inflight: FuturesOrdered<BoxFut<'_, Fetched>> = FuturesOrdered::new();
        let mut pos = 0;
        let mut remaining_chunks: HashMap<usize, usize> = HashMap::new();
        for s in &steps {
            if let Step::Chunk(f, _) = s {
                *remaining_chunks.entry(*f).or_insert(0) += 1;
            }
        }
        // `steps` index of each in-flight future, oldest first.
        let mut order: std::collections::VecDeque<usize> = std::collections::VecDeque::new();

        loop {
            // Start as much as the window allows.
            while inflight.len() < WINDOW && pos < steps.len() {
                if cancel.is_cancelled() {
                    return Err(PlatriumError::InternalError("Transfer cancelled".into()));
                }
                let step_idx = pos;
                pos += 1;
                order.push_back(step_idx);
                match &steps[step_idx] {
                    Step::Dir(_) | Step::Empty(_) => {
                        inflight.push_back(Box::pin(async move { Ok((usize::MAX, step_idx, None)) }));
                    }
                    Step::Chunk(f, c) => {
                        let (f, c) = (*f, *c);
                        if state.files[f].failed.is_some() {
                            inflight.push_back(Box::pin(async move { Ok((f, c, None)) }));
                            continue;
                        }
                        state.renew_if_due(&self.api_config, f).await?;
                        let url = tokio::select! {
                            _ = cancel.cancelled() => return Err(PlatriumError::InternalError("Transfer cancelled".into())),
                            r = state.url_for(&self.api_config, &steps, step_idx, patience) => r?,
                        };
                        let url = match url {
                            Ok(url) => url,
                            // A zip entry cut short would be silently wrong, so it fails the download.
                            Err(e) if zip_mode => return Err(e),
                            Err(e) => {
                                state.files[f].failed = Some(e.message().to_string());
                                inflight.push_back(Box::pin(async move { Ok((f, c, None)) }));
                                continue;
                            }
                        };
                        let len = (state.files[f].size - c as u64 * CHUNK_SIZE_BYTES).min(CHUNK_SIZE_BYTES);
                        let ticket = state.files[f].ticket.clone();
                        let cancel = cancel.clone();
                        let config = self.api_config.clone();
                        inflight.push_back(Box::pin(async move {
                            let _slot = manager.acquire_slot().await;
                            let fetch = fetch_chunk_range(client, &url, 0, len - 1, || presign_one(&config, &ticket, c));
                            let bytes = tokio::select! {
                                _ = cancel.cancelled() => return Err((f, PlatriumError::InternalError("Transfer cancelled".into()))),
                                r = fetch => r.map_err(|e| (f, e))?,
                            };
                            if bytes.len() as u64 != len {
                                return Err((f, PlatriumError::ApiError(format!("chunk {c} had {} bytes, expected {len}", bytes.len()))));
                            }
                            Ok((f, c, Some(bytes)))
                        }));
                    }
                }
            }

            let Some(done) = inflight.next().await else { break };
            let step_idx = order.pop_front().expect("one step per future");
            match (&steps[step_idx], done) {
                (Step::Dir(path), _) => {
                    result.folders += 1;
                    match writer {
                        #[cfg(not(target_arch = "wasm32"))]
                        Writer::Tree { sink, .. } => {
                            if !sink.create_dir(path.clone()) {
                                result.failures.push(DownloadFailure { path: path.clone(), message: "the folder could not be created".into() });
                            }
                        }
                        Writer::Zip { out, zip } => {
                            let bytes = zip.add_directory(path).map_err(|e| PlatriumError::InternalError(e.to_string()))?;
                            out.write(bytes.into()).await?;
                        }
                    }
                }
                (Step::Empty(f), _) => {
                    self.begin_file(writer, state, *f, result).await?;
                    self.end_file(transfer_id, writer, state, *f, result).await?;
                }
                (Step::Chunk(f, c), Ok((_, _, Some(bytes)))) => {
                    let (f, c) = (*f, *c);
                    if c == 0 {
                        self.begin_file(writer, state, f, result).await?;
                    }
                    if state.files[f].failed.is_none() {
                        match writer {
                            #[cfg(not(target_arch = "wasm32"))]
                            Writer::Tree { open, .. } => {
                                if let Some(file) = open.get(&f) {
                                    if let Err(e) = file.write_exact_at(c as u64 * CHUNK_SIZE_BYTES, &bytes).await {
                                        state.files[f].failed = Some(format!("failed to write: {e}"));
                                    }
                                }
                            }
                            Writer::Zip { out, zip } => {
                                zip.write_data(&bytes).map_err(|e| PlatriumError::InternalError(e.to_string()))?;
                                out.write(bytes.clone()).await?;
                            }
                        }
                        manager.add_transferred_bytes(transfer_id, bytes.len() as u64);
                        result.bytes += bytes.len() as u64;
                    }
                    let left = remaining_chunks.get_mut(&f).expect("counted above");
                    *left -= 1;
                    if *left == 0 {
                        self.end_file(transfer_id, writer, state, f, result).await?;
                    }
                }
                (Step::Chunk(f, _), Ok((_, _, None))) => {
                    // The file had already failed: count the chunk off.
                    let f = *f;
                    let left = remaining_chunks.get_mut(&f).expect("counted above");
                    *left -= 1;
                    if *left == 0 {
                        self.end_file(transfer_id, writer, state, f, result).await?;
                    }
                }
                (Step::Chunk(f, _), Err((_, e))) => {
                    // In an archive, a file cut short would be silently wrong, so the whole
                    // download fails. In a tree, only that file does.
                    if zip_mode {
                        return Err(e);
                    }
                    let f = *f;
                    state.files[f].failed = Some(e.to_string());
                    let left = remaining_chunks.get_mut(&f).expect("counted above");
                    *left -= 1;
                    if *left == 0 {
                        self.end_file(transfer_id, writer, state, f, result).await?;
                    }
                }
            }
        }
        Ok(())
    }

    /// Opens a file for writing, or starts its entry in the archive.
    async fn begin_file(&self, writer: &mut Writer, state: &mut BulkState, f: usize, _result: &mut BatchDownloadResult) -> Result<(), PlatriumError> {
        let file = &state.files[f];
        if file.failed.is_some() {
            return Ok(());
        }
        match writer {
            #[cfg(not(target_arch = "wasm32"))]
            Writer::Tree { sink, open } => {
                let fd = sink.open_for_write(file.path.clone(), file.size);
                if fd < 0 {
                    state.files[f].failed = Some("the platform could not open the file for writing".into());
                } else {
                    // SAFETY: the sink hands over a descriptor it no longer uses, per `DownloadSink::open_for_write`.
                    let handle = unsafe { from_descriptor(fd) };
                    open.insert(f, XPlatFile::new(handle));
                }
            }
            Writer::Zip { out, zip } => {
                let header = zip.begin_file(&file.path, file.size).map_err(|e| PlatriumError::InternalError(e.to_string()))?;
                out.write(header.into()).await?;
            }
        }
        Ok(())
    }

    /// Closes a file, or ends its entry in the archive, and records how it went.
    async fn end_file(&self, transfer_id: &str, writer: &mut Writer, state: &mut BulkState, f: usize, result: &mut BatchDownloadResult) -> Result<(), PlatriumError> {
        let failed = state.files[f].failed.clone();
        let path = state.files[f].path.clone();
        match writer {
            #[cfg(not(target_arch = "wasm32"))]
            Writer::Tree { sink, open } => {
                open.remove(&f); // closes the descriptor
                sink.finished(path.clone(), failed.is_none());
            }
            Writer::Zip { out, zip } => {
                let descriptor = zip.end_file().map_err(|e| PlatriumError::InternalError(e.to_string()))?;
                out.write(descriptor.into()).await?;
            }
        }
        match failed {
            None => result.files_downloaded += 1,
            Some(message) => {
                result.files_failed += 1;
                result.failures.push(DownloadFailure { path, message });
            }
        }
        self.transfer_manager.file_finished(transfer_id);
        Ok(())
    }
}

#[cfg_attr(not(target_arch = "wasm32"), uniffi::export(async_runtime = "tokio"))]
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
impl Api {
    /// Opens a file for download. `version_id` picks an older version; without it the
    /// current version is downloaded.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = createDownloadSession))]
    pub async fn create_download_session(
        &self,
        file_id: String,
        version_id: Option<String>,
    ) -> Result<DownloadSession, PlatriumError> {
        let inner = self.0.clone();
        let mut sel = models::FilesDownloadSelection::new(file_id.clone());
        sel.version_id = version_id;
        let req = models::FilesDownloadSessionInitRequest::new(vec![sel]);
        let resp = files_api::download_session_initialize(&inner.api_config, req)
            .await
            .map_err(PlatriumError::from_api)?;
        let entry = resp
            .entries
            .into_iter()
            .find(|e| e.kind == models::FilesDownloadEntryKind::File)
            .ok_or_else(|| PlatriumError::BadRequest("that is not a file".into()))?;
        let ticket = entry.ticket.ok_or_else(|| PlatriumError::InternalError("the server issued no ticket".into()))?;

        Ok(DownloadSession(Arc::new(DownloadSessionInner {
            session_id: uuid::Uuid::new_v4().to_string(),
            file_id,
            version_id: entry.version_id.unwrap_or_default(),
            file_name: entry.path,
            file_size: entry.size.unwrap_or(0).max(0) as u64,
            mime_type: entry.mime_type.unwrap_or_default(),
            ticket: Mutex::new(ticket),
            urls: Mutex::new(HashMap::new()),
            api_config: inner.api_config.clone(),
            transfer_manager: inner.transfer_manager.clone(),
            http_client: inner.http_client.clone(),
        })))
    }

    /// Downloads files and folders together, in one transfer, into a zip archive or a
    /// folder tree (see `DownloadDestination`).
    ///
    /// Folders are expanded by the server, a page at a time, and access is checked once
    /// per page. A file that cannot be downloaded is reported in the result and the rest
    /// carry on, except into a zip, where a file cut short would be silently wrong, so
    /// the whole download fails instead.
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = downloadBatch))]
    pub async fn download_batch(
        &self,
        request: DownloadRequest,
        destination: &DownloadDestination,
    ) -> Result<BatchDownloadResult, PlatriumError> {
        let inner = self.0.clone();
        inner.run_download(request, destination).await
    }
}
