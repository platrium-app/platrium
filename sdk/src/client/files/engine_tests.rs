//! The upload and download engines, run end to end against the in-process fake
//! drive. They check results and also the number of calls made, because fewer
//! calls for more files is the point of the batch protocol.

use super::download::{BatchDownloadResult, DownloadDestination, DownloadItem, DownloadRequest, DownloadSink};
use super::testutil::{self, Shared};
use super::upload::*;
use crate::errors::PlatriumError;
use crate::fs::chunks::CHUNK_SIZE_BYTES;
use crate::net::manager::Limits;
use crate::net::transfers::{NetTransferEvent, TransferStatus};
use std::collections::{BTreeMap, HashSet};
use std::io::Read;
use std::os::unix::io::IntoRawFd;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

const INIT: &str = "POST /files/uploadsession/init";
const CHUNKS: &str = "POST /files/uploadsession/chunks";
const COMMIT: &str = "POST /files/uploadsession/commit";
const D_INIT: &str = "POST /files/downloadsession/init";
const D_CHUNKS: &str = "POST /files/downloadsession/chunks";
const D_REFRESH: &str = "POST /files/downloadsession/refresh";

/// A scratch directory removed when dropped.
struct Scratch(PathBuf);
impl Scratch {
    fn new() -> Self {
        let p = std::env::temp_dir().join(format!("platrium-sdk-test-{}", uuid::Uuid::new_v4()));
        std::fs::create_dir_all(&p).unwrap();
        Scratch(p)
    }
    fn file(&self, name: &str, data: &[u8]) -> PathBuf {
        let p = self.0.join(name);
        std::fs::create_dir_all(p.parent().unwrap()).unwrap();
        std::fs::write(&p, data).unwrap();
        p
    }
}
impl Drop for Scratch {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

/// Deterministic bytes that differ by seed.
fn bytes(seed: u64, len: usize) -> Vec<u8> {
    let mut x = seed.wrapping_mul(0x9E37_79B9_7F4A_7C15) | 1;
    (0..len)
        .map(|_| {
            x ^= x << 13;
            x ^= x >> 7;
            x ^= x << 17;
            (x >> 24) as u8
        })
        .collect()
}

/// Opens files from a table, counting opens and refusing some.
struct Opener {
    paths: Arc<Mutex<BTreeMap<String, PathBuf>>>,
    opens: Arc<AtomicUsize>,
    refuse: Arc<Mutex<HashSet<String>>>,
}
impl FileOpener for Opener {
    fn open_file(&self, token: String) -> i32 {
        self.opens.fetch_add(1, Ordering::SeqCst);
        if self.refuse.lock().unwrap().contains(&token) {
            return -1;
        }
        let path = self.paths.lock().unwrap().get(&token).cloned();
        path.and_then(|p| std::fs::File::open(p).ok()).map(|f| f.into_raw_fd()).unwrap_or(-1)
    }
}

struct Harness {
    drive: Shared,
    api: super::Api,
    scratch: Scratch,
    paths: Arc<Mutex<BTreeMap<String, PathBuf>>>,
    opens: Arc<AtomicUsize>,
    refuse: Arc<Mutex<HashSet<String>>>,
}

impl Harness {
    async fn new() -> Self {
        let (drive, base) = testutil::drive().await;
        Harness {
            drive,
            api: testutil::api(base),
            scratch: Scratch::new(),
            paths: Default::default(),
            opens: Default::default(),
            refuse: Default::default(),
        }
    }

    fn batch(&self) -> std::sync::Arc<UploadBatch> {
        UploadBatch::new(Box::new(Opener { paths: self.paths.clone(), opens: self.opens.clone(), refuse: self.refuse.clone() }))
    }

    /// Writes `data` to disk and adds it to `batch` under `path`.
    fn add(&self, batch: &UploadBatch, path: &str, data: &[u8]) {
        let file = self.scratch.file(&format!("src/{path}"), data);
        self.paths.lock().unwrap().insert(path.to_string(), file);
        batch.add_file(path.to_string(), data.len() as u64, path.to_string());
    }

    fn calls(&self, name: &str) -> usize {
        self.drive.lock().unwrap().calls(name)
    }

