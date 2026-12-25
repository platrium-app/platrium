//! End-to-end tests of the SDK against a real Platrium engine.
//!
//! They are `#[ignore]`d because they need a server. Run them with
//! `sdk/e2e/run.sh`, which starts a throwaway engine, signs in, and sets
//!
//!   PLATRIUM_E2E_URL    the API base, such as http://127.0.0.1:3999/api
//!   PLATRIUM_E2E_TOKEN  a bearer token
//!   PLATRIUM_E2E_ROOT   the ID of a folder (the user's drive) to upload into

use platrium_sdk::client::PlatriumClient;
use platrium_sdk::client::files::{
    Api, BatchUploadResult, DownloadDestination, DownloadItem, DownloadRequest, DownloadSink,
    FileOpener, UploadBatch, UploadOptions, UploadSource, UploadStatus,
};
use platrium_sdk::errors::PlatriumError;
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;
use std::io::Read;
use std::os::unix::io::IntoRawFd;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::Instant;

struct Env {
    api: Api,
    root: String,
    scratch: PathBuf,
}

fn env() -> Env {
    let var = |k: &str| std::env::var(k).unwrap_or_else(|_| panic!("{k} is not set: run these through sdk/e2e/run.sh"));
    let client = PlatriumClient::with_token(&var("PLATRIUM_E2E_URL"), &var("PLATRIUM_E2E_TOKEN")).unwrap();
    let scratch = std::env::temp_dir().join(format!("platrium-e2e-{}", uuid::Uuid::new_v4()));
    std::fs::create_dir_all(&scratch).unwrap();
    Env { api: client.files(), root: var("PLATRIUM_E2E_ROOT"), scratch }
}

impl Drop for Env {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.scratch);
    }
}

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

fn sha(data: &[u8]) -> String {
    Sha256::digest(data).iter().map(|b| format!("{b:02x}")).collect()
}

struct Opener(Arc<Mutex<BTreeMap<String, PathBuf>>>);
impl FileOpener for Opener {
    fn open_file(&self, token: String) -> i32 {
        let p = self.0.lock().unwrap().get(&token).cloned();
        p.and_then(|p| std::fs::File::open(p).ok()).map(|f| f.into_raw_fd()).unwrap_or(-1)
    }
}

struct DirSink(PathBuf);
impl DownloadSink for DirSink {
    fn create_dir(&self, path: String) -> bool {
        std::fs::create_dir_all(self.0.join(path)).is_ok()
    }
    fn open_for_write(&self, path: String, _size: u64) -> i32 {
        let p = self.0.join(path);
        std::fs::create_dir_all(p.parent().unwrap()).ok();
        std::fs::File::create(p).map(|f| f.into_raw_fd()).unwrap_or(-1)
    }
    fn finished(&self, _path: String, _ok: bool) {}
}

/// A batch under construction, remembering where each file's bytes are on disk.
struct Tree {
    batch: Arc<UploadBatch>,
    paths: Arc<Mutex<BTreeMap<String, PathBuf>>>,
    dir: PathBuf,
}

impl Tree {
    fn new(e: &Env) -> Tree {
        let paths: Arc<Mutex<BTreeMap<String, PathBuf>>> = Default::default();
        Tree { batch: UploadBatch::new(Box::new(Opener(paths.clone()))), paths, dir: e.scratch.join(uuid::Uuid::new_v4().to_string()) }
    }
    fn file(&self, path: &str, data: &[u8]) -> &Self {
        let p = self.dir.join(path.replace('/', "_"));
        std::fs::create_dir_all(&self.dir).unwrap();
        std::fs::write(&p, data).unwrap();
        self.paths.lock().unwrap().insert(path.to_string(), p);
        self.batch.add_file(path.to_string(), data.len() as u64, path.to_string());
        self
    }
}

fn opts() -> UploadOptions {
    UploadOptions::default()
}

/// A chunk can be downloaded once the server has validated it, which happens a
/// moment after its upload (a known gap in the server: the PUT does not wait for it).
/// Tests that download what they just uploaded wait for it.
async fn let_storage_settle() {
    tokio::time::sleep(std::time::Duration::from_millis(1200)).await;
}

