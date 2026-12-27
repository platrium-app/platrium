//! Tests of Conduit in front of a real engine. They are `#[ignore]`d because they need one. Run
//! them from the root of the repository with
//!
//!   sdk/e2e/run.sh cargo test --release --manifest-path conduit/Cargo.toml --test e2e -- --ignored
//!
//! which starts a throwaway engine and sets PLATRIUM_E2E_* (see the script).

use std::process::{Child, Command, Stdio};
use std::sync::Arc;
use std::time::{Duration, Instant};

use futures::StreamExt;
use platrium_sdk::client::PlatriumClient;
use platrium_sdk::client::files::{DownloadDestination, UploadSource};
use reqwest::{Client, Method, RequestBuilder, Response, StatusCode};
use serde_json::{Value, json};

const CHUNK: usize = 4 * 1024 * 1024;

fn var(name: &str) -> String {
    std::env::var(name).unwrap_or_else(|_| panic!("{name} is not set: run these through sdk/e2e/run.sh"))
}

fn bytes(seed: u64, len: usize) -> Vec<u8> {
    let mut x = seed.wrapping_mul(0x9E37_79B9_7F4A_7C15) | 1;
    let mut out = Vec::with_capacity(len + 8);
    while out.len() < len {
        x ^= x << 13;
        x ^= x >> 7;
        x ^= x << 17;
        out.extend_from_slice(&x.to_le_bytes());
    }
    out.truncate(len);
    out
}

/// A Conduit of its own for a test, with what it logs.
struct Conduit {
    process: Child,
    url: String,
    http: Client,
    log: std::path::PathBuf,
}

impl Conduit {
    async fn start(settings: &[(&str, &str)]) -> Self {
        let port = std::net::TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port();
        let log = std::env::temp_dir().join(format!("conduit-{port}.log"));
        let out = std::fs::File::create(&log).unwrap();
        let process = Command::new(env!("CARGO_BIN_EXE_platrium-conduit"))
            .env("ENGINE_URL", var("PLATRIUM_E2E_URL").trim_end_matches("/api"))
            .env("PORT", port.to_string())
            .env("PLATRIUM_SDK_LOGLEVEL", "trace")
            .envs(settings.iter().copied())
            .stdout(out.try_clone().unwrap())
            .stderr(Stdio::from(out))
            .spawn()
            .unwrap();
        let conduit = Self { process, url: format!("http://127.0.0.1:{port}"), http: Client::new(), log };
        for _ in 0..200 {
            if conduit.http.get(format!("{}/health", conduit.url)).send().await.is_ok() {
                return conduit;
            }
            tokio::time::sleep(Duration::from_millis(25)).await;
        }
        panic!("Conduit did not start");
    }

    fn request(&self, method: Method, file: &File) -> RequestBuilder {
        self.http.request(method, format!("{}/file/{}", self.url, file.id)).bearer_auth(&file.token)
    }

    async fn get(&self, file: &File, headers: &[(&str, &str)]) -> Response {
        headers.iter().fold(self.request(Method::GET, file), |r, (k, v)| r.header(*k, *v)).send().await.unwrap()
    }

    async fn put(&self, file: &File, data: Vec<u8>) -> Response {
        self.request(Method::PUT, file).header("content-length", data.len()).body(data).send().await.unwrap()
    }

    /// Megabytes of memory in use.
    fn memory(&self) -> u64 {
        let ps = Command::new("ps").args(["-o", "rss=", "-p", &self.process.id().to_string()]).output().unwrap();
        String::from_utf8(ps.stdout).unwrap().trim().parse::<u64>().unwrap() / 1024
    }

    fn logged(&self) -> String {
        std::fs::read_to_string(&self.log).unwrap()
    }
}

impl Drop for Conduit {
    fn drop(&mut self) {
        let _ = self.process.kill();
        let _ = self.process.wait();
        let _ = std::fs::remove_file(&self.log);
    }
}

/// Somebody with a drive.
#[derive(Clone)]
struct User {
    token: String,
    drive: String,
}

#[derive(Clone)]
struct File {
    id: String,
    token: String,
}

fn engine() -> String {
    var("PLATRIUM_E2E_URL")
}

async fn answer(request: RequestBuilder) -> Value {
    let response = request.send().await.unwrap();
    let status = response.status();
    let body = response.text().await.unwrap();
    assert!(status.is_success(), "{status}: {body}");
    serde_json::from_str(&body).unwrap()
}

async fn graphql(token: &str, query: &str, variables: Value) -> Value {
    let url = engine().replace("/api", "/graphql");
    let out = answer(Client::new().post(url).bearer_auth(token).json(&json!({ "query": query, "variables": variables }))).await;
    assert!(out["errors"].is_null(), "{out}");
    out["data"].clone()
}