    async fn upload(&self, batch: &UploadBatch) -> BatchUploadResult {
        self.api.upload_batch("ROOT".into(), batch, UploadOptions::default()).await.unwrap()
    }
}

fn collect_events(api: &super::Api) -> Arc<Mutex<Vec<NetTransferEvent>>> {
    let events = Arc::new(Mutex::new(Vec::new()));
    let mut rx = api.0.transfer_manager.subscribe_events();
    let sink = events.clone();
    tokio::spawn(async move {
        while let Ok(e) = rx.recv().await {
            sink.lock().unwrap().push(e);
        }
    });
    events
}

#[tokio::test]
async fn a_single_file_costs_one_call_per_stage() {
    let h = Harness::new().await;
    let data = bytes(1, 5000);
    let path = h.scratch.file("a.txt", &data);
    let fd = std::fs::File::open(path).unwrap().into_raw_fd();
    let res = h.api.upload("ROOT".into(), &UploadSource::new("a.txt".into(), fd), Some("First".into())).await.unwrap();

    assert_eq!((res.file_id.is_empty(), res.version_id.is_empty()), (false, false));
    assert_eq!([h.calls(INIT), h.calls(CHUNKS), h.calls(COMMIT)], [1, 1, 1]);
    let d = h.drive.lock().unwrap();
    assert_eq!(d.paths(), ["a.txt"]);
    assert_eq!(d.content("a.txt").unwrap(), data);
    assert_eq!(d.inits[0]["entries"][0]["version_name"], serde_json::Value::Null, "version names are sent with the commit plan only when asked: {}", d.inits[0]);
}

#[tokio::test]
async fn fifty_files_cost_a_handful_of_calls() {
    let h = Harness::new().await;
    let batch = h.batch();
    for i in 0..50u64 {
        h.add(&batch, &format!("f{i:02}.bin"), &bytes(i, 1000 + i as usize));
    }
    let events = collect_events(&h.api);
    let res = h.upload(&batch).await;

    assert_eq!((res.uploaded, res.failed), (50, 0));
    assert_eq!(h.calls(INIT), 1, "one plan for every file");
    // Files go through presign in groups, and finished ones are committed in groups.
    let groups = 50usize.div_ceil(super::upload::FILES_PER_GROUP_FOR_TESTS);
    assert_eq!(h.calls(CHUNKS), groups);
    // Finished files wait until enough have gathered, so they commit in whole groups.
    let per_commit = super::upload::COMMIT_FILES_FOR_TESTS.div_ceil(super::upload::FILES_PER_GROUP_FOR_TESTS) * super::upload::FILES_PER_GROUP_FOR_TESTS;
    assert_eq!(h.calls(COMMIT), 50usize.div_ceil(per_commit));
    let d = h.drive.lock().unwrap();
    assert_eq!(d.puts, 50);
    assert_eq!(d.paths().len(), 50);
    assert_eq!(d.content("f07.bin").unwrap(), bytes(7, 1007));
    drop(d);

    // One transfer, whose progress counts files and bytes.
    tokio::task::yield_now().await;
    tokio::time::sleep(std::time::Duration::from_millis(50)).await;
    let ev = events.lock().unwrap();
    let last = ev.last().expect("events");
    assert!(matches!(last.status, TransferStatus::Completed), "{:?}", last.status);
    assert_eq!((last.files_done, last.files_total), (50, 50));
    assert_eq!(last.bytes_transferred, last.total_bytes);
    assert_eq!(ev.iter().map(|e| e.transfer_id.as_str()).collect::<HashSet<_>>().len(), 1, "one card for the whole batch");
}

#[tokio::test]
async fn identical_content_is_uploaded_once() {
    let h = Harness::new().await;
    let batch = h.batch();
    let same = bytes(9, 4096);
    h.add(&batch, "one.bin", &same);
    h.add(&batch, "two.bin", &same);
    h.add(&batch, "three.bin", &bytes(10, 4096));
    let res = h.upload(&batch).await;
    assert_eq!(res.uploaded, 3);
    assert_eq!(h.drive.lock().unwrap().puts, 2, "the shared chunk goes up once");

    // And a second upload of the same bytes sends nothing.
    let again = h.batch();
    h.add(&again, "copy.bin", &same);
    h.upload(&again).await;
    assert_eq!(h.drive.lock().unwrap().puts, 2);
}

#[tokio::test]
async fn folders_are_planned_with_their_files() {
    let h = Harness::new().await;
    let batch = h.batch();
    h.add(&batch, "Photos/Trip/a.jpg", &bytes(1, 100));
    h.add(&batch, "Photos/b.jpg", &bytes(2, 100));
    h.add(&batch, "top.txt", &bytes(3, 100));
    batch.add_directory("Empty".into());
    let res = h.upload(&batch).await;

    assert_eq!((res.uploaded, res.failed, res.folders_created), (3, 0, 3));
    let d = h.drive.lock().unwrap();
    assert_eq!(d.paths(), ["Photos/Trip/a.jpg", "Photos/b.jpg", "top.txt"]);
    let mut folders: Vec<_> = d.folders.values().filter(|p| !p.is_empty()).cloned().collect();
    folders.sort();
    assert_eq!(folders, ["Empty", "Photos", "Photos/Trip"]);
    assert_eq!(d.calls(INIT), 1);
    // Folders in the same page are named by ref, not by an ID the client does not have yet.
    let entries = d.inits[0]["entries"].as_array().unwrap();
    let trip = entries.iter().find(|e| e["name"] == "Trip").unwrap();
    assert!(trip["parent_ref"].is_string() && trip["parent_id"].is_null(), "{trip}");
}

#[tokio::test]
async fn a_big_file_is_hashed_and_presigned_in_windows() {
    let h = Harness::new().await;
    let batch = h.batch();
    // 10 chunks, with windows of 3: four presign calls for the one file.
    let size = 9 * CHUNK_SIZE_BYTES as usize + 123;
    let mut data = vec![0u8; size];
    for c in 0..10 {
        let start = c * CHUNK_SIZE_BYTES as usize;
        data[start..start + 8].copy_from_slice(&(c as u64 + 1).to_le_bytes());
    }
    h.add(&batch, "big.bin", &data);
    let res = h.upload(&batch).await;

    assert_eq!(res.uploaded, 1, "{res:?}");
    let windows = 10usize.div_ceil(super::upload::WINDOW_CHUNKS_FOR_TESTS);
    assert_eq!(h.calls(CHUNKS), windows);
    assert_eq!(h.calls(COMMIT), 1);
    let d = h.drive.lock().unwrap();
    let stored = d.files.iter().find(|f| f.path == "big.bin").unwrap();
    assert_eq!(stored.chunks.len(), 10);
    for (i, h) in stored.chunks.iter().enumerate() {
        assert_eq!(&d.chunks[h][..8], &(i as u64 + 1).to_le_bytes(), "chunk {i} is out of order");
    }
    assert_eq!(d.content("big.bin").unwrap(), data);
}

#[tokio::test]
async fn an_empty_file_is_committed_without_chunks() {
    let h = Harness::new().await;
    let batch = h.batch();
    h.add(&batch, "empty.txt", &[]);
    h.add(&batch, "full.txt", b"x");
    let res = h.upload(&batch).await;
    assert_eq!((res.uploaded, res.failed), (2, 0));
    assert_eq!(h.drive.lock().unwrap().content("empty.txt").unwrap(), Vec::<u8>::new());
}

#[tokio::test]
async fn a_failing_file_does_not_stop_the_others() {
    let h = Harness::new().await;
    let batch = h.batch();
    let bad = bytes(77, 2048);
    h.add(&batch, "ok1.bin", &bytes(1, 2048));
    h.add(&batch, "bad.bin", &bad);
    h.add(&batch, "unopenable.bin", &bytes(2, 2048));
    h.add(&batch, "ok2.bin", &bytes(3, 2048));
    h.refuse.lock().unwrap().insert("unopenable.bin".into());
    {
        use sha2::{Digest, Sha256};
        let hash = testutil::hex(&Sha256::digest(&bad));
        h.drive.lock().unwrap().fail_puts.insert(hash);
    }
    let res = h.upload(&batch).await;

    assert_eq!((res.uploaded, res.failed), (2, 2), "{res:?}");
    let by: BTreeMap<_, _> = res.outcomes.iter().map(|o| (o.path.as_str(), o)).collect();
    assert_eq!(by["bad.bin"].failure, Some(FailureKind::Network));
    assert_eq!(by["unopenable.bin"].failure, Some(FailureKind::Io));
    assert_eq!(by["ok1.bin"].status, UploadStatus::Uploaded);
    assert_eq!(h.drive.lock().unwrap().paths(), ["ok1.bin", "ok2.bin"]);
}

#[tokio::test]
async fn files_are_opened_one_group_at_a_time() {
    let h = Harness::new().await;
    let batch = h.batch();
    for i in 0..13u64 {
        h.add(&batch, &format!("f{i}.bin"), &bytes(i, 500));
    }
    h.upload(&batch).await;
    // Each file is opened once: the SDK holds descriptors only as long as it needs them.
    assert_eq!(h.opens.load(Ordering::SeqCst), 13);
}

#[tokio::test]
async fn new_versions_name_the_file_and_surface_conflicts_as_typed_errors() {
    let h = Harness::new().await;
    let first = h.batch();
    h.add(&first, "doc.txt", b"one");
    let res = h.upload(&first).await;
    let file_id = res.outcomes[0].file_id.clone().unwrap();
    let version_id = res.outcomes[0].version_id.clone().unwrap();

    let src = |data: &[u8]| {
        let p = h.scratch.file("v.txt", data);
        UploadSource::new("ignored.txt".into(), std::fs::File::open(p).unwrap().into_raw_fd())
    };
    let v2 = h.api.upload_version(file_id.clone(), version_id.clone(), &src(b"two"), Some("Second".into())).await.unwrap();
    assert_eq!(v2.file_id.as_str(), file_id.as_str());
    {
        let d = h.drive.lock().unwrap();
        let sent = d.inits.last().unwrap()["entries"][0].clone();
        assert_eq!((sent["file_id"].as_str(), sent["base_version_id"].as_str()), (Some(file_id.as_str()), Some(version_id.as_str())));
        assert!(sent["force"].is_null() && sent["parent_id"].is_null(), "{sent}");
        assert_eq!(sent["version_name"], "Second");
    }

    h.api.overwrite(file_id.clone(), &src(b"three"), None, None).await.unwrap();
    {
        let d = h.drive.lock().unwrap();
        let sent = d.inits.last().unwrap()["entries"][0].clone();
        assert_eq!(sent["force"], true);
        assert!(sent["base_version_id"].is_null(), "{sent}");
    }

    h.api.overwrite(file_id.clone(), &src(b"3b"), None, Some(version_id.clone())).await.unwrap();
    {
        let d = h.drive.lock().unwrap();
        let sent = d.inits.last().unwrap()["entries"][0].clone();
        assert_eq!((sent["force"].as_bool(), sent["base_version_id"].as_str()), (Some(true), Some(version_id.as_str())));
    }

    h.drive.lock().unwrap().conflict_commits = true;
    let err = h.api.upload_version(file_id, version_id, &src(b"four"), None).await.unwrap_err();
    assert!(matches!(err, PlatriumError::Conflict(ref m) if m.contains("changed")), "{err:?}");
}

#[tokio::test]
async fn an_escaping_path_is_refused_before_anything_is_sent() {
    let h = Harness::new().await;
    let batch = h.batch();
    h.add(&batch, "ok.txt", b"x");
    batch.add_file("../evil.txt".into(), 1, "ok.txt".into());
    let err = h.api.upload_batch("ROOT".into(), &batch, UploadOptions::default()).await.unwrap_err();
    assert!(matches!(err, PlatriumError::BadRequest(_)), "{err:?}");
    assert_eq!(h.calls(INIT), 0);
}

// ---------------------------------------------------------------------------
// Downloads
// ---------------------------------------------------------------------------

/// Writes a downloaded tree under a directory.
struct DirSink {
    root: PathBuf,
    finished: Arc<Mutex<Vec<(String, bool)>>>,
    refuse: HashSet<String>,
}
impl DownloadSink for DirSink {
    fn create_dir(&self, path: String) -> bool {
        std::fs::create_dir_all(self.root.join(path)).is_ok()
    }
    fn open_for_write(&self, path: String, _size: u64) -> i32 {
        if self.refuse.contains(&path) {
            return -1;
        }
        let p = self.root.join(path);
        std::fs::create_dir_all(p.parent().unwrap()).ok();
        std::fs::File::create(p).map(|f| f.into_raw_fd()).unwrap_or(-1)
    }
    fn finished(&self, path: String, ok: bool) {
        self.finished.lock().unwrap().push((path, ok));
    }
}

fn read_tree(root: &Path) -> BTreeMap<String, Option<Vec<u8>>> {
    fn walk(root: &Path, dir: &Path, out: &mut BTreeMap<String, Option<Vec<u8>>>) {
        for e in std::fs::read_dir(dir).unwrap() {
            let p = e.unwrap().path();
            let rel = p.strip_prefix(root).unwrap().to_string_lossy().to_string();
            if p.is_dir() {
                out.insert(format!("{rel}/"), None);
                walk(root, &p, out);
            } else {
                out.insert(rel, Some(std::fs::read(&p).unwrap()));
            }
        }
    }
    let mut out = BTreeMap::new();
    walk(root, root, &mut out);
    out
}

/// Uploads a small tree and returns the ID of the folder holding it.
async fn seed(h: &Harness) -> String {
    let batch = h.batch();
    h.add(&batch, "Photos/a.jpg", &bytes(1, 5000));
    h.add(&batch, "Photos/Trip/b.jpg", &bytes(2, CHUNK_SIZE_BYTES as usize + 5)); // two chunks
    h.add(&batch, "Photos/Trip/Deep/c.jpg", &bytes(3, 40));
    h.add(&batch, "Photos/empty.txt", &[]);
    batch.add_directory("Photos/Nothing".into());
    h.add(&batch, "readme.txt", b"read me");
    h.upload(&batch).await;
    let d = h.drive.lock().unwrap();
    d.folders.iter().find(|(_, p)| *p == "Photos").map(|(id, _)| id.clone()).unwrap()
}

fn request(ids: &[&str]) -> DownloadRequest {
    DownloadRequest { items: ids.iter().map(|i| DownloadItem { id: i.to_string(), version_id: None }).collect(), label: None, transfer_id: None }
}

#[tokio::test]
async fn a_folder_downloads_into_a_tree_the_platform_creates() {
    let h = Harness::new().await;
    let photos = seed(&h).await;
    let out = Scratch::new();
    let finished = Arc::new(Mutex::new(Vec::new()));
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.clone(), finished: finished.clone(), refuse: HashSet::new() }));

    let res: BatchDownloadResult = h.api.download_batch(request(&[&photos]), &dest).await.unwrap();
    assert_eq!((res.files_downloaded, res.files_failed, res.skipped), (4, 0, 0), "{res:?}");

    let tree = read_tree(&out.0);
    assert_eq!(tree["Photos/a.jpg"], Some(bytes(1, 5000)));
    assert_eq!(tree["Photos/Trip/b.jpg"], Some(bytes(2, CHUNK_SIZE_BYTES as usize + 5)));
    assert_eq!(tree["Photos/Trip/Deep/c.jpg"], Some(bytes(3, 40)));
    assert_eq!(tree["Photos/empty.txt"], Some(vec![]));
    assert_eq!(tree["Photos/Nothing/"], None, "an empty folder is recreated");
    assert!(finished.lock().unwrap().iter().all(|(_, ok)| *ok));
    assert_eq!(finished.lock().unwrap().len(), 4);
}

