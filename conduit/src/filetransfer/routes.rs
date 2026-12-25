//! `GET`, `HEAD` and `PUT /file/{id}`.

use axum::Router;
use axum::body::Body;
use axum::extract::{Path, Request, State};
use axum::http::{HeaderValue, Method, StatusCode, header};
use axum::response::{IntoResponse, Response};
use axum::routing::get;

use super::headers::{self, Range};
use crate::shared::Shared;
use crate::shared::error::Error;
use crate::shared::upload::{self, Base};

pub fn router() -> Router<Shared> {
    Router::new().route("/file/{id}", get(download).put(save))
}

/// An answer that isn't a file.
fn say(status: StatusCode, message: &str) -> Response {
    (status, format!("{message}\n")).into_response()
}

/// How this part answers when something went wrong.
struct Failed(Error);

impl From<Error> for Failed {
    fn from(e: Error) -> Self {
        Self(e)
    }
}

impl IntoResponse for Failed {
    fn into_response(self) -> Response {
        match self.0 {
            Error::Unauthorized => {
                let mut response = say(StatusCode::UNAUTHORIZED, "send a file token that has not ended");
                response.headers_mut().insert(header::WWW_AUTHENTICATE, HeaderValue::from_static("Bearer"));
                response
            }
            Error::NotFound => say(StatusCode::NOT_FOUND, "there is no such file"),
            Error::Conflict => say(StatusCode::CONFLICT, "the file has a newer version"),
            Error::Refused => say(StatusCode::BAD_REQUEST, "the request was refused"),
            Error::CutShort => say(StatusCode::REQUEST_TIMEOUT, "the file did not arrive"),
            Error::Failed => say(StatusCode::BAD_GATEWAY, "the file could not be transferred"),
        }
    }
}

async fn download(State(shared): State<Shared>, Path(id): Path<String>, request: Request) -> Result<Response, Failed> {
    let sent = request.headers();
    let file = shared.engine(sent, request.uri().query())?.open(id).await?;
    let (size, etag) = (file.size, headers::etag(&file.version));

    let mut response = Response::new(Body::empty());
    let h = response.headers_mut();
    // Files come from anyone. A browser must save them, not run them.
    h.insert(header::CONTENT_DISPOSITION, headers::content_disposition(&file.name));
    h.insert(header::CONTENT_SECURITY_POLICY, HeaderValue::from_static("sandbox"));
    h.insert(header::X_CONTENT_TYPE_OPTIONS, HeaderValue::from_static("nosniff"));
    h.insert(header::CONTENT_TYPE, file.mime_type.parse().unwrap_or(HeaderValue::from_static("application/octet-stream")));
    h.insert(header::REFERRER_POLICY, HeaderValue::from_static("no-referrer"));
    h.insert(header::CACHE_CONTROL, HeaderValue::from_static("private, no-cache"));
    h.insert(header::ACCEPT_RANGES, HeaderValue::from_static("bytes"));
    if let Ok(etag) = etag.parse() {
        h.insert(header::ETAG, etag);
    }

    if headers::none_match(sent, &etag) {
        *response.status_mut() = StatusCode::NOT_MODIFIED;
        return Ok(response);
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
            return Ok(refused);
        }
    };
    response.headers_mut().insert(header::CONTENT_LENGTH, length.into());
    if !head {
        *response.body_mut() = file.content(from, length);
    }
    Ok(response)
}

async fn save(State(shared): State<Shared>, Path(id): Path<String>, request: Request) -> Result<Response, Failed> {
    let sent = request.headers();
    let engine = shared.engine(sent, request.uri().query())?;
    let Some(size) = upload::length(sent) else { return Ok(say(StatusCode::LENGTH_REQUIRED, "send the length of the file")) };
    if sent.contains_key(header::CONTENT_RANGE) {
        return Ok(say(StatusCode::BAD_REQUEST, "send the whole file"));
    }
    if sent.contains_key(header::CONTENT_ENCODING) {
        return Ok(say(StatusCode::UNSUPPORTED_MEDIA_TYPE, "send the file as it is, without a content encoding"));
    }
    if sent.contains_key(header::IF_NONE_MATCH) {
        return Ok(say(StatusCode::PRECONDITION_FAILED, "only files that exist can be saved"));
    }
    let base = match sent.get(header::IF_MATCH).map(|v| v.to_str().unwrap_or_default().trim()) {
        None | Some("*") => Base::Unknown,
        Some(tag) => match tag.strip_prefix('"').and_then(|t| t.strip_suffix('"')) {
            Some(version) if !version.is_empty() && !version.contains('"') => Base::Version(version.to_string()),
            _ => return Ok(say(StatusCode::BAD_REQUEST, "If-Match takes one ETag")),
        },
    };

    let version = engine.save(id, base, size, request.into_body()).await?;
    let mut response = StatusCode::NO_CONTENT.into_response();
    if let Ok(etag) = headers::etag(&version).parse() {
        response.headers_mut().insert(header::ETAG, etag);
    }
    Ok(response)
}