impl User {
    fn owner() -> Self {
        Self { token: var("PLATRIUM_E2E_TOKEN"), drive: var("PLATRIUM_E2E_ROOT") }
    }

    /// A new user who signs in with a password and makes a token for an app.
    async fn new(email: &str) -> Self {
        let create = "mutation($i: CreateLocalUserInput!) { createLocalUser(input: $i) { id } }";
        graphql(&Self::owner().token, create, json!({ "i": { "email": email, "displayName": email, "password": "a-password-for-tests" } })).await;
        let http = Client::new();
        let login = json!({ "idp_id": var("PLATRIUM_E2E_IDP"), "email": email, "password": "a-password-for-tests" });
        let signed_in = http.post(format!("{}/auth/login", engine())).json(&login).send().await.unwrap();
        let cookie = signed_in.headers()["set-cookie"].to_str().unwrap().split(';').next().unwrap().to_string();
        let made = answer(http.post(format!("{}/auth/clients", engine())).header("cookie", cookie).json(&json!({ "name": "test" }))).await;
        let token = made["token"].as_str().unwrap().to_string();
        let drives = graphql(&token, "{ drives { id } }", json!({})).await;
        Self { token, drive: drives["drives"][0]["id"].as_str().unwrap().to_string() }
    }

    async fn upload(&self, name: &str, data: &[u8]) -> String {
        let api = PlatriumClient::with_token(&engine(), &self.token).unwrap().files();
        let content = futures::stream::iter([Ok::<_, String>(bytes::Bytes::copy_from_slice(data))]);
        api.upload(self.drive.clone(), &UploadSource::from_stream(name.into(), data.len() as u64, content), None).await.unwrap().file_id
    }

    async fn token_for(&self, id: &str, may_write: bool) -> File {
        let request = Client::new().post(format!("{}/files/token", engine())).bearer_auth(&self.token);
        let made = answer(request.json(&json!({ "file_id": id, "may_write": may_write }))).await;
        File { id: id.into(), token: made["token"].as_str().unwrap().into() }
    }

    async fn file(&self, name: &str, data: &[u8]) -> File {
        self.token_for(&self.upload(name, data).await, true).await
    }
}

fn header<'a>(response: &'a Response, name: &str) -> &'a str {
    response.headers().get(name).map_or("", |v| v.to_str().unwrap())
}