#[tokio::test]
async fn folders_and_files_download_together_as_one_zip() {
    let h = Harness::new().await;
    let photos = seed(&h).await;
    let readme = h.drive.lock().unwrap().files.iter().find(|f| f.path == "readme.txt").unwrap().id.clone();

    let out = Scratch::new();
    let zip_path = out.0.join("out.zip");
    let fd = std::fs::File::create(&zip_path).unwrap().into_raw_fd();
    let events = collect_events(&h.api);
    let res = h.api.download_batch(request(&[&photos, &readme]), &DownloadDestination::zip(fd)).await.unwrap();
    assert_eq!((res.files_downloaded, res.files_failed), (5, 0), "{res:?}");

    // Read it back with an independent zip implementation.
    let mut ar = zip::ZipArchive::new(std::fs::File::open(&zip_path).unwrap()).expect("a valid archive");
    let mut got: BTreeMap<String, Vec<u8>> = BTreeMap::new();
    for i in 0..ar.len() {
        let mut f = ar.by_index(i).unwrap();
        let mut data = Vec::new();
        f.read_to_end(&mut data).unwrap();
        got.insert(f.name().to_string(), data);
    }
    assert_eq!(got["Photos/a.jpg"], bytes(1, 5000));
    assert_eq!(got["Photos/Trip/b.jpg"], bytes(2, CHUNK_SIZE_BYTES as usize + 5));
    assert_eq!(got["Photos/Trip/Deep/c.jpg"], bytes(3, 40));
    assert_eq!(got["Photos/empty.txt"], Vec::<u8>::new());
    assert_eq!(got["readme.txt"], b"read me");
    assert!(got.contains_key("Photos/Nothing/") && got.contains_key("Photos/Trip/"), "folders are in the archive: {:?}", got.keys());

    tokio::time::sleep(std::time::Duration::from_millis(50)).await;
    let last = events.lock().unwrap().last().cloned().unwrap();
    assert!(matches!(last.status, TransferStatus::Completed));
    assert_eq!(last.files_done, last.files_total);
}