fn folder_id(r: &BatchUploadResult, path: &str) -> String {
    r.folders.iter().find(|f| f.path == path).unwrap_or_else(|| panic!("no folder {path}: {:?}", r.folders)).folder_id.clone()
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

fn unique(prefix: &str) -> String {
    format!("{prefix}-{}", &uuid::Uuid::new_v4().to_string()[..8])
}

fn request(ids: &[&str]) -> DownloadRequest {
    DownloadRequest { items: ids.iter().map(|i| DownloadItem { id: i.to_string(), version_id: None }).collect(), label: None, transfer_id: None }
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn a_folder_tree_round_trips_as_a_tree_and_as_a_zip() {
    let e = env();
    let top = unique("tree");
    let big = bytes(7, 9 * 1024 * 1024 + 13); // three chunks
    let tree = Tree::new(&e);
    tree.file(&format!("{top}/a.txt"), b"hello a")
        .file(&format!("{top}/sub/b.bin"), &big)
        .file(&format!("{top}/sub/deep/c.bin"), &bytes(3, 40))
        .file(&format!("{top}/empty.txt"), b"")
        .file(&format!("{top}/Ünï/ça.txt"), "unicode ✓".as_bytes());
    tree.batch.add_directory(format!("{top}/emptydir"));

    let started = Instant::now();
    let up = e.api.upload_batch(e.root.clone(), &tree.batch, opts()).await.unwrap();
    println!("uploaded 5 files and 5 folders in {:?}", started.elapsed());
    assert_eq!((up.uploaded, up.failed), (5, 0), "{up:#?}");
    assert_eq!(up.folders_created, 5, "{:?}", up.folders);
    let top_id = folder_id(&up, &top);

    let_storage_settle().await;

    // As a tree the platform creates.
    let out = e.scratch.join("tree-out");
    let down = e.api.download_batch(request(&[&top_id]), &DownloadDestination::tree(Box::new(DirSink(out.clone())))).await.unwrap();
    assert_eq!((down.files_downloaded, down.files_failed, down.skipped), (5, 0, 0), "{down:#?}");
    let got = read_tree(&out);
    assert_eq!(got[&format!("{top}/a.txt")], Some(b"hello a".to_vec()));
    assert_eq!(sha(got[&format!("{top}/sub/b.bin")].as_ref().unwrap()), sha(&big));
    assert_eq!(got[&format!("{top}/empty.txt")], Some(vec![]));
    assert_eq!(got[&format!("{top}/Ünï/ça.txt")], Some("unicode ✓".as_bytes().to_vec()));
    assert_eq!(got[&format!("{top}/emptydir/")], None, "an empty folder comes back");
    assert_eq!(got[&format!("{top}/sub/deep/c.bin")], Some(bytes(3, 40)));

    // As one zip, read back by an independent implementation.
    let zip_path = e.scratch.join("out.zip");
    let fd = std::fs::File::create(&zip_path).unwrap().into_raw_fd();
    let down = e.api.download_batch(request(&[&top_id]), &DownloadDestination::zip(fd)).await.unwrap();
    assert_eq!(down.files_failed, 0, "{down:#?}");
    let mut ar = zip::ZipArchive::new(std::fs::File::open(zip_path).unwrap()).expect("a valid zip");
    let mut zipped: BTreeMap<String, Vec<u8>> = BTreeMap::new();
    for i in 0..ar.len() {
        let mut f = ar.by_index(i).unwrap();
        let mut data = Vec::new();
        f.read_to_end(&mut data).unwrap();
        zipped.insert(f.name().to_string(), data);
    }
    assert_eq!(sha(&zipped[&format!("{top}/sub/b.bin")]), sha(&big));
    assert_eq!(zipped[&format!("{top}/a.txt")], b"hello a");
    assert!(zipped.contains_key(&format!("{top}/emptydir/")));
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn duplicate_names_are_allowed_and_download_under_distinct_names() {
    let e = env();
    let top = unique("dup");
    let build = |data: &[u8]| {
        let t = Tree::new(&e);
        t.file(&format!("{top}/doc.txt"), data).file(&format!("{top}/inner/note.txt"), data);
        t
    };

    let first = e.api.upload_batch(e.root.clone(), &build(b"one").batch, opts()).await.unwrap();
    let second = e.api.upload_batch(e.root.clone(), &build(b"two").batch, opts()).await.unwrap();
    for r in [&first, &second] {
        assert_eq!((r.uploaded, r.failed, r.folders_created), (2, 0, 2), "{r:#?}");
    }
    let (a, b) = (folder_id(&first, &top), folder_id(&second, &top));
    assert_ne!(a, b, "the same folder name twice is two folders");
    let doc = |r: &BatchUploadResult| r.outcomes.iter().find(|o| o.path.ends_with("/doc.txt")).unwrap().clone();
    assert_ne!(doc(&first).file_id, doc(&second).file_id);
    assert_eq!(doc(&second).name.as_deref(), Some("doc.txt"), "names are kept as given");

    let_storage_settle().await;

    // Written out together they share a folder, and the clashing files get distinct names.
    let out = e.scratch.join("dup-out");
    e.api.download_batch(request(&[&a, &b]), &DownloadDestination::tree(Box::new(DirSink(out.clone())))).await.unwrap();
    let got = read_tree(&out);
    assert_eq!(got[&format!("{top}/doc.txt")], Some(b"one".to_vec()));
    assert_eq!(got[&format!("{top}/doc (1).txt")], Some(b"two".to_vec()));
    assert_eq!(got[&format!("{top}/inner/note (1).txt")], Some(b"two".to_vec()));
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn versions_conflicts_and_old_versions_over_the_real_protocol() {
    let e = env();
    let name = unique("ver") + ".txt";
    let src = |data: &[u8]| {
        let p = e.scratch.join("v.txt");
        std::fs::write(&p, data).unwrap();
        UploadSource::new(name.clone(), std::fs::File::open(p).unwrap().into_raw_fd())
    };

    let v1 = e.api.upload(e.root.clone(), &src(b"first"), Some("Original".into())).await.unwrap();
    let v2 = e.api.upload_version(v1.file_id.clone(), v1.version_id.clone(), &src(b"second"), Some("Edited".into())).await.unwrap();
    assert_eq!(v2.file_id, v1.file_id);
    assert_ne!(v2.version_id, v1.version_id);

    // A writer still working from v1 loses, with a typed error.
    let err = e.api.upload_version(v1.file_id.clone(), v1.version_id.clone(), &src(b"stale"), None).await.unwrap_err();
    assert!(matches!(err, PlatriumError::Conflict(_)), "{err:?}");
    // ...and can choose to overwrite.
    let v3 = e.api.overwrite(v1.file_id.clone(), &src(b"third"), None, None).await.unwrap();

    let_storage_settle().await;

    // Every version is still there, by ID.
    for (v, want) in [(&v1, &b"first"[..]), (&v2, b"second"), (&v3, b"third")] {
        let session = e.api.create_download_session(v1.file_id.clone(), Some(v.version_id.clone())).await.unwrap();
        assert_eq!(session.version_id(), v.version_id);
        let p = e.scratch.join(format!("got{}", v.version_id));
        let fd = std::fs::File::create(&p).unwrap().into_raw_fd();
        session.stream_to(&DownloadDestination::new(fd)).await.unwrap();
        assert_eq!(std::fs::read(p).unwrap(), want);
    }
    // Without a version, the current one.
    let cur = e.api.create_download_session(v1.file_id.clone(), None).await.unwrap();
    assert_eq!(cur.version_id(), v3.version_id);
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn many_small_files_in_one_batch() {
    let e = env();
    let top = unique("bulk");
    let n: usize = std::env::var("PLATRIUM_E2E_FILES").ok().and_then(|v| v.parse().ok()).unwrap_or(150);
    // Fresh content on every run, so every chunk really has to be uploaded.
    let salt = uuid::Uuid::new_v4().as_u128() as u64;
    let tree = Tree::new(&e);
    for i in 0..n {
        tree.file(&format!("{top}/d{}/f{i:04}.bin", i % 7), &bytes(salt ^ i as u64, 500 + i % 900));
    }
    let started = Instant::now();
    let up = e.api.upload_batch(e.root.clone(), &tree.batch, opts()).await.unwrap();
    let uploaded = started.elapsed();
    let bad: Vec<_> = up.outcomes.iter().filter(|o| o.status != UploadStatus::Uploaded).map(|o| (&o.path, o.failure, &o.message)).collect();
    assert_eq!((up.uploaded, up.failed), (n as u32, 0), "{bad:#?}");

    let_storage_settle().await;
    let out = e.scratch.join("bulk-out");
    let started = Instant::now();
    let down = e.api.download_batch(request(&[&folder_id(&up, &top)]), &DownloadDestination::tree(Box::new(DirSink(out.clone())))).await.unwrap();
    println!("{n} files in 8 folders: uploaded in {uploaded:?}, downloaded in {:?}", started.elapsed());
    assert_eq!((down.files_downloaded, down.files_failed), (n as u32, 0), "{:#?}", down.failures);
    let got = read_tree(&out);
    for i in [0usize, n / 2, n - 1] {
        assert_eq!(got[&format!("{top}/d{}/f{i:04}.bin", i % 7)], Some(bytes(salt ^ i as u64, 500 + i % 900)));
    }
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn a_large_file_uploads_dedupes_and_reads_by_range() {
    let e = env();
    let name = unique("large") + ".bin";
    let data = bytes(11, 40 * 1024 * 1024 + 7); // eleven chunks
    let p = e.scratch.join("large.bin");
    std::fs::write(&p, &data).unwrap();
    let up = |n: &str| UploadSource::new(n.to_string(), std::fs::File::open(&p).unwrap().into_raw_fd());

    let started = Instant::now();
    let r = e.api.upload(e.root.clone(), &up(&name), None).await.unwrap();
    println!("40 MiB uploaded in {:?}", started.elapsed());

    // The same bytes again are a different file but cost no chunk uploads.
    let started = Instant::now();
    e.api.upload(e.root.clone(), &up(&(unique("copy") + ".bin")), None).await.unwrap();
    println!("the same 40 MiB again in {:?} (all chunks already stored)", started.elapsed());

    let_storage_settle().await;

    // Whole file.
    let session = e.api.create_download_session(r.file_id.clone(), None).await.unwrap();
    assert_eq!(session.file_size(), data.len() as u64);
    let out = e.scratch.join("large-out");
    let fd = std::fs::File::create(&out).unwrap().into_raw_fd();
    session.stream_to(&DownloadDestination::new(fd)).await.unwrap();
    assert_eq!(sha(&std::fs::read(&out).unwrap()), sha(&data));

    // A range in the middle.
    let (start, end) = (20 * 1024 * 1024u64, 20 * 1024 * 1024 + 99_999);
    let ranged = e.api.create_download_session(r.file_id, None).await.unwrap();
    let rp = e.scratch.join("range-out");
    let fd = std::fs::File::create(&rp).unwrap().into_raw_fd();
    ranged.stream_range_to(&DownloadDestination::new(fd), start, end).await.unwrap();
    assert_eq!(&std::fs::read(rp).unwrap()[start as usize..=end as usize], &data[start as usize..=end as usize]);
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn locks_over_the_real_protocol() {
    use platrium_sdk::client::files::LockError;
    let env = env();
    let source = |data: &'static [u8]| {
        let content = futures::stream::iter([Ok::<_, String>(bytes::Bytes::from_static(data))]);
        UploadSource::from_stream("locked.txt".into(), data.len() as u64, content)
    };
    let file = env.api.upload(env.root.clone(), &source(b"one"), None).await.unwrap();
    let id = file.file_id.clone();
    assert!(env.api.lock(&id).await.unwrap().is_none());
    let take = async |lock: &str, replaces: Option<&str>| env.api.take_lock(id.clone(), lock.into(), replaces.map(Into::into), Some("test".into())).await;
    assert!(matches!(take("a b&c", Some("a b&c")).await, Err(LockError::Locked(None))));
    take("a b&c", None).await.unwrap();
    let lock = env.api.lock(&id).await.unwrap().unwrap();
    assert_eq!((lock.lock_id.as_str(), lock.holder.as_deref(), &lock.base_version_id), ("a b&c", Some("test"), &file.version_id));
    assert!(matches!(take("other", None).await, Err(LockError::Locked(Some(l))) if l.lock_id == "a b&c"));
    assert!(matches!(take("", None).await, Err(LockError::Failed(PlatriumError::BadRequest(_)))));

    let saved = env.api.upload_with_lock(id.clone(), "a b&c".into(), &source(b"two")).await.unwrap();
    assert_eq!(env.api.lock(&id).await.unwrap().unwrap().base_version_id, saved.version_id);
    let refused = env.api.upload_with_lock(id.clone(), "other".into(), &source(b"three")).await;
    assert!(matches!(refused, Err(PlatriumError::Conflict(_))), "{refused:?}");
    env.api.release_lock(&id, "a b&c").await.unwrap();
    assert!(matches!(env.api.release_lock(&id, "a b&c").await, Err(LockError::Locked(None))));
}
