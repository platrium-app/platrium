//! What Conduit answers. Every request gets a client of its own for the token it came with, and
//! everything about it is gone when it ends.

use std::future::Future;
use std::pin::Pin;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::task::{Context, Poll, ready};
use std::time::{Duration, Instant};

use axum::Router;
use axum::body::Body;
use axum::extract::{Path, Request, State};
use axum::http::{HeaderMap, HeaderValue, Method, StatusCode, header};
use axum::middleware::{self, Next};
use axum::response::{IntoResponse, Response};
use axum::routing::get;
use bytes::Bytes;
use futures::{Stream, StreamExt};
use http_body::{Body as HttpBody, Frame, SizeHint};
use platrium_sdk::client::files::{Api, DownloadDestination, UploadSource};
use platrium_sdk::client::{Limits, PlatriumClient};
use platrium_sdk::errors::PlatriumError;
use tokio::sync::{OwnedSemaphorePermit, Semaphore};
use tokio::task::JoinHandle;

use crate::headers::{self, Range};
use crate::{STALLED, Settings};

/// How much of a file is given to the connection at a time.
const PIECE: usize = 64 * 1024;

#[derive(Clone)]
struct Conduit {
    client: PlatriumClient,
    requests: Arc<Semaphore>,
}

pub fn router(settings: &Settings) -> Result<Router, PlatriumError> {
    let limits = Limits {
        transfers: settings.max_transfers,
        download_window: settings.chunks_ahead,
        upload_window: settings.chunks_ahead,
        ..Limits::default()
    };
    let conduit = Conduit {
        client: PlatriumClient::with_limits(&format!("{}/api", settings.engine_url.trim_end_matches('/')), limits)?,
        requests: Arc::new(Semaphore::new(settings.max_requests)),
    };
    Ok(Router::new()
        .route("/file/{id}", get(download).put(upload))
        .route_layer(middleware::from_fn_with_state(conduit.clone(), admit))
        .route("/health", get("ok"))
        .with_state(conduit))
}

/// An answer that isn't a file.
fn say(status: StatusCode, message: &str) -> Response {
    (status, format!("{message}\n")).into_response()
}

fn unauthorized() -> Response {
    let mut response = say(StatusCode::UNAUTHORIZED, "send a file token that has not ended");
    response.headers_mut().insert(header::WWW_AUTHENTICATE, HeaderValue::from_static("Bearer"));
    response
}

/// What went wrong, without what the engine or storage said about it. A file that isn't there and
/// one that the token isn't for look the same.
fn failed(e: PlatriumError) -> Response {
    match e {
        PlatriumError::Unauthorized(_) => unauthorized(),
        PlatriumError::NotFound(_) | PlatriumError::Forbidden(_) => say(StatusCode::NOT_FOUND, "there is no such file"),
        PlatriumError::Conflict(_) => say(StatusCode::CONFLICT, "the file has a newer version"),
        PlatriumError::BadRequest(_) => say(StatusCode::BAD_REQUEST, "the request was refused"),
        PlatriumError::ApiError(_) | PlatriumError::InternalError(_) => {
            eprintln!("error: {e}");
            say(StatusCode::BAD_GATEWAY, "the file could not be transferred")
        }
    }
}

// ---------------------------------------------------------------------------
// Every request
// ---------------------------------------------------------------------------

/// Limits how many requests run at once, since each holds chunks in memory, and logs them.
async fn admit(State(conduit): State<Conduit>, request: Request, next: Next) -> Response {
    let mut served = Served {
        // Not the query, which may hold a token.
        what: format!("{} {}", request.method(), request.uri().path()),
        status: None,
        bytes: 0,
        since: Instant::now(),
        _permit: None,
    };
    let response = match conduit.requests.try_acquire_owned() {
        Ok(permit) => {
            served._permit = Some(permit);
            next.run(request).await
        }
        Err(_) => {
            let mut busy = say(StatusCode::SERVICE_UNAVAILABLE, "too many transfers, try again soon");
            busy.headers_mut().insert(header::RETRY_AFTER, HeaderValue::from_static("5"));
            busy
        }
    };
    served.status = Some(response.status());
    response.map(|body| Body::new(Tracked { body, served }))
}

/// A request until the last byte of its answer is on its way, or its client is gone.
struct Served {
    what: String,
    status: Option<StatusCode>,
    bytes: u64,
    since: Instant,
    _permit: Option<OwnedSemaphorePermit>,
}