#[tokio::test]
async fn a_long_listing_is_followed_page_by_page() {
    let h = Harness::new().await;
    let batch = h.batch();
    for i in 0..9u64 {
        h.add(&batch, &format!("many/f{i}.bin"), &bytes(i, 300));
    }
    h.upload(&batch).await;
    let many = h.drive.lock().unwrap().folders.iter().find(|(_, p)| *p == "many").map(|(id, _)| id.clone()).unwrap();
    h.drive.lock().unwrap().page = 3;

    let out = Scratch::new();
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.clone(), finished: Default::default(), refuse: HashSet::new() }));
    let res = h.api.download_batch(request(&[&many]), &dest).await.unwrap();
    assert_eq!(res.files_downloaded, 9);
    assert_eq!(h.calls(D_INIT), 4, "ten entries (the folder and nine files) at three a page");
    assert_eq!(read_tree(&out.0).len(), 10);
}

#[tokio::test]
async fn chunk_urls_for_a_whole_page_come_in_one_call() {
    let h = Harness::new().await;
    let photos = seed(&h).await;
    let out = Scratch::new();
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.clone(), finished: Default::default(), refuse: HashSet::new() }));
    h.api.download_batch(request(&[&photos]), &dest).await.unwrap();
    // Four files' worth of chunks across the page are asked for together.
    assert_eq!(h.calls(D_CHUNKS), 1);
    assert_eq!(h.calls(D_INIT), 1);
}

#[tokio::test]
async fn a_chunk_url_that_stopped_working_is_replaced_and_retried() {
    // It expired, or the chunk is in other storage now.
    for status in [403, 404] {
        chunk_url_fails_once(status).await;
    }
}

async fn chunk_url_fails_once(status: u16) {
    let h = Harness::new().await;
    let photos = seed(&h).await;
    let a = {
        let d = h.drive.lock().unwrap();
        d.files.iter().find(|f| f.path == "Photos/a.jpg").unwrap().chunks[0].clone()
    };
    h.drive.lock().unwrap().expire_once.insert(a, status);

    let out = Scratch::new();
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.clone(), finished: Default::default(), refuse: HashSet::new() }));
    let before = h.calls(D_CHUNKS);
    let res = h.api.download_batch(request(&[&photos]), &dest).await.unwrap();
    assert_eq!(res.files_failed, 0, "{res:?}");
    assert!(h.calls(D_CHUNKS) > before, "a fresh URL was asked for");
    assert_eq!(read_tree(&out.0)["Photos/a.jpg"], Some(bytes(1, 5000)));
}

