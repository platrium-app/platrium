//! A small in-process fake of the Platrium protocol, so the engines can be run
//! end to end (planning, presigning, PUTs, commits, listings, ranged GETs) and
//! their results and call counts checked, without the Go server.
//!
//! It is deliberately simple: tickets are not signed. Names are not unique, as on the real server.
//! It is faithful where the SDK's behavior depends on it: paging, presigned URLs
//! with expiry, receipts bound to a version and a chunk, and dedupe of chunks it
//! already holds. The real server is exercised by the end-to-end test.

use std::collections::{HashMap, HashSet};
use std::sync::{Arc, Mutex};

use platrium_restapi::apis::configuration::Configuration;
use sha2::{Digest, Sha256};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpListener;

use super::Api;
use crate::net::manager::{Limits, NetworkTransferManager};

pub struct Req {
    pub method: String,
    pub path: String,
    pub json: serde_json::Value,
    pub raw: Vec<u8>,
    pub range: Option<String>,
    pub authorization: Option<String>,
    pub checksum: Option<String>,
}

pub struct Resp {
    pub status: u16,
    pub headers: Vec<(String, String)>,
    pub body: Vec<u8>,
}

impl Resp {
    pub fn json(status: u16, body: impl AsRef<str>) -> Self {
        Resp {
            status,
            headers: vec![("content-type".into(), "application/json".into())],
            body: body.as_ref().as_bytes().to_vec(),
        }
    }
    pub fn empty(status: u16) -> Self {
        Resp { status, headers: vec![], body: vec![] }
    }
}

pub type Handler = dyn Fn(&Req) -> Resp + Send + Sync;

/// Serves `handler` on a free local port. Returns the base URL.
pub async fn serve(handler: Arc<Handler>) -> String {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    tokio::spawn(async move {
        loop {
            let Ok((mut sock, _)) = listener.accept().await else { return };
            let handler = handler.clone();
            tokio::spawn(async move {
                let mut buf = Vec::new();
                let mut chunk = vec![0u8; 64 * 1024];
                let (head_end, content_len) = loop {
                    let n = sock.read(&mut chunk).await.unwrap_or(0);
                    if n == 0 {
                        return;
                    }
                    buf.extend_from_slice(&chunk[..n]);
                    if let Some(i) = buf.windows(4).position(|w| w == b"\r\n\r\n") {
                        let head = String::from_utf8_lossy(&buf[..i]).to_lowercase();
                        let len = head
                            .lines()
                            .find_map(|l| l.strip_prefix("content-length:").map(|v| v.trim().parse().unwrap_or(0)))
                            .unwrap_or(0usize);
                        break (i + 4, len);
                    }
                };
                while buf.len() < head_end + content_len {
                    let n = sock.read(&mut chunk).await.unwrap_or(0);
                    if n == 0 {
                        break;
                    }
                    buf.extend_from_slice(&chunk[..n]);
                }
                let head = String::from_utf8_lossy(&buf[..head_end]).to_string();
                let mut first = head.lines().next().unwrap_or("").split_whitespace();
                let method = first.next().unwrap_or("").to_string();
                let target = first.next().unwrap_or("").to_string();
                let path = target.split('?').next().unwrap_or("").to_string();
                let header = |name: &str| {
                    head.lines().find_map(|l| l.split_once(':').filter(|(k, _)| k.eq_ignore_ascii_case(name)).map(|(_, v)| v.trim().to_string()))
                };
                let (range, authorization, checksum) = (header("range"), header("authorization"), header("x-checksum"));
                let raw = buf[head_end..].to_vec();
                let json = serde_json::from_slice(&raw).unwrap_or(serde_json::Value::Null);
                let resp = handler(&Req { method, path, json, raw, range, authorization, checksum });

                let reason = if resp.status < 300 { "OK" } else { "Error" };
                let mut out = format!("HTTP/1.1 {} {reason}\r\ncontent-length: {}\r\nconnection: close\r\n", resp.status, resp.body.len());
                for (k, v) in &resp.headers {
                    out.push_str(&format!("{k}: {v}\r\n"));
                }
                out.push_str("\r\n");
                let _ = sock.write_all(out.as_bytes()).await;
                let _ = sock.write_all(&resp.body).await;
            });
        }
    });
    base
}