impl Drop for Served {
    fn drop(&mut self) {
        let status = self.status.map_or("dropped".to_string(), |s| s.as_u16().to_string());
        println!("{} {status} {} bytes {} ms", self.what, self.bytes, self.since.elapsed().as_millis());
    }
}

struct Tracked {
    body: Body,
    served: Served,
}

impl HttpBody for Tracked {
    type Data = Bytes;
    type Error = axum::Error;

    fn poll_frame(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<Option<Result<Frame<Bytes>, axum::Error>>> {
        let frame = ready!(Pin::new(&mut self.body).poll_frame(cx));
        if let Some(Ok(frame)) = &frame {
            self.served.bytes += frame.data_ref().map_or(0, |d| d.len() as u64);
        }
        Poll::Ready(frame)
    }

    fn is_end_stream(&self) -> bool {
        self.body.is_end_stream()
    }

    fn size_hint(&self) -> SizeHint {
        self.body.size_hint()
    }
}

impl Conduit {
    /// The engine's API as whoever sent the request, on one file.
    fn api(&self, headers: &HeaderMap, query: Option<&str>) -> Option<Api> {
        let token = headers::file_token(headers, query)?;
        Some(self.client.for_token(&token).ok()?.files())
    }
}

// ---------------------------------------------------------------------------
// GET and HEAD
// ---------------------------------------------------------------------------

async fn download(State(conduit): State<Conduit>, Path(id): Path<String>, request: Request) -> Response {
    let sent = request.headers();
    let Some(api) = conduit.api(sent, request.uri().query()) else { return unauthorized() };
    let session = match api.create_download_session(id, None).await {
        Ok(session) => session,
        Err(e) => return failed(e),
    };
    let (size, etag) = (session.file_size(), headers::etag(&session.version_id()));

    let mut response = Response::new(Body::empty());
    let h = response.headers_mut();
    // Files come from anyone. A browser must save them, not run them.
    h.insert(header::CONTENT_DISPOSITION, headers::content_disposition(&session.file_name()));
    h.insert(header::CONTENT_SECURITY_POLICY, HeaderValue::from_static("sandbox"));
    h.insert(header::X_CONTENT_TYPE_OPTIONS, HeaderValue::from_static("nosniff"));
    h.insert(header::CONTENT_TYPE, session.mime_type().parse().unwrap_or(HeaderValue::from_static("application/octet-stream")));
    h.insert(header::REFERRER_POLICY, HeaderValue::from_static("no-referrer"));
    h.insert(header::CACHE_CONTROL, HeaderValue::from_static("private, no-cache"));
    h.insert(header::ACCEPT_RANGES, HeaderValue::from_static("bytes"));
    if let Ok(etag) = etag.parse() {
        h.insert(header::ETAG, etag);
    }

    if headers::none_match(sent, &etag) {
        *response.status_mut() = StatusCode::NOT_MODIFIED;
        return response;
    }
    // Ranges are for GET only.
    let head = request.method() == Method::HEAD;
    let range = if head { Range::Whole } else { headers::range(sent, size, &etag) };
    let (from, length) = match range {
        Range::Whole => (0, size),
        Range::Part(first, last) => {
            *response.status_mut() = StatusCode::PARTIAL_CONTENT;
            response.headers_mut().insert(header::CONTENT_RANGE, format!("bytes {first}-{last}/{size}").parse().expect("digits"));
            (first, last - first + 1)
        }
        Range::Unsatisfiable => {
            let mut refused = say(StatusCode::RANGE_NOT_SATISFIABLE, "the file is shorter than that");
            refused.headers_mut().insert(header::CONTENT_RANGE, format!("bytes */{size}").parse().expect("digits"));
            return refused;
        }
    };
    response.headers_mut().insert(header::CONTENT_LENGTH, length.into());
    if !head && length > 0 {
        let (destination, content) = DownloadDestination::stream();
        let task = tokio::spawn(async move { session.stream_range_to(&destination, from, from + length - 1).await });
        *response.body_mut() = Body::from_stream(Download { content, piece: Bytes::new(), task, over: false });
    }
    response
}

/// The content of a file on its way out. Dropping it stops the download.
struct Download<S> {
    content: S,
    piece: Bytes,
    task: JoinHandle<Result<(), PlatriumError>>,
    over: bool,
}

impl<S: Stream<Item = Bytes> + Unpin> Stream for Download<S> {
    type Item = Result<Bytes, &'static str>;