async fn wait_until(what: &str, mut done: impl AsyncFnMut() -> bool) {
    for _ in 0..200 {
        if done().await {
            return;
        }
        tokio::time::sleep(Duration::from_millis(50)).await;
    }
    panic!("{what}");
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn files_of_every_size_are_saved_and_read() {
    let conduit = Conduit::start(&[]).await;
    let me = User::owner();
    let file = me.file("naïve \"plan\".pdf", b"%PDF-1.4 first").await;
    for (i, len) in [0, 1, CHUNK - 1, CHUNK, CHUNK + 1, 5 * CHUNK + 123].into_iter().enumerate() {
        let data = bytes(100 + i as u64, len);
        let saved = conduit.put(&file, data.clone()).await;
        assert_eq!(saved.status(), StatusCode::NO_CONTENT, "{len} bytes");
        let etag = header(&saved, "etag").to_string();

        let whole = conduit.get(&file, &[]).await;
        assert_eq!((whole.status(), header(&whole, "etag"), whole.content_length()), (StatusCode::OK, etag.as_str(), Some(len as u64)));
        assert!(whole.bytes().await.unwrap() == data, "{len} bytes changed");

        let head = conduit.request(Method::HEAD, &file).header("range", "bytes=0-0").send().await.unwrap();
        assert_eq!((head.status(), header(&head, "content-length")), (StatusCode::OK, len.to_string().as_str()));
        let known = conduit.get(&file, &[("if-none-match", &etag)]).await;
        assert_eq!(known.status(), StatusCode::NOT_MODIFIED);
        if len == 0 {
            assert_eq!(conduit.get(&file, &[("range", "bytes=0-")]).await.status(), StatusCode::OK);
            continue;
        }

        let mut ranges = vec![(0, 0), (len - 1, len - 1), (len / 2, len - 1)];
        if len > 2 * CHUNK {
            ranges.extend([(CHUNK - 1, CHUNK), (CHUNK, 2 * CHUNK - 1), (CHUNK + 7, 4 * CHUNK + 9)]);
        }
        for (first, last) in ranges {
            let part = conduit.get(&file, &[("range", &format!("bytes={first}-{last}")), ("if-range", &etag)]).await;
            assert_eq!((part.status(), header(&part, "content-range")), (StatusCode::PARTIAL_CONTENT, format!("bytes {first}-{last}/{len}").as_str()));
            assert!(part.bytes().await.unwrap() == data[first..=last], "{first}-{last} of {len}");
        }
        let beyond = conduit.get(&file, &[("range", &format!("bytes={len}-"))]).await;
        assert_eq!((beyond.status(), header(&beyond, "content-range")), (StatusCode::RANGE_NOT_SATISFIABLE, format!("bytes */{len}").as_str()));
        // Another version than the one that was read before: everything again.
        let stale = conduit.get(&file, &[("range", "bytes=0-0"), ("if-range", "\"other\"")]).await;
        assert_eq!((stale.status(), stale.content_length()), (StatusCode::OK, Some(len as u64)));
    }

    let head = conduit.request(Method::HEAD, &file).send().await.unwrap();
    assert_eq!(header(&head, "content-disposition"), "attachment; filename=\"na_ve _plan_.pdf\"; filename*=UTF-8''na%C3%AFve%20%22plan%22.pdf");
    assert_eq!((header(&head, "content-security-policy"), header(&head, "x-content-type-options")), ("sandbox", "nosniff"));
    let in_address = conduit.http.get(format!("{}/file/{}?access_token={}", conduit.url, file.id, file.token)).send().await.unwrap();
    assert_eq!(in_address.status(), StatusCode::OK);

    // Even with the libraries asked for every detail, no token is logged.
    let logged = conduit.logged();
    assert!(logged.contains(&format!("GET /file/{} 200", file.id)), "{logged}");
    assert!(!logged.contains("plf_") && !logged.contains("access_token"), "{logged}");
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn what_is_not_allowed_is_refused() {
    let conduit = Conduit::start(&[]).await;
    let me = User::owner();
    let (mine, other) = (me.file("mine.txt", b"mine").await, me.file("other.txt", b"other").await);
    let reader = me.token_for(&mine.id, false).await;

    let get = async |id: &str, token: &str| conduit.get(&File { id: id.into(), token: token.into() }, &[]).await.status();
    assert_eq!(get(&mine.id, &other.token).await, StatusCode::NOT_FOUND);
    assert_eq!(get("no-such-file", &mine.token).await, StatusCode::NOT_FOUND);
    assert_eq!(get(&mine.id, "plf_wrong").await, StatusCode::UNAUTHORIZED);
    // A user's own token opens everything, so it is not taken.
    assert_eq!(get(&mine.id, &me.token).await, StatusCode::UNAUTHORIZED);
    let bare = conduit.http.get(format!("{}/file/{}", conduit.url, mine.id)).send().await.unwrap();
    assert_eq!((bare.status(), header(&bare, "www-authenticate")), (StatusCode::UNAUTHORIZED, "Bearer"));

    assert_eq!(conduit.put(&reader, b"new".to_vec()).await.status(), StatusCode::NOT_FOUND);
    let wrong = File { id: other.id.clone(), token: mine.token.clone() };
    assert_eq!(conduit.put(&wrong, b"new".to_vec()).await.status(), StatusCode::NOT_FOUND);
    let unknown_length = futures::stream::iter([Ok::<_, String>("new")]);
    let response = conduit.request(Method::PUT, &mine).body(reqwest::Body::wrap_stream(unknown_length)).send().await.unwrap();
    assert_eq!(response.status(), StatusCode::LENGTH_REQUIRED);
    for (name, value, status) in [
        ("content-range", "bytes 0-2/10", StatusCode::BAD_REQUEST),
        ("content-encoding", "gzip", StatusCode::UNSUPPORTED_MEDIA_TYPE),
        ("if-none-match", "*", StatusCode::PRECONDITION_FAILED),
        ("if-match", "v1", StatusCode::BAD_REQUEST),
    ] {
        let response = conduit.request(Method::PUT, &mine).header(name, value).body("new").send().await.unwrap();
        assert_eq!(response.status(), status, "{name}");
    }
    assert_eq!(conduit.request(Method::DELETE, &mine).send().await.unwrap().status(), StatusCode::METHOD_NOT_ALLOWED);

    // Saving over a version that somebody else replaced.
    let etag = header(&conduit.get(&mine, &[]).await, "etag").to_string();
    let save = async |data: &'static str| conduit.request(Method::PUT, &mine).header("if-match", &etag).body(data).send().await.unwrap().status();
    assert_eq!((save("second").await, save("third").await), (StatusCode::NO_CONTENT, StatusCode::CONFLICT));
    assert_eq!(conduit.get(&mine, &[]).await.text().await.unwrap(), "second");
    assert_eq!(conduit.get(&other, &[]).await.text().await.unwrap(), "other");
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn an_upload_that_stops_saves_nothing() {
    use tokio::io::AsyncWriteExt;
    let conduit = Conduit::start(&[]).await;
    let file = User::owner().file("a.txt", b"first").await;
    let mut socket = tokio::net::TcpStream::connect(conduit.url.trim_start_matches("http://")).await.unwrap();
    let head = format!("PUT /file/{} HTTP/1.1\r\nhost: x\r\nauthorization: Bearer {}\r\ncontent-length: {}\r\n\r\n", file.id, file.token, 3 * CHUNK);
    socket.write_all(head.as_bytes()).await.unwrap();
    socket.write_all(&bytes(1, 2 * CHUNK)).await.unwrap();
    drop(socket);
    wait_until("the request goes on", async || conduit.logged().contains("PUT")).await;
    assert_eq!(conduit.get(&file, &[]).await.text().await.unwrap(), "first");
}

/// An editor that has a file open over WOPI.
struct Editor<'a> {
    conduit: &'a Conduit,
    file: File,
}

impl Editor<'_> {
    fn request(&self, method: Method, contents: &str) -> RequestBuilder {
        // Editors send the token in the address.
        self.conduit.http.request(method, format!("{}/wopi/files/{}{contents}?access_token={}", self.conduit.url, self.file.id, self.file.token))
    }

    /// The status, and the lock in the answer.
    async fn ask(&self, what: &str, lock: Option<&str>, old: Option<&str>) -> (u16, Option<String>) {
        let request = self.request(Method::POST, "").header("x-wopi-override", what).header("x-wopi-requestingapplication", "Test Editor");
        let request = lock.into_iter().fold(request, |r, l| r.header("x-wopi-lock", l));
        lock_in(&old.into_iter().fold(request, |r, l| r.header("x-wopi-oldlock", l)).send().await.unwrap())
    }

    async fn put(&self, lock: Option<&str>, data: Vec<u8>) -> Response {
        let request = self.request(Method::POST, "/contents").header("x-wopi-override", "PUT").header("content-length", data.len()).body(data);
        lock.into_iter().fold(request, |r, l| r.header("x-wopi-lock", l)).send().await.unwrap()
    }

    async fn info(&self) -> Value {
        answer(self.request(Method::GET, "")).await
    }
}

fn lock_in(response: &Response) -> (u16, Option<String>) {
    let lock = response.headers().get("x-wopi-lock").map(|v| v.to_str().unwrap().to_string());
    (response.status().as_u16(), lock)
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn an_editor_opens_and_saves_a_file() {
    let conduit = Conduit::start(&[]).await;
    let me = User::owner();
    let first = bytes(5, CHUNK + 5);
    let editor = Editor { conduit: &conduit, file: me.file("plan.docx", &first).await };

    let info = editor.info().await;
    assert_eq!((&info["BaseFileName"], &info["Size"]), (&json!("plan.docx"), &json!(first.len())));
    for yes in ["UserCanWrite", "UserCanNotWriteRelative", "SupportsUpdate", "SupportsLocks", "SupportsGetLock", "SupportsExtendedLockLength"] {
        assert_eq!(info[yes], true, "{yes}");
    }
    assert_eq!((&info["ReadOnly"], &info["OwnerId"]), (&json!(false), &info["UserId"]));
    assert!(info["UserId"].as_str().unwrap().chars().all(|c| c.is_ascii_alphanumeric()), "{info}");

    let got = editor.request(Method::GET, "/contents").send().await.unwrap();
    assert_eq!((header(&got, "x-wopi-itemversion"), header(&got, "content-security-policy")), (info["Version"].as_str().unwrap(), "sandbox"));
    assert!(got.bytes().await.unwrap() == first);
    for (most, status) in [(first.len() - 1, 412), (first.len(), 200)] {
        let got = editor.request(Method::GET, "/contents").header("x-wopi-maxexpectedsize", most).send().await.unwrap();
        assert_eq!(got.status(), status);
    }

    // Saves of every size, each a new version.
    let locked = editor.request(Method::POST, "").header("x-wopi-override", "LOCK").header("x-wopi-lock", "mine").send().await.unwrap();
    assert_eq!(header(&locked, "x-wopi-itemversion"), info["Version"].as_str().unwrap());
    let mut version = info["Version"].clone();
    for (i, len) in [0, 1, CHUNK, 3 * CHUNK + 1].into_iter().enumerate() {
        let data = bytes(50 + i as u64, len);
        let saved = editor.put(Some("mine"), data.clone()).await;
        assert_eq!(lock_in(&saved), (200, None), "{len} bytes");
        let info = editor.info().await;
        assert_eq!((&info["Version"], &info["Size"]), (&json!(header(&saved, "x-wopi-itemversion")), &json!(len)));
        assert_ne!(info["Version"], version);
        version = info["Version"].clone();
        let got = editor.request(Method::GET, "/contents").send().await.unwrap();
        assert!(got.bytes().await.unwrap() == data, "{len} bytes changed");
    }

    // Somebody else saves, from Finder or with curl. The editor saves over it and it is marked.
    assert_eq!(conduit.put(&editor.file, b"theirs".to_vec()).await.status(), StatusCode::NO_CONTENT);
    assert_eq!(editor.put(Some("mine"), b"mine".to_vec()).await.status(), StatusCode::OK);
    let versions = graphql(&me.token, "query($id: ID!) { item(id: $id) { ... on File { versions { size replacedUnseen } } } }", json!({ "id": editor.file.id })).await;
    let marked: Vec<_> = versions["item"]["versions"].as_array().unwrap().iter().filter(|v| v["replacedUnseen"] == true).map(|v| &v["size"]).collect();
    assert_eq!(marked, [6], "{versions}");

    let logged = conduit.logged();
    assert!(logged.contains(&format!("POST /wopi/files/{}/contents 200", editor.file.id)), "{logged}");
    assert!(!logged.contains("plf_") && !logged.contains("access_token"), "{logged}");
}

/// What Microsoft's pages say about each answer.
#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn locks_answer_as_wopi_says() {
    let conduit = Conduit::start(&[]).await;
    let me = User::owner();
    let editor = Editor { conduit: &conduit, file: me.file("plan.docx", b"first").await };
    let (none, a, b) = (Some(String::new()), Some("a".to_string()), Some("b".to_string()));

    // No lock: the header is there and empty.
    assert_eq!(editor.ask("GET_LOCK", None, None).await, (200, none.clone()));
    assert_eq!(editor.ask("UNLOCK", Some("a"), None).await, (409, none.clone()));
    assert_eq!(editor.ask("REFRESH_LOCK", Some("a"), None).await, (409, none.clone()));
    assert_eq!(editor.ask("LOCK", Some("b"), Some("a")).await, (409, none.clone()));
    for lock in [None, Some("a")] {
        assert_eq!(lock_in(&editor.put(lock, b"new".to_vec()).await), (409, none.clone()), "saved without a lock");
    }

    assert_eq!(editor.ask("LOCK", Some("a"), None).await, (200, None));
    assert_eq!(editor.ask("GET_LOCK", None, None).await, (200, a.clone()));
    assert_eq!(editor.ask("LOCK", Some("a"), None).await, (200, None));
    assert_eq!(editor.ask("REFRESH_LOCK", Some("a"), None).await, (200, None));
    assert_eq!(editor.ask("LOCK", Some("b"), None).await, (409, a.clone()));
    assert_eq!(editor.ask("REFRESH_LOCK", Some("b"), None).await, (409, a.clone()));
    assert_eq!(editor.ask("UNLOCK", Some("b"), None).await, (409, a.clone()));
    assert_eq!(editor.ask("LOCK", Some("c"), Some("b")).await, (409, a.clone()));
    // Large enough that the answer would come before all of it was sent.
    for lock in [None, Some("b")] {
        assert_eq!(lock_in(&editor.put(lock, bytes(1, 10 * CHUNK)).await), (409, a.clone()), "saved with {lock:?}");
    }
    assert_eq!(conduit.get(&editor.file, &[]).await.text().await.unwrap(), "first");

    assert_eq!(editor.ask("LOCK", Some("b"), Some("a")).await, (200, None));
    assert_eq!(editor.ask("GET_LOCK", None, None).await, (200, b.clone()));
    let lock = answer(Client::new().get(format!("{}/files/lock?file_id={}", engine(), editor.file.id)).bearer_auth(&me.token)).await;
    assert_eq!(lock["lock"]["holder"], "Test Editor");
    assert_eq!(editor.ask("UNLOCK", Some("b"), None).await, (200, None));

    // As long as they get, and with the characters that Office uses.
    let long = format!("{{\"S\":\"{}\"}}", "x".repeat(1016));
    assert_eq!(long.len(), 1024);
    assert_eq!(editor.ask("LOCK", Some(&long), None).await, (200, None));
    assert_eq!(editor.ask("GET_LOCK", None, None).await, (200, Some(long.clone())));
    assert_eq!(editor.ask("UNLOCK", Some(&long), None).await, (200, None));

    for what in ["LOCK", "REFRESH_LOCK", "UNLOCK"] {
        assert_eq!((editor.ask(what, None, None).await.0, editor.ask(what, Some(""), None).await.0), (400, 400), "{what}");
    }
    for what in ["PUT_RELATIVE", "RENAME_FILE", "DELETE", "PUT", ""] {
        assert_eq!(editor.ask(what, Some("a"), None).await.0, 501, "{what}");
    }

    // Only an empty file can be saved without a lock.
    let new = Editor { conduit: &conduit, file: me.file("new.docx", b"").await };
    assert_eq!(new.put(None, b"text".to_vec()).await.status(), StatusCode::OK);
    assert_eq!(lock_in(&new.put(None, b"more".to_vec()).await), (409, none));
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn a_full_drive_takes_no_bigger_file() {
    let conduit = Conduit::start(&[]).await;
    let me = User::new("full@example.com").await;
    let file = me.file("a.txt", b"0123456789").await;
    let limit = "mutation($id: ID!) { setDriveLimit(driveId: $id, kind: CUSTOM, bytes: 10) { id } }";
    graphql(&User::owner().token, limit, json!({ "id": me.drive })).await;

    assert_eq!(conduit.put(&file, vec![b'x'; 100]).await.status(), StatusCode::INSUFFICIENT_STORAGE);
    let editor = Editor { conduit: &conduit, file: file.clone() };
    assert_eq!(editor.ask("LOCK", Some("mine"), None).await.0, 200);
    assert_eq!(editor.put(Some("mine"), vec![b'x'; 100]).await.status(), StatusCode::PAYLOAD_TOO_LARGE);
    assert_eq!(conduit.get(&file, &[]).await.text().await.unwrap(), "0123456789");
    // What doesn't grow is saved.
    assert_eq!(editor.put(Some("mine"), b"9876543210".to_vec()).await.status(), StatusCode::OK);

    let api = PlatriumClient::with_token(&engine(), &me.token).unwrap().files();
    let content = futures::stream::iter([Ok::<_, String>(bytes::Bytes::from_static(b"new"))]);
    let refused = api.upload(me.drive.clone(), &UploadSource::from_stream("b.txt".into(), 3, content), None).await;
    assert!(matches!(refused, Err(platrium_sdk::errors::PlatriumError::StorageFull(_))), "{:?}", refused.err());
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn an_editor_gets_no_more_than_its_token_allows() {
    let conduit = Conduit::start(&[]).await;
    let me = User::owner();
    let (mine, other) = (me.file("mine.docx", b"").await, me.file("other.docx", b"").await);
    let status = async |file: File, may_read: bool| {
        let e = Editor { conduit: &conduit, file };
        let sent = |r: RequestBuilder| async { r.send().await.unwrap().status().as_u16() };
        let reads = [sent(e.request(Method::GET, "")).await, sent(e.request(Method::GET, "/contents")).await, e.ask("GET_LOCK", None, None).await.0];
        let writes = [e.ask("LOCK", Some("a"), None).await.0, e.put(None, b"new".to_vec()).await.status().as_u16()];
        if may_read {
            assert_eq!(reads, [200; 3]);
        }
        (reads, writes)
    };
    assert_eq!(status(File { id: mine.id.clone(), token: "plf_wrong".into() }, false).await, ([401; 3], [401; 2]));
    assert_eq!(status(File { id: mine.id.clone(), token: me.token.clone() }, false).await, ([401; 3], [401; 2]));
    assert_eq!(status(File { id: other.id.clone(), token: mine.token.clone() }, false).await, ([404; 3], [404; 2]));
    let reader = me.token_for(&mine.id, false).await;
    assert_eq!(status(reader.clone(), true).await.1, [404; 2]);
    let info = Editor { conduit: &conduit, file: reader }.info().await;
    assert_eq!((&info["UserCanWrite"], &info["ReadOnly"]), (&json!(false), &json!(true)));
}

/// Many people at once, some of whom leave early or read slowly. Nobody gets a byte of another's.
#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn many_people_at_once() {
    let conduit = Arc::new(Conduit::start(&[("MAX_REQUESTS", "200"), ("MAX_TRANSFERS", "8")]).await);
    let mut people = vec![User::owner()];
    for i in 0..3 {
        people.push(User::new(&format!("person{i}@example.org")).await);
    }
    let mut tasks = tokio::task::JoinSet::new();
    for n in 0..60u64 {
        let (conduit, person) = (conduit.clone(), people[n as usize % people.len()].clone());
        tasks.spawn(async move {
            let len = |round: u64| CHUNK / 2 + (((n + 1) * (round + 3) * 777_777) as usize % (3 * CHUNK));
            let file = person.file(&format!("{n}.bin"), b"start").await;
            for round in 0..4 {
                let data = bytes(1000 + n * 10 + round, len(round));
                assert_eq!(conduit.put(&file, data.clone()).await.status(), StatusCode::NO_CONTENT);
                let response = conduit.get(&file, &[]).await;
                assert_eq!(response.status(), StatusCode::OK);
                let mut content = response.bytes_stream();
                let mut got = Vec::new();
                while let Some(piece) = content.next().await {
                    got.extend_from_slice(&piece.unwrap());
                    match (n + round) % 5 {
                        0 if got.len() > 100_000 => break,
                        1 => tokio::time::sleep(Duration::from_millis(5)).await,
                        _ => {}
                    }
                }
                assert!(got == data[..got.len()], "{n} got something else");
                assert!((n + round) % 5 == 0 || got.len() == data.len(), "{n} did not get everything");
            }
        });
    }
    while let Some(done) = tasks.join_next().await {
        assert!(done.is_ok(), "{done:?}: {}", conduit.logged().lines().filter(|l| l.contains("error")).collect::<Vec<_>>().join("\n"));
    }
}

#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn too_many_requests_are_turned_away() {
    let conduit = Conduit::start(&[("MAX_REQUESTS", "2")]).await;
    let file = User::owner().file("a.bin", &bytes(1, 8 * CHUNK)).await;
    let open = [conduit.get(&file, &[]).await, conduit.get(&file, &[]).await];
    let third = conduit.get(&file, &[]).await;
    assert_eq!((third.status(), header(&third, "retry-after")), (StatusCode::SERVICE_UNAVAILABLE, "5"));
    drop(open);
    wait_until("places are not given back", async || conduit.get(&file, &[("range", "bytes=0-0")]).await.status().is_success()).await;
}

/// Needs `ulimit -n 8192`. Prints how fast Conduit is next to the SDK, and what slow readers cost.
#[tokio::test]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn measure() {
    if std::env::var("MEASURE").is_err() {
        return;
    }
    let conduit = Conduit::start(&[("MAX_REQUESTS", "2000")]).await;
    let me = User::owner();
    let data = bytes(7, 64 * CHUNK);
    let file = me.file("big.bin", &data).await;
    let per_second = |since: Instant| data.len() as f64 / 1e6 / since.elapsed().as_secs_f64();
    let api = PlatriumClient::with_token(&engine(), &me.token).unwrap().files();
    for _ in 0..3 {
        let start = Instant::now();
        let session = api.create_download_session(file.id.clone(), None).await.unwrap();
        let (destination, content) = DownloadDestination::stream();
        let download = tokio::spawn(async move { session.stream_to(&destination).await });
        content.for_each(|_| async {}).await;
        download.await.unwrap().unwrap();
        println!("read, SDK alone: {:.0} MB/s", per_second(start));

        let start = Instant::now();
        let mut content = conduit.get(&file, &[]).await.bytes_stream();
        content.next().await.unwrap().unwrap();
        let first = start.elapsed();
        while let Some(piece) = content.next().await {
            piece.unwrap();
        }
        println!("read, Conduit: {:.0} MB/s, first byte after {} ms", per_second(start), first.as_millis());
        let start = Instant::now();
        assert!(conduit.put(&file, data.clone()).await.status().is_success());
        println!("save, Conduit: {:.0} MB/s", per_second(start));
    }

    println!("memory when idle: {} MB", conduit.memory());
    let mut open = Vec::new();
    for count in [50, 100, 200] {
        while open.len() < count {
            open.push(conduit.get(&file, &[]).await);
        }
        tokio::time::sleep(Duration::from_secs(5)).await;
        println!("memory with {count} downloads that nobody reads: {} MB", conduit.memory());
        assert!(!conduit.logged().contains("error"), "{}", conduit.logged());
    }
    let start = Instant::now();
    let _ = conduit.get(&file, &[("range", "bytes=0-4000000")]).await.bytes().await.unwrap();
    println!("4 MB next to them: {} ms", start.elapsed().as_millis());
    drop(open);
    tokio::time::sleep(Duration::from_secs(5)).await;
    println!("memory afterwards: {} MB", conduit.memory());
}

