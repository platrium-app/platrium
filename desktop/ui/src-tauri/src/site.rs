//! What the page is loaded from: `platrium://localhost`. The pages are those of the web app, which
//! ask the address they came from. So this answers what the server would: with the page itself, with
//! the server's answers, for which it adds the token, and with the contents of files.

use std::io::SeekFrom;
use std::ops::Range;
use std::path::PathBuf;
use std::sync::Arc;

use anyhow::{Context, Result};
use percent_encoding::{NON_ALPHANUMERIC, utf8_percent_encode};
use platrium_sdk::client::files::DownloadSession;
use platrium_sdk::errors::PlatriumError;
use tauri::http::header::{ACCEPT_RANGES, CONTENT_DISPOSITION, CONTENT_LENGTH, CONTENT_RANGE, CONTENT_SECURITY_POLICY, CONTENT_TYPE, ORIGIN, RANGE};
use tauri::http::{Method, Request, Response, StatusCode, Uri};
use tauri::{AppHandle, Manager};
use tokio::io::{AsyncReadExt, AsyncSeekExt};

use crate::items;
use crate::session::{Current, Session};

pub const SCHEME: &str = "platrium";
pub const ADDRESS: &str = "platrium://localhost/";
/// How much a player gets at once that asks for everything from some point on.
const PART: u64 = 4 << 20;

pub async fn answer(app: AppHandle, request: Request<Vec<u8>>) -> Response<Vec<u8>> {
    let path = request.uri().path().to_string();
    let done = if !is_ours(&request) {
        Ok(plain(StatusCode::FORBIDDEN, "not for this page"))
    } else if let Some(id) = path.strip_prefix("/rawcontent/") {
        content(&app, id, &request).await
    } else if path == "/graphql" || path.starts_with("/api/") {
        forward(&app, request).await
    } else {
        page(&app, &path)
    };
    // As if a proxy couldn't reach the server.
    done.unwrap_or_else(|e| plain(StatusCode::BAD_GATEWAY, &format!("{e:#}")))
}

fn plain(status: StatusCode, text: &str) -> Response<Vec<u8>> {
    Response::builder().status(status).header(CONTENT_TYPE, "text/plain; charset=utf-8").body(text.into()).expect("it is valid")
}

/// Office apps are shown in a frame, and whatever is in there could send requests here as well. The
/// browser says who sends one, unless it is the page itself.
fn is_ours(request: &Request<Vec<u8>>) -> bool {
    request.headers().get(ORIGIN).is_none_or(|origin| {
        let origin = origin.to_str().ok().and_then(|origin| origin.parse::<Uri>().ok());
        // Windows has no schemes of its own, so it is http://platrium.localhost there.
        origin.is_some_and(|o| (o.scheme_str(), o.host()) == (Some(SCHEME), Some("localhost")) || (cfg!(windows) && o.host() == Some("platrium.localhost")))
    })
}

/// A file of the page, or the page itself for every address in the app.
fn page(app: &AppHandle, path: &str) -> Result<Response<Vec<u8>>> {
    let asset = app.asset_resolver().get(path.into()).context("the page is missing")?;
    let mut answer = Response::builder().header(CONTENT_TYPE, asset.mime_type);
    if let Some(csp) = asset.csp_header {
        answer = answer.header(CONTENT_SECURITY_POLICY, csp);
    }
    Ok(answer.body(asset.bytes)?)
}

async fn forward(app: &AppHandle, request: Request<Vec<u8>>) -> Result<Response<Vec<u8>>> {
    let (parts, body) = request.into_parts();
    if !is_allowed(&parts.method, parts.uri.path()) {
        return Ok(plain(StatusCode::NOT_FOUND, "not for this window"));
    }
    let session = app.state::<Current>().get()?;
    let address = format!("{}{}", session.account.server, parts.uri.path_and_query().map_or("/", |p| p.as_str()));
    let mut request = session.http.request(parts.method, address).bearer_auth(&session.account.token).body(body);
    if let Some(kind) = parts.headers.get(CONTENT_TYPE) {
        request = request.header(CONTENT_TYPE, kind);
    }
    let answer = request.send().await.context("the server can't be reached")?;
    let mut ours = Response::builder().status(answer.status());
    if let Some(kind) = answer.headers().get(CONTENT_TYPE) {
        ours = ours.header(CONTENT_TYPE, kind);
    }
    Ok(ours.body(answer.bytes().await?.into())?)
}

fn is_allowed(method: &Method, path: &str) -> bool {
    let is_id = |id: &str| !id.is_empty() && id.bytes().all(|b| b.is_ascii_alphanumeric() || b"-_".contains(&b));
    let client = path.strip_prefix("/api/auth/clients/");
    let changes = path.strip_prefix("/api/sync/roots/").and_then(|rest| rest.strip_suffix("/changes"));
    match *method {
        Method::GET => matches!(path, "/api/auth/clients" | "/api/sync/roots" | "/api/files/thumbnail") || changes.is_some_and(is_id),
        Method::POST => path == "/graphql" || client.and_then(|c| c.strip_suffix("/test_push")).is_some_and(is_id),
        Method::DELETE => client.is_some_and(is_id),
        _ => false,
    }
}

/// Where the contents of a file come from.
enum Source {
    /// The folder of the agent, which has what was opened before also without a connection.
    Here(PathBuf),
    Server(Arc<DownloadSession>),
}

struct About {
    source: Source,
    name: String,
    kind: String,
    size: u64,
}