    fn poll_next(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<Option<Self::Item>> {
        if self.over {
            return Poll::Ready(None);
        }
        if self.piece.is_empty() {
            match ready!(self.content.poll_next_unpin(cx)) {
                Some(chunk) => self.piece = chunk,
                None => {
                    // An error here cuts the connection, so the client knows that something is missing.
                    let result = ready!(Pin::new(&mut self.task).poll(cx));
                    self.over = true;
                    return Poll::Ready(match result {
                        Ok(Ok(())) => None,
                        Ok(Err(e)) => {
                            eprintln!("error: {e}");
                            Some(Err("the download failed"))
                        }
                        Err(_) => Some(Err("the download stopped")),
                    });
                }
            }
        }
        let n = self.piece.len().min(PIECE);
        Poll::Ready(Some(Ok(self.piece.split_to(n))))
    }
}

impl<S> Drop for Download<S> {
    fn drop(&mut self) {
        self.task.abort();
    }
}

// ---------------------------------------------------------------------------
// PUT
// ---------------------------------------------------------------------------

async fn upload(State(conduit): State<Conduit>, Path(id): Path<String>, request: Request) -> Response {
    let sent = request.headers();
    let Some(api) = conduit.api(sent, request.uri().query()) else { return unauthorized() };
    let length = sent.get(header::CONTENT_LENGTH).and_then(|v| v.to_str().ok()).and_then(|v| v.parse::<u64>().ok());
    let Some(size) = length else { return say(StatusCode::LENGTH_REQUIRED, "send the length of the file") };
    if sent.contains_key(header::CONTENT_RANGE) {
        return say(StatusCode::BAD_REQUEST, "send the whole file");
    }
    if sent.contains_key(header::CONTENT_ENCODING) {
        return say(StatusCode::UNSUPPORTED_MEDIA_TYPE, "send the file as it is, without a content encoding");
    }
    if sent.contains_key(header::IF_NONE_MATCH) {
        return say(StatusCode::PRECONDITION_FAILED, "only files that exist can be saved");
    }
    // The version the new content was made from.
    let base = match sent.get(header::IF_MATCH).map(|v| v.to_str().unwrap_or_default().trim().to_string()) {
        None => None,
        Some(tag) if tag == "*" => None,
        Some(tag) => match tag.strip_prefix('"').and_then(|t| t.strip_suffix('"')) {
            Some(version) if !version.is_empty() && !version.contains('"') => Some(version.to_string()),
            _ => return say(StatusCode::BAD_REQUEST, "If-Match takes one ETag"),
        },
    };

    let cut_short = Arc::new(AtomicBool::new(false));
    let source = UploadSource::from_stream(String::new(), size, received(request.into_body(), cut_short.clone()));
    let saved = match base {
        Some(version) => api.upload_version(id, version, &source, None).await,
        None => api.overwrite(id, &source, None, None).await,
    };
    match saved {
        Ok(saved) => {
            let mut response = StatusCode::NO_CONTENT.into_response();
            if let Ok(etag) = headers::etag(&saved.version_id).parse() {
                response.headers_mut().insert(header::ETAG, etag);
            }
            response
        }
        Err(_) if cut_short.load(Ordering::Relaxed) => say(StatusCode::REQUEST_TIMEOUT, "the file did not arrive"),
        Err(e) => failed(e),
    }
}

/// What the client sends. A client that sends nothing for a while is given up on.
fn received(body: Body, cut_short: Arc<AtomicBool>) -> impl Stream<Item = Result<Bytes, &'static str>> + Send + 'static {
    futures::stream::unfold(Some(body.into_data_stream()), move |body| {
        let cut_short = cut_short.clone();
        async move {
            let mut body = body?;
            let problem = match tokio::time::timeout(STALLED, body.next()).await {
                Ok(None) => return None,
                Ok(Some(Ok(bytes))) => return Some((Ok(bytes), Some(body))),
                Ok(Some(Err(_))) => "the client stopped sending",
                Err(_) => "the client sent nothing for too long",
            };
            cut_short.store(true, Ordering::Relaxed);
            Some((Err(problem), None))
        }
    })
}

/// How long requests may go on after Conduit was asked to stop.
pub const LAST_TRANSFERS: Duration = Duration::from_secs(30);