/// An `Api` pointed at `base`.
pub fn api(base: String) -> Api {
    api_with(base, Limits::default())
}

pub fn api_with(base: String, limits: Limits) -> Api {
    let mut cfg = Configuration::new();
    cfg.base_path = base;
    Api::new(Arc::new(cfg), Arc::new(NetworkTransferManager::new(limits)), reqwest::Client::new())
}

// ---------------------------------------------------------------------------
// The fake drive
// ---------------------------------------------------------------------------

#[derive(Clone)]
pub struct StoredFile {
    pub id: String,
    pub path: String,
    pub size: u64,
    pub version_id: String,
    pub chunks: Vec<String>,
    /// The type the client reported at commit.
    pub mime: String,
}

#[derive(Default)]
pub struct Drive {
    /// Folder id -> its path ("" for the root).
    pub folders: HashMap<String, String>,
    pub files: Vec<StoredFile>,
    /// Chunks by hash.
    pub chunks: HashMap<String, Vec<u8>>,
    /// How many times each endpoint was called.
    pub calls: HashMap<String, usize>,
    /// PUTs that must fail.
    pub fail_puts: HashSet<String>,
    /// How many more times a chunk is said to be processing when it is asked for.
    pub processing: HashMap<String, u32>,
    /// Chunk URLs answered with this status the first time they are used.
    pub expire_once: HashMap<String, u16>,
    /// Entries per listing page (0 = honor `limit`).
    pub page: usize,
    /// How long, in seconds, tickets claim to live.
    pub ticket_secs: i64,
    pub puts: usize,
    /// Commits answer with a conflict.
    pub conflict_commits: bool,
    /// Every init request body, in order.
    pub inits: Vec<serde_json::Value>,
    pub gets: Vec<(String, Option<String>)>,
    /// The route and the credentials of every request, in order.
    pub credentials: Vec<(String, Option<String>)>,
    next: u64,
    pub base: String,
}

impl Drive {
    fn id(&mut self, prefix: &str) -> String {
        self.next += 1;
        format!("{prefix}{}", self.next)
    }
    pub fn calls(&self, name: &str) -> usize {
        self.calls.get(name).copied().unwrap_or(0)
    }
    /// The content of a committed file, joined from its chunks.
    pub fn content(&self, path: &str) -> Option<Vec<u8>> {
        let f = self.files.iter().rev().find(|f| f.path == path)?;
        Some(f.chunks.iter().flat_map(|h| self.chunks[h].clone()).collect())
    }
    pub fn paths(&self) -> Vec<String> {
        let mut p: Vec<String> = self.files.iter().map(|f| f.path.clone()).collect();
        p.sort();
        p
    }
}

pub type Shared = Arc<Mutex<Drive>>;

fn field<'a>(v: &'a serde_json::Value, k: &str) -> Option<&'a str> {
    v.get(k).and_then(|x| x.as_str())
}

/// Starts a fake drive with a root folder called "ROOT".
pub async fn drive() -> (Shared, String) {
    let shared: Shared = Arc::new(Mutex::new(Drive { page: 0, ticket_secs: 1800, ..Default::default() }));
    shared.lock().unwrap().folders.insert("ROOT".into(), String::new());
    let state = shared.clone();
    let base = serve(Arc::new(move |req: &Req| handle(&state, req))).await;
    shared.lock().unwrap().base = base.clone();
    (shared, base)
}