#[tokio::test]
async fn tickets_about_to_lapse_are_renewed_before_use() {
    let h = Harness::new().await;
    let photos = seed(&h).await;
    h.drive.lock().unwrap().ticket_secs = 60; // inside the renewal margin
    let out = Scratch::new();
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.clone(), finished: Default::default(), refuse: HashSet::new() }));
    let res = h.api.download_batch(request(&[&photos]), &dest).await.unwrap();
    assert_eq!(res.files_failed, 0);
    assert!(h.calls(D_REFRESH) >= 1, "the tickets must have been renewed");
}

#[tokio::test]
async fn in_a_tree_one_file_failing_leaves_the_rest_but_in_a_zip_the_download_fails() {
    let h = Harness::new().await;
    let photos = seed(&h).await;
    // The chunk of c.jpg goes missing from storage.
    let c = {
        let mut d = h.drive.lock().unwrap();
        let hash = d.files.iter().find(|f| f.path == "Photos/Trip/Deep/c.jpg").unwrap().chunks[0].clone();
        d.chunks.remove(&hash);
        hash
    };
    let _ = c;

    let out = Scratch::new();
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.clone(), finished: Default::default(), refuse: HashSet::new() }));
    let res = h.api.download_batch(request(&[&photos]), &dest).await.unwrap();
    assert_eq!((res.files_downloaded, res.files_failed), (3, 1), "{res:?}");
    assert_eq!(res.failures[0].path, "Photos/Trip/Deep/c.jpg");
    assert_eq!(read_tree(&out.0)["Photos/a.jpg"], Some(bytes(1, 5000)));

    let zip_path = out.0.join("x.zip");
    let fd = std::fs::File::create(zip_path).unwrap().into_raw_fd();
    let err = h.api.download_batch(request(&[&photos]), &DownloadDestination::zip(fd)).await.unwrap_err();
    assert!(matches!(err, PlatriumError::ApiError(_)), "{err:?}");
}

#[tokio::test]
async fn a_platform_that_cannot_open_a_file_fails_only_that_file() {
    let h = Harness::new().await;
    let photos = seed(&h).await;
    let out = Scratch::new();
    let dest = DownloadDestination::tree(Box::new(DirSink {
        root: out.0.clone(),
        finished: Default::default(),
        refuse: ["Photos/a.jpg".to_string()].into_iter().collect(),
    }));
    let res = h.api.download_batch(request(&[&photos]), &dest).await.unwrap();
    assert_eq!((res.files_downloaded, res.files_failed), (3, 1), "{res:?}");
}

#[tokio::test]
async fn one_file_streams_by_range_and_reuses_what_it_was_given() {
    let h = Harness::new().await;
    let batch = h.batch();
    let data = bytes(5, 3 * CHUNK_SIZE_BYTES as usize + 99);
    h.add(&batch, "movie.bin", &data);
    let up = h.upload(&batch).await;
    let id = up.outcomes[0].file_id.clone().unwrap();

    let session = h.api.create_download_session(id, None).await.unwrap();
    assert_eq!(session.file_size(), data.len() as u64);
    assert_eq!(h.calls(D_CHUNKS), 0, "opening a file asks for no chunk URLs");

    let out = Scratch::new();
    let read = |start: u64, end: u64| {
        let p = out.0.join(format!("r{start}"));
        let fd = std::fs::File::create(&p).unwrap().into_raw_fd();
        (p, DownloadDestination::new(fd), start, end)
    };
    let (p1, d1, s1, e1) = read(10, 19);
    session.stream_range_to(&d1, s1, e1).await.unwrap();
    assert_eq!(h.calls(D_CHUNKS), 1);
    {
        let d = h.drive.lock().unwrap();
        assert_eq!(d.gets.last().unwrap().1.as_deref(), Some("bytes=10-19"), "only the wanted bytes are fetched");
    }
    let got = std::fs::read(p1).unwrap();
    assert_eq!(&got[10..20], &data[10..20]);

    // The same chunk again needs no new URL; a different one does, once.
    let (_, d2, s2, e2) = read(100, 199);
    session.stream_range_to(&d2, s2, e2).await.unwrap();
    assert_eq!(h.calls(D_CHUNKS), 1);
    let (p3, d3, s3, e3) = read(2 * CHUNK_SIZE_BYTES, 2 * CHUNK_SIZE_BYTES + 50);
    session.stream_range_to(&d3, s3, e3).await.unwrap();
    assert_eq!(h.calls(D_CHUNKS), 2);
    assert_eq!(&std::fs::read(p3).unwrap()[2 * CHUNK_SIZE_BYTES as usize..][..51], &data[2 * CHUNK_SIZE_BYTES as usize..][..51]);

    // Streaming the whole file works too.
    let p4 = out.0.join("whole");
    let fd = std::fs::File::create(&p4).unwrap().into_raw_fd();
    session.stream_to(&DownloadDestination::new(fd)).await.unwrap();
    assert_eq!(std::fs::read(p4).unwrap(), data);
    assert!(session.stream_range_to(&DownloadDestination::zip(0), 0, 1).await.is_err(), "a zip destination is for batches");
}

#[tokio::test]
async fn a_chunk_with_no_url_is_an_error_not_a_hole() {
    let h = Harness::new().await;
    let batch = h.batch();
    h.add(&batch, "a.bin", &bytes(1, 100));
    h.add(&batch, "b.bin", &bytes(2, 100));
    h.upload(&batch).await;
    let (id, hash) = {
        let d = h.drive.lock().unwrap();
        let f = d.files.iter().find(|f| f.path == "a.bin").unwrap();
        (f.id.clone(), f.chunks[0].clone())
    };
    h.drive.lock().unwrap().chunks.remove(&hash); // storage does not hold it, so the server gives no URL

    // One file: a clear error, and nothing half-written is presented as a success.
    let session = h.api.create_download_session(id.clone(), None).await.unwrap();
    let out = Scratch::new();
    let fd = std::fs::File::create(out.0.join("a")).unwrap().into_raw_fd();
    let err = session.stream_to(&DownloadDestination::new(fd)).await.unwrap_err();
    assert!(matches!(err, PlatriumError::ApiError(ref m) if m.contains("not available")), "{err:?}");

    // A tree: that file fails, the other does not.
    let root = h.drive.lock().unwrap().files.iter().find(|f| f.path == "b.bin").unwrap().id.clone();
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.join("t"), finished: Default::default(), refuse: HashSet::new() }));
    let res = h.api.download_batch(request(&[&id, &root]), &dest).await.unwrap();
    assert_eq!((res.files_downloaded, res.files_failed), (1, 1), "{res:?}");
    assert!(res.failures[0].message.contains("not available"), "{res:?}");
}