// The collector needs a thread while this one waits for Conduit.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs a running engine: use sdk/e2e/run.sh"]
async fn reports_say_what_happened_and_not_to_which_file() {
    use opentelemetry_proto::tonic::collector::metrics::v1::ExportMetricsServiceRequest;
    use opentelemetry_proto::tonic::collector::trace::v1::ExportTraceServiceRequest;
    use opentelemetry_proto::tonic::common::v1::any_value::Value as Is;
    use opentelemetry_proto::tonic::metrics::v1::metric::Data;
    use prost::Message;

    // A collector that keeps what it gets.
    let (metrics, traces) = (Arc::new(std::sync::Mutex::new(vec![])), Arc::new(std::sync::Mutex::new(vec![])));
    let keep = |to: &Arc<std::sync::Mutex<Vec<Vec<u8>>>>| {
        let to = to.clone();
        axum::routing::post(async move |body: bytes::Bytes| to.lock().unwrap().push(body.to_vec()))
    };
    let app = axum::Router::new().route("/v1/metrics", keep(&metrics)).route("/v1/traces", keep(&traces));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let collector = format!("http://{}", listener.local_addr().unwrap());
    tokio::spawn(async move { axum::serve(listener, app).await });

    let mut conduit = Conduit::start(&[("OTEL_EXPORTER_OTLP_ENDPOINT", &collector), ("OTEL_TRACES_SAMPLER_ARG", "1")]).await;
    let file = User::owner().file("the-secret-plan.txt", &bytes(9, 1000)).await;
    assert_eq!(conduit.get(&file, &[]).await.bytes().await.unwrap().len(), 1000);
    assert_eq!(conduit.request(Method::HEAD, &file).send().await.unwrap().status(), StatusCode::OK);
    assert_eq!(conduit.put(&file, bytes(10, 2000)).await.status(), StatusCode::NO_CONTENT);
    let wopi = format!("{}/wopi/files/{}?access_token={}", conduit.url, file.id, file.token);
    assert_eq!(conduit.http.get(&wopi).send().await.unwrap().status(), StatusCode::OK);
    for (lock, status) in [("mine", StatusCode::OK), ("another", StatusCode::CONFLICT)] {
        let request = conduit.http.post(&wopi).header("x-wopi-override", "LOCK").header("x-wopi-lock", lock);
        assert_eq!(request.send().await.unwrap().status(), status);
    }
    assert_eq!(conduit.http.get(format!("{}/file/{}", conduit.url, file.id)).send().await.unwrap().status(), StatusCode::UNAUTHORIZED);

    // The rest is reported when it stops.
    Command::new("kill").arg(conduit.process.id().to_string()).status().unwrap();
    assert!(conduit.process.wait().unwrap().success());

    let (metrics, traces) = (metrics.lock().unwrap().clone(), traces.lock().unwrap().clone());
    let mut counted = std::collections::BTreeMap::new();
    for m in metrics.iter().flat_map(|r| ExportMetricsServiceRequest::decode(r.as_slice()).unwrap().resource_metrics) {
        for m in m.scope_metrics.into_iter().flat_map(|s| s.metrics) {
            if let Some(Data::Sum(sum)) = m.data {
                for p in sum.data_points {
                    let mut labels: Vec<_> = p.attributes.iter().map(|a| match a.value.as_ref().unwrap().value.as_ref().unwrap() {
                        Is::StringValue(v) => format!("{}={v}", a.key),
                        other => panic!("{other:?}"),
                    }).collect();
                    labels.sort();
                    let value = match p.value.unwrap() {
                        opentelemetry_proto::tonic::metrics::v1::number_data_point::Value::AsInt(n) => n,
                        other => panic!("{other:?}"),
                    };
                    counted.insert(format!("{} {}", m.name, labels.join(" ")), value);
                }
            }
        }
    }
    let expected = [
        ("platrium.conduit.transfer.bytes direction=in via=http", 2000),
        ("platrium.conduit.transfer.bytes direction=out via=http", 1000),
        ("platrium.conduit.transfers direction=in result=ok via=http", 1),
        ("platrium.conduit.transfers direction=out result=ok via=http", 1),
        ("platrium.conduit.transfers direction=out result=token_ended via=http", 1),
        ("platrium.wopi.operations operation=info result=ok", 1),
        ("platrium.wopi.operations operation=lock result=conflict", 1),
        ("platrium.wopi.operations operation=lock result=ok", 1),
    ];
    for (what, n) in expected {
        assert_eq!(counted.get(what), Some(&n), "{what} in {counted:#?}");
    }

    let spans: Vec<_> = traces.iter().flat_map(|r| ExportTraceServiceRequest::decode(r.as_slice()).unwrap().resource_spans)
        .flat_map(|r| r.scope_spans).flat_map(|s| s.spans).map(|s| s.name).collect();
    assert_eq!(spans.len(), 7, "{spans:?}");
    assert!(spans.contains(&"GET /file/{id}".to_string()), "{spans:?}");

    let all: String = metrics.iter().chain(&traces).map(|r| String::from_utf8_lossy(r)).collect();
    for secret in [file.token.as_str(), "plf_", "the-secret-plan", &file.id, "access_token"] {
        assert!(!all.contains(secret), "{secret} was reported");
    }
}