fn handle(state: &Shared, req: &Req) -> Resp {
    let mut d = state.lock().unwrap();
    let route = format!("{} {}", req.method, req.path);
    *d.calls.entry(route.clone()).or_default() += 1;
    d.credentials.push((route.clone(), req.authorization.clone()));
    let now = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_secs() as i64;

    match route.as_str() {
        "POST /files/uploadsession/init" => {
            d.inits.push(req.json.clone());
            let mut out = Vec::new();
            let mut by_ref: HashMap<String, String> = HashMap::new(); // ref -> folder id
            for e in req.json["entries"].as_array().cloned().unwrap_or_default() {
                let r = field(&e, "ref").unwrap_or("").to_string();
                let name = field(&e, "name").unwrap_or("").to_string();
                if let Some(file_id) = field(&e, "file_id") {
                    // An explicit new version of an existing file.
                    let Some(existing) = d.files.iter().rev().find(|f| f.id == file_id).cloned() else {
                        out.push(serde_json::json!({"ref": r, "kind": "file", "status": "error", "error_code": "not_found", "error": "no such file"}));
                        continue;
                    };
                    let vid = d.id("ver");
                    let size = e["file_size"].as_i64().unwrap_or(0);
                    let ticket = format!("U|{r}|{file_id}|{vid}|{size}|{}", existing.path);
                    out.push(serde_json::json!({
                        "ref": r, "kind": "file", "status": "ok", "id": file_id, "action": "new_version",
                        "name": existing.path, "version_id": vid, "ticket": ticket
                    }));
                    continue;
                }
                let parent_id = match (field(&e, "parent_id"), field(&e, "parent_ref")) {
                    (Some(id), _) => id.to_string(),
                    (_, Some(pr)) => by_ref.get(pr).cloned().unwrap_or_default(),
                    _ => String::new(),
                };
                let Some(parent_path) = d.folders.get(&parent_id).cloned() else {
                    out.push(serde_json::json!({"ref": r, "kind": e["kind"], "status": "error", "error_code": "not_found", "error": "no such parent"}));
                    continue;
                };
                let path = if parent_path.is_empty() { name.clone() } else { format!("{parent_path}/{name}") };
                if field(&e, "kind") == Some("folder") {
                    let id = d.id("fld");
                    d.folders.insert(id.clone(), path);
                    by_ref.insert(r.clone(), id.clone());
                    out.push(serde_json::json!({"ref": r, "kind": "folder", "status": "ok", "id": id, "name": name}));
                } else {
                    let (fid, vid) = (d.id("file"), d.id("ver"));
                    let size = e["file_size"].as_i64().unwrap_or(0);
                    let ticket = format!("U|{r}|{fid}|{vid}|{size}|{path}");
                    out.push(serde_json::json!({
                        "ref": r, "kind": "file", "status": "ok", "id": fid, "action": "create",
                        "name": name, "version_id": vid, "ticket": ticket
                    }));
                }
            }
            Resp::json(200, serde_json::json!({"entries": out}).to_string())
        }

        "POST /files/uploadsession/chunks" => {
            let base = d.base.clone();
            let mut urls = serde_json::Map::new();
            let mut items = Vec::new();
            for it in req.json["items"].as_array().cloned().unwrap_or_default() {
                let t: Vec<&str> = field(&it, "ticket").unwrap_or("").split('|').collect();
                let version = t.get(3).copied().unwrap_or("");
                let hashes: Vec<String> = it["hashes"].as_array().unwrap().iter().map(|h| h.as_str().unwrap().to_string()).collect();
                let eof = it["contains_eof_chunk"].as_bool().unwrap_or(false);
                let mut receipts = serde_json::Map::new();
                for (k, h) in hashes.iter().enumerate() {
                    let last = eof && k == hashes.len() - 1;
                    receipts.insert(h.clone(), format!("R|{version}|{h}|{last}").into());
                    if !d.chunks.contains_key(h) {
                        urls.insert(h.clone(), serde_json::json!({"url": format!("{base}/up/{h}"), "headers": {"x-checksum": h}}));
                    }
                }
                items.push(serde_json::json!({"receipts": receipts}));
            }
            Resp::json(200, serde_json::json!({"uploads": urls, "items": items}).to_string())
        }

        "POST /files/uploadsession/commit" => {
            let mut results = Vec::new();
            for f in req.json["files"].as_array().cloned().unwrap_or_default() {
                let t: Vec<String> = field(&f, "ticket").unwrap_or("").split('|').map(String::from).collect();
                let (r, fid, vid, path) = (t[1].clone(), t[2].clone(), t[3].clone(), t[5].clone());
                let size: u64 = t[4].parse().unwrap_or(0);
                let chunks = f["chunks"].as_array().cloned().unwrap_or_default();
                let mut hashes = Vec::new();
                let mut bad = None;
                for (k, c) in chunks.iter().enumerate() {
                    let h = field(c, "hash").unwrap_or("").to_string();
                    let last = k == chunks.len() - 1;
                    if field(c, "receipt") != Some(&format!("R|{vid}|{h}|{last}")) {
                        bad = Some(format!("bad receipt for chunk {k}"));
                    }
                    if !d.chunks.contains_key(&h) {
                        bad = Some(format!("chunk {h} was never uploaded"));
                    }
                    hashes.push(h);
                }
                if d.conflict_commits {
                    results.push(serde_json::json!({"ref": r, "ok": false, "error_code": "conflict", "error": "the file changed since version v1"}));
                    continue;
                }
                if let Some(msg) = bad {
                    results.push(serde_json::json!({"ref": r, "ok": false, "error_code": "invalid", "error": msg}));
                    continue;
                }
                let mime = field(&f, "mime_type").unwrap_or("").to_string();
                d.files.push(StoredFile { id: fid.clone(), path, size, version_id: vid.clone(), chunks: hashes, mime });
                results.push(serde_json::json!({"ref": r, "ok": true, "file_id": fid, "version_id": vid, "replayed": false}));
            }
            Resp::json(200, serde_json::json!({"results": results}).to_string())
        }

        "POST /files/downloadsession/init" => {
            let items = req.json["items"].as_array().cloned().unwrap_or_default();
            let cursor: usize = field(&req.json, "cursor").and_then(|c| c.parse().ok()).unwrap_or(0);
            let limit = if d.page > 0 { d.page } else { req.json["limit"].as_u64().unwrap_or(500) as usize };

            // Expand the selection into (path, folder?/file) in a stable order.
            let mut all: Vec<(String, Option<StoredFile>)> = Vec::new();
            for it in &items {
                let id = it["id"].as_str().unwrap_or("");
                if let Some(path) = d.folders.get(id).cloned() {
                    let root = path.rsplit('/').next().unwrap_or("").to_string();
                    let name = if path.is_empty() { String::new() } else { root };
                    let prefix = if path.is_empty() { String::new() } else { format!("{path}/") };
                    let top = if name.is_empty() { None } else { Some(name.clone()) };
                    if let Some(t) = &top {
                        all.push((t.clone(), None));
                    }
                    let mut folders: Vec<_> = d.folders.values().filter(|p| !p.is_empty() && p.starts_with(&prefix) && **p != path).cloned().collect();
                    folders.sort();
                    for f in folders {
                        all.push((format!("{}{}", top.clone().map(|t| format!("{t}/")).unwrap_or_default(), &f[prefix.len()..]), None));
                    }
                    let mut files: Vec<_> = d.files.iter().filter(|f| f.path.starts_with(&prefix)).cloned().collect();
                    files.sort_by(|a, b| a.path.cmp(&b.path));
                    for f in files {
                        all.push((format!("{}{}", top.clone().map(|t| format!("{t}/")).unwrap_or_default(), &f.path[prefix.len()..]), Some(f)));
                    }
                } else if let Some(f) = d.files.iter().rev().find(|f| f.id == id).cloned() {
                    all.push((f.path.rsplit('/').next().unwrap_or(&f.path).to_string(), Some(f)));
                } else {
                    return Resp::json(404, "{}");
                }
            }
            let end = (cursor + limit).min(all.len());
            let mut entries = Vec::new();
            for (path, file) in &all[cursor..end] {
                match file {
                    None => entries.push(serde_json::json!({"kind": "folder", "path": path})),
                    Some(f) => entries.push(serde_json::json!({
                        "kind": "file", "path": path, "file_id": f.id, "version_id": f.version_id,
                        "size": f.size, "mime_type": f.mime, "ticket": format!("D|{}", f.id),
                    })),
                }
            }
            let mut out = serde_json::json!({"entries": entries, "skipped": 0, "tickets_expire_at": now + d.ticket_secs});
            if end < all.len() {
                out["next_cursor"] = end.to_string().into();
            }
            Resp::json(200, out.to_string())
        }

        "POST /files/downloadsession/chunks" => {
            let base = d.base.clone();
            let mut items = Vec::new();
            for it in req.json["items"].as_array().cloned().unwrap_or_default() {
                let id = field(&it, "ticket").unwrap_or("").trim_start_matches("D|").to_string();
                let Some(f) = d.files.iter().rev().find(|f| f.id == id).cloned() else {
                    return Resp::json(401, r#"{"message":"invalid ticket"}"#);
                };
                let mut chunks = serde_json::Map::new();
                let mut processing = Vec::new();
                for i in it["indices"].as_array().unwrap() {
                    let i = i.as_u64().unwrap() as usize;
                    let left = f.chunks.get(i).and_then(|h| d.processing.get_mut(h)).filter(|n| **n > 0);
                    // As on the real server, a chunk storage does not hold has no URL.
                    if let Some(left) = left {
                        *left -= 1;
                        processing.push(i);
                    } else if i < f.chunks.len() && d.chunks.contains_key(&f.chunks[i]) {
                        chunks.insert(i.to_string(), serde_json::json!({"download_url": format!("{base}/dl/{}", f.chunks[i]), "expires_at": now + 900}));
                    }
                }
                items.push(serde_json::json!({"chunks": chunks, "processing": processing}));
            }
            Resp::json(200, serde_json::json!({"items": items}).to_string())
        }

        "POST /files/downloadsession/refresh" => {
            let tickets: Vec<_> = req.json["tickets"].as_array().unwrap().iter().map(|t| serde_json::json!({"ticket": t})).collect();
            Resp::json(200, serde_json::json!({"tickets": tickets, "tickets_expire_at": now + 1800}).to_string())
        }

        r if r.starts_with("PUT /up/") => {
            let hash = req.path.trim_start_matches("/up/").to_string();
            if d.fail_puts.contains(&hash) {
                return Resp::json(500, r#"{"message":"disk full"}"#);
            }
            if req.checksum.as_ref() != Some(&hash) {
                return Resp::json(403, r#"{"message":"the headers aren't those that were signed"}"#);
            }
            let got = hex(&Sha256::digest(&req.raw));
            if got != hash {
                return Resp::json(400, r#"{"message":"hash mismatch"}"#);
            }
            d.puts += 1;
            d.chunks.insert(hash, req.raw.clone());
            Resp::empty(200)
        }

        r if r.starts_with("GET /dl/") => {
            let hash = req.path.trim_start_matches("/dl/").to_string();
            d.gets.push((hash.clone(), req.range.clone()));
            if let Some(status) = d.expire_once.remove(&hash) {
                return Resp::empty(status);
            }
            let Some(data) = d.chunks.get(&hash).cloned() else { return Resp::empty(404) };
            match req.range.as_deref().and_then(|r| r.strip_prefix("bytes=")) {
                Some(r) => {
                    let (s, e) = r.split_once('-').unwrap();
                    let s: usize = s.parse().unwrap_or(0);
                    let e: usize = e.parse().map(|e: usize| e.min(data.len() - 1)).unwrap_or(data.len() - 1);
                    Resp {
                        status: 206,
                        headers: vec![("content-range".into(), format!("bytes {s}-{e}/{}", data.len()))],
                        body: data[s..=e].to_vec(),
                    }
                }
                None => Resp { status: 200, headers: vec![], body: data },
            }
        }

        _ => Resp::json(404, format!(r#"{{"message":"no route {route}"}}"#)),
    }
}

pub fn hex(bytes: &[u8]) -> String {
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}