// Right after an upload, storage may not have confirmed all chunks yet.
#[tokio::test(start_paused = true)]
async fn a_download_waits_for_chunks_that_are_processing() {
    let h = Harness::new().await;
    let batch = h.batch();
    h.add(&batch, "a.bin", &bytes(1, 100));
    h.add(&batch, "b.bin", &bytes(2, 100));
    h.upload(&batch).await;
    let (a, b, hash) = {
        let d = h.drive.lock().unwrap();
        let id = |p: &str| d.files.iter().find(|f| f.path == p).unwrap().clone();
        (id("a.bin").id, id("b.bin").id, id("a.bin").chunks[0].clone())
    };
    let processing = |times| h.drive.lock().unwrap().processing.insert(hash.clone(), times);
    let out = Scratch::new();
    let one = |name: &str| DownloadDestination::new(std::fs::File::create(out.0.join(name)).unwrap().into_raw_fd());

    processing(3);
    let session = h.api.create_download_session(a.clone(), None).await.unwrap();
    session.stream_to(&one("a")).await.unwrap();
    assert_eq!(std::fs::read(out.0.join("a")).unwrap(), bytes(1, 100));

    processing(3);
    h.api.download_batch(request(&[&a, &b]), &DownloadDestination::zip(std::fs::File::create(out.0.join("zip")).unwrap().into_raw_fd())).await.unwrap();

    // It gives up at some point, and says why.
    processing(u32::MAX);
    let session = h.api.create_download_session(a.clone(), None).await.unwrap();
    let err = session.stream_to(&one("a2")).await.unwrap_err();
    assert!(matches!(err, PlatriumError::Processing(_)), "{err:?}");
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.join("t"), finished: Default::default(), refuse: HashSet::new() }));
    let res = h.api.download_batch(request(&[&a, &b]), &dest).await.unwrap();
    assert_eq!((res.files_downloaded, res.files_failed), (1, 1), "{res:?}");
    assert!(res.failures[0].message.contains("still being processed"), "{res:?}");
}

// Names are not unique, so two files can share a name; a folder being written holds one thing per path.
#[tokio::test]
async fn files_with_the_same_name_download_under_distinct_names() {
    let h = Harness::new().await;
    for seed in [1u64, 2] {
        let batch = h.batch();
        h.add(&batch, "same.txt", &bytes(seed, 50));
        h.upload(&batch).await;
    }
    let ids: Vec<String> = h.drive.lock().unwrap().files.iter().map(|f| f.id.clone()).collect();
    assert_eq!(ids.len(), 2);

    let out = Scratch::new();
    let dest = DownloadDestination::tree(Box::new(DirSink { root: out.0.clone(), finished: Default::default(), refuse: HashSet::new() }));
    let res = h.api.download_batch(request(&[&ids[0], &ids[1]]), &dest).await.unwrap();
    assert_eq!((res.files_downloaded, res.files_failed), (2, 0), "{res:?}");
    let tree = read_tree(&out.0);
    assert_eq!(tree["same.txt"], Some(bytes(1, 50)));
    assert_eq!(tree["same (1).txt"], Some(bytes(2, 50)));
}

// The type comes from the file's first bytes, never from its name.
#[tokio::test]
async fn the_type_is_found_in_the_content_and_reported_at_commit() {
    let h = Harness::new().await;
    let batch = h.batch();
    let mut png = vec![0x89, b'P', b'N', b'G', 0x0D, 0x0A, 0x1A, 0x0A];
    png.extend(bytes(1, 64));
    h.add(&batch, "picture.txt", &png); // the name lies
    h.add(&batch, "notes.png", b"just some text"); // so does this one
    h.add(&batch, "empty.pdf", &[]);
    h.upload(&batch).await;
    let d = h.drive.lock().unwrap();
    let mime = |path: &str| d.files.iter().find(|f| f.path == path).unwrap().mime.clone();
    assert_eq!(mime("picture.txt"), "image/png");
    assert_eq!(mime("notes.png"), "application/octet-stream");
    assert_eq!(mime("empty.pdf"), "", "nothing to look at, so nothing is claimed and the server defaults it");
}

// A player asks for "from here to the end" and reads as it plays. Streaming must not fetch
// the whole range ahead of the reader: a stalled or cancelled read would pull in the file
// (in a browser, into memory) and fight the player's next seek for bandwidth.
#[tokio::test]
async fn streaming_to_the_end_of_a_file_only_looks_a_few_chunks_ahead() {
    let h = Harness::new().await;
    let batch = h.batch();
    let chunks = 14usize;
    h.add(&batch, "long.bin", &bytes(8, chunks * CHUNK_SIZE_BYTES as usize));
    let up = h.upload(&batch).await;
    let id = up.outcomes[0].file_id.clone().unwrap();
    let session = h.api.create_download_session(id, None).await.unwrap();

    // A destination that refuses writes stands in for a reader that went away.
    let out = Scratch::new();
    let readonly = std::fs::File::create(out.0.join("ro")).unwrap();
    drop(readonly);
    let fd = std::fs::File::open(out.0.join("ro")).unwrap().into_raw_fd();
    let err = session.stream_range_to(&DownloadDestination::new(fd), 0, session.file_size() - 1).await;
    assert!(err.is_err(), "the failed write must stop the download");

    let fetched = h.drive.lock().unwrap().gets.len();
    assert!(fetched <= Limits::default().download_window + 1, "{fetched} of {chunks} chunks were fetched after the reader left");
}