async fn content(app: &AppHandle, id: &str, request: &Request<Vec<u8>>) -> Result<Response<Vec<u8>>> {
    let session = app.state::<Current>().get()?;
    let is_head = request.method() == Method::HEAD;
    let file = match about(&session, id, is_head).await {
        Err(e) if matches!(e.downcast_ref(), Some(PlatriumError::NotFound(_))) => return Ok(plain(StatusCode::NOT_FOUND, "it is not there")),
        file => file?,
    };
    let answer = Response::builder()
        .header(CONTENT_TYPE, &file.kind)
        .header("X-Content-Type-Options", "nosniff")
        // Whatever somebody uploaded must never run as a part of the app.
        .header(CONTENT_SECURITY_POLICY, "sandbox")
        .header(CONTENT_DISPOSITION, format!("inline; filename*=UTF-8''{}", utf8_percent_encode(&file.name, NON_ALPHANUMERIC)))
        .header(ACCEPT_RANGES, "bytes");
    if is_head {
        return Ok(answer.header(CONTENT_LENGTH, file.size).body(Vec::new())?);
    }
    let asked = request.headers().get(RANGE).and_then(|range| range.to_str().ok());
    let Some(range) = asked.and_then(|asked| part(asked, file.size)) else {
        return Ok(answer.body(read(&file.source, 0..file.size).await?)?);
    };
    let says = format!("bytes {}-{}/{}", range.start, range.end - 1, file.size);
    Ok(answer.status(StatusCode::PARTIAL_CONTENT).header(CONTENT_RANGE, says).body(read(&file.source, range).await?)?)
}

/// What `Range` asks for. Nothing if that isn't in the file.
fn part(asked: &str, size: u64) -> Option<Range<u64>> {
    let (start, last) = asked.strip_prefix("bytes=")?.split_once('-')?;
    let start = start.parse().ok()?;
    let end = if last.is_empty() { start + PART } else { last.parse::<u64>().ok()?.checked_add(1)? };
    let range = start..end.min(size);
    (!range.is_empty()).then_some(range)
}

async fn about(session: &Session, id: &str, is_first: bool) -> Result<About> {
    if let Some(path) = items::known_place(session, id)
        && let Ok(meta) = tokio::fs::metadata(&path).await
        && meta.is_file()
    {
        let name = path.file_name().context("it has a name")?.to_string_lossy().into_owned();
        let kind = mime_guess::from_path(&path).first_or_octet_stream().to_string();
        return Ok(About { source: Source::Here(path), name, kind, size: meta.len() });
    }
    let known = session.reading.lock().expect("reading lock").clone().filter(|(last, _)| last == id && !is_first);
    let file = match known {
        Some((_, file)) => file,
        None => {
            let file = Arc::new(session.sdk.files().create_download_session(id.into(), None).await?);
            *session.reading.lock().expect("reading lock") = Some((id.into(), file.clone()));
            file
        }
    };
    Ok(About { name: file.file_name(), kind: file.mime_type(), size: file.file_size(), source: Source::Server(file) })
}

async fn read(source: &Source, range: Range<u64>) -> Result<Vec<u8>> {
    if range.is_empty() {
        return Ok(Vec::new());
    }
    match source {
        Source::Here(path) => {
            let mut file = tokio::fs::File::open(path).await?;
            file.seek(SeekFrom::Start(range.start)).await?;
            let mut content = Vec::new();
            file.take(range.end - range.start).read_to_end(&mut content).await?;
            Ok(content)
        }
        Source::Server(file) => Ok(file.read_range(range.start, range.end - 1).await?),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_some_requests_are_for_the_window() {
        let id = "a-B_1";
        for (method, path) in [
            (Method::POST, "/graphql".to_string()),
            (Method::GET, "/api/auth/clients".into()),
            (Method::GET, "/api/sync/roots".into()),
            (Method::GET, "/api/files/thumbnail".into()),
            (Method::GET, format!("/api/sync/roots/{id}/changes")),
            (Method::DELETE, format!("/api/auth/clients/{id}")),
            (Method::POST, format!("/api/auth/clients/{id}/test_push")),
        ] {
            assert!(is_allowed(&method, &path), "{method} {path}");
        }
        for (method, path) in [
            (Method::GET, "/graphql"),
            (Method::POST, "/api/auth/clients"),
            (Method::GET, "/api/auth/clients/a"),
            (Method::DELETE, "/api/auth/clients/"),
            (Method::DELETE, "/api/auth/clients/../me"),
            (Method::GET, "/api/sync/roots/../../auth/me/changes"),
            (Method::POST, "/api/files/token"),
        ] {
            assert!(!is_allowed(&method, path), "{method} {path}");
        }
    }

    #[test]
    fn a_frame_can_not_send_requests() {
        let from = |origin: Option<&str>| {
            let request = Request::builder().method("POST").uri("platrium://localhost/graphql");
            is_ours(&origin.map_or(Request::builder(), |origin| request.header(ORIGIN, origin)).body(Vec::new()).unwrap())
        };
        assert!(from(None) && from(Some("platrium://localhost")));
        for origin in ["null", "https://office.example", "platrium://other", "https://localhost"] {
            assert!(!from(Some(origin)), "{origin}");
        }
    }

    #[test]
    fn parts_of_a_file() {
        assert_eq!(part("bytes=0-3", 10), Some(0..4));
        assert_eq!(part("bytes=5-", 10), Some(5..10));
        assert_eq!(part("bytes=0-", PART * 2), Some(0..PART));
        assert_eq!(part("bytes=5-99", 10), Some(5..10));
        for wrong in ["bytes=10-", "bytes=3-1", "bytes=-5", "bytes=0-18446744073709551615", "lines=1-2"] {
            assert_eq!(part(wrong, 10), None, "{wrong}");
        }
    }
}