#[tokio::test]
async fn pieces_are_read_into_memory_without_being_a_transfer() {
    let h = Harness::new().await;
    let data = bytes(9, 9 * 1024 * 1024 + 17); // three chunks
    let batch = h.batch();
    h.add(&batch, "clip.mp4", &data);
    let id = h.upload(&batch).await.outcomes[0].file_id.clone().unwrap();
    let events = collect_events(&h.api);
    let session = h.api.create_download_session(id, None).await.unwrap();

    let across = 4 * 1024 * 1024 - 5;
    assert_eq!(session.read_range(across, across + 9).await.unwrap(), data[across as usize..across as usize + 10]);
    let last = data.len() as u64 - 3;
    assert_eq!(session.read_range(last, u64::MAX).await.unwrap(), data[last as usize..]);
    assert!(matches!(session.read_range(data.len() as u64, u64::MAX).await, Err(PlatriumError::BadRequest(_))));
    assert!(events.lock().unwrap().is_empty());
}

#[tokio::test]
async fn the_caller_can_name_a_transfer_and_stop_listening() {
    struct Ids(Arc<Mutex<Vec<String>>>);
    impl super::TransferEventListener for Ids {
        fn on_event(&self, event: NetTransferEvent) {
            self.0.lock().unwrap().push(event.transfer_id);
        }
    }
    let h = Harness::new().await;
    let seen = Arc::new(Mutex::new(Vec::new()));
    let subscription = h.api.on_transfer_event(Box::new(Ids(seen.clone())));
    let upload = |name: &'static str| {
        let batch = h.batch();
        h.add(&batch, name, b"hello");
        let api = h.api.clone();
        async move {
            let options = UploadOptions { transfer_id: Some(name.into()), ..Default::default() };
            api.upload_batch("ROOT".into(), &batch, options).await.unwrap()
        }
    };
    upload("one").await;
    // The listener runs on its own thread.
    for _ in 0..200 {
        if !seen.lock().unwrap().is_empty() { break; }
        tokio::time::sleep(std::time::Duration::from_millis(5)).await;
    }
    subscription.cancel();
    tokio::time::sleep(std::time::Duration::from_millis(50)).await;
    upload("two").await;
    tokio::time::sleep(std::time::Duration::from_millis(50)).await;
    let seen = seen.lock().unwrap();
    assert!(!seen.is_empty() && seen.iter().all(|id| id == "one"), "{seen:?}");
}

// ---------------------------------------------------------------------------
// Streams, for Rust programs
// ---------------------------------------------------------------------------

const MIB: usize = 1024 * 1024;

/// `data` as a body that arrives in pieces of `piece` bytes.
fn body(data: &[u8], piece: usize) -> impl futures::Stream<Item = Result<bytes::Bytes, String>> + Send + 'static {
    let pieces: Vec<_> = data.chunks(piece).map(|p| Ok(bytes::Bytes::copy_from_slice(p))).collect();
    futures::stream::iter(pieces)
}

/// Downloads bytes `from..=to` of a file through a stream.
async fn streamed(api: &super::Api, file_id: &str, from: u64, to: u64) -> Vec<u8> {
    use futures::StreamExt;
    let session = api.create_download_session(file_id.to_string(), None).await.unwrap();
    let (destination, stream) = DownloadDestination::stream();
    let download = async move { session.stream_range_to(&destination, from, to).await };
    let (result, pieces) = tokio::join!(download, stream.collect::<Vec<_>>());
    result.unwrap();
    pieces.concat()
}

async fn wait_until(what: &str, done: impl Fn() -> bool) {
    for _ in 0..500 {
        if done() {
            return;
        }
        tokio::time::sleep(std::time::Duration::from_millis(10)).await;
    }
    panic!("{what}");
}

#[tokio::test]
async fn a_stream_uploads_and_downloads_like_a_file() {
    let h = Harness::new().await;
    let chunk = CHUNK_SIZE_BYTES as usize;
    for (i, len) in [0, 1, chunk, chunk + 1, 3 * chunk + 77].into_iter().enumerate() {
        let data = bytes(i as u64 + 1, len);
        let name = format!("{i}.bin");
        let source = UploadSource::from_stream(name.clone(), len as u64, body(&data, 700_001));
        let up = h.api.upload("ROOT".into(), &source, None).await.unwrap();
        assert!(h.drive.lock().unwrap().content(&name).unwrap() == data, "{len} bytes changed on their way");
        if len > 0 {
            assert!(streamed(&h.api, &up.file_id, 0, len as u64 - 1).await == data);
        }
        if len > chunk + 1 {
            let (from, to) = (chunk - 5, 2 * chunk + 9);
            assert!(streamed(&h.api, &up.file_id, from as u64, to as u64).await == data[from..=to]);
        }
    }
    // Only two chunks of the last one were in memory at a time, so it took two windows.
    assert_eq!(h.calls(CHUNKS), 1 + 1 + 1 + 2);
}

#[tokio::test]
async fn a_stream_of_another_length_saves_nothing() {
    let h = Harness::new().await;
    let data = bytes(1, 5 * MIB);
    let cases: Vec<(u64, UploadSource)> = [(5 * MIB + 1, 5 * MIB), (5 * MIB - 1, 5 * MIB), (4 * MIB, 5 * MIB), (0, 1)]
        .into_iter()
        .map(|(said, sent)| (said as u64, UploadSource::from_stream("a".into(), said as u64, body(&data[..sent], MIB))))
        .collect();
    for (said, source) in &cases {
        assert!(h.api.upload("ROOT".into(), source, None).await.is_err(), "{said} bytes were announced");
    }
    let broken = futures::stream::iter([Ok(bytes::Bytes::from_static(b"abc")), Err("the client left")]);
    let err = h.api.upload("ROOT".into(), &UploadSource::from_stream("a".into(), 6, broken), None).await.unwrap_err();
    assert!(err.to_string().contains("the client left"), "{err}");
    assert_eq!((h.calls(COMMIT), h.drive.lock().unwrap().files.len()), (0, 0));
}

#[tokio::test]
async fn a_zip_can_be_written_to_a_stream() {
    use futures::StreamExt;
    let h = Harness::new().await;
    let batch = h.batch();
    h.add(&batch, "Trip/a.bin", &bytes(1, 5 * MIB));
    h.add(&batch, "Trip/b.txt", b"hello");
    let folder = h.upload(&batch).await.folders[0].folder_id.clone();

    let (file, mut content) = crate::xplat::file::XPlatFile::new_write_stream();
    let destination = DownloadDestination { kind: super::download::DestKind::Zip(file) };
    let request = DownloadRequest { items: vec![DownloadItem { id: folder, version_id: None }], label: None, transfer_id: None };
    let api = h.api.clone();
    let download = async move { api.download_batch(request, &destination).await };
    let read = futures::stream::poll_fn(move |cx| content.poll_recv(cx)).collect::<Vec<_>>();
    let (result, pieces) = tokio::join!(download, read);
    assert_eq!(result.unwrap().files_downloaded, 2);
    let mut archive = zip::ZipArchive::new(std::io::Cursor::new(pieces.concat())).unwrap();
    let mut out = Vec::new();
    archive.by_name("Trip/a.bin").unwrap().read_to_end(&mut out).unwrap();
    assert!(out == bytes(1, 5 * MIB));
}

#[tokio::test]
async fn a_reader_that_stops_keeps_nobody_waiting() {
    let mut h = Harness::new().await;
    let data = bytes(1, 6 * CHUNK_SIZE_BYTES as usize);
    let id = h.api.upload("ROOT".into(), &UploadSource::from_stream("a".into(), data.len() as u64, body(&data, MIB)), None).await.unwrap().file_id;

    let base = h.drive.lock().unwrap().base.clone();
    h.api = testutil::api_with(base, Limits { transfers: 1, download_window: 3, ..Default::default() });
    let mut stopped = Vec::new();
    for _ in 0..4 {
        let session = h.api.create_download_session(id.clone(), None).await.unwrap();
        let (destination, stream) = DownloadDestination::stream();
        let task = tokio::spawn(async move { session.stream_to(&destination).await });
        stopped.push((stream, task));
    }
    // Each has its three chunks and waits. The only slot is free for others.
    wait_until("the slot was not given back", || h.drive.lock().unwrap().gets.len() == 12).await;
    let rest = tokio::time::timeout(std::time::Duration::from_secs(10), streamed(&h.api, &id, 0, data.len() as u64 - 1));
    assert!(rest.await.expect("blocked by the others") == data);
    assert_eq!(h.drive.lock().unwrap().gets.len(), 12 + 6, "a stopped reader got more than its window");

    // When the readers leave, the downloads end.
    for (stream, task) in stopped {
        drop(stream);
        assert!(task.await.unwrap().is_err());
    }
    assert_eq!((h.api.0.transfer_manager.running(), h.api.0.transfer_manager.free_slots()), (0, 1));
}

#[tokio::test]
async fn a_slow_sender_keeps_nobody_waiting() {
    let mut h = Harness::new().await;
    let base = h.drive.lock().unwrap().base.clone();
    h.api = testutil::api_with(base, Limits { transfers: 1, hashes: 1, ..Default::default() });
    use futures::StreamExt;
    let never_ends = body(&bytes(1, MIB), MIB).chain(futures::stream::pending());
    let api = h.api.clone();
    let slow = tokio::spawn(async move { api.upload("ROOT".into(), &UploadSource::from_stream("slow".into(), 2 * MIB as u64, never_ends), None).await });
    wait_until("the upload did not start", || h.calls(INIT) == 1).await;

    let data = bytes(2, 5 * MIB);
    let quick = UploadSource::from_stream("quick".into(), data.len() as u64, body(&data, MIB));
    let upload = h.api.upload("ROOT".into(), &quick, None);
    tokio::time::timeout(std::time::Duration::from_secs(10), upload).await.expect("blocked by the other").unwrap();

    // Dropping an upload half way leaves nothing behind.
    slow.abort();
    assert!(slow.await.unwrap_err().is_cancelled());
    assert_eq!((h.api.0.transfer_manager.running(), h.drive.lock().unwrap().files.len()), (0, 1));
}

#[tokio::test]
async fn a_dropped_transfer_counts_as_cancelled() {
    use crate::net::manager::NetworkTransferManager;
    use crate::net::transfers::{TransferDirection, TransferMetadata};
    let manager = Arc::new(NetworkTransferManager::new(Limits::default()));
    let mut events = manager.subscribe_events();
    let start = || manager.init_transfer("t", TransferDirection::Download, 1, TransferMetadata::FileDownloadEvent { file_id: "f".into() });

    let first = start();
    // The same file is read again before the first read is over, as a player does when it seeks.
    let second = start();
    drop(first);
    assert_eq!((manager.running(), second.cancel.is_cancelled()), (1, false));
    let token = second.cancel.clone();
    drop(second);
    assert_eq!((manager.running(), token.is_cancelled()), (0, true));

    // One that completed is only reported once.
    let third = start();
    manager.complete_transfer("t");
    drop(third);
    let mut seen = Vec::new();
    while let Ok(e) = events.try_recv() {
        seen.push(format!("{:?}", e.status));
    }
    assert_eq!(seen, ["Preparing", "Preparing", "Cancelled", "Preparing", "Completed"]);
}

#[tokio::test]
async fn tokens_go_to_the_api_and_never_to_storage() {
    let h = Harness::new().await;
    let base = h.drive.lock().unwrap().base.clone();
    let shared = crate::client::PlatriumClient::with_limits(&base, Limits::default()).unwrap();
    let data = bytes(1, 100);
    for who in ["one", "two"] {
        let api = shared.for_token(who, None).unwrap().files();
        h.drive.lock().unwrap().credentials.clear();
        h.drive.lock().unwrap().chunks.clear();
        let source = UploadSource::from_stream("a".into(), 100, body(&data, 100));
        let id = api.upload("ROOT".into(), &source, None).await.unwrap().file_id;
        streamed(&api, &id, 0, 99).await;

        let requests = h.drive.lock().unwrap().credentials.clone();
        let (chunks, calls): (Vec<_>, Vec<_>) = requests.into_iter().partition(|(route, _)| route.contains(" /up/") || route.contains(" /dl/"));
        assert_eq!((chunks.len(), calls.len()), (2, 5));
        assert!(chunks.iter().all(|(_, auth)| auth.is_none()), "{chunks:?}");
        assert!(calls.iter().all(|(_, auth)| *auth == Some(format!("Bearer {who}"))), "{calls:?}");
    }
    assert!(shared.for_token("two\nlines", None).is_err());
}
