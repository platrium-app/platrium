//! `GET`, `HEAD` and `PUT /file/{id}`.

use axum::body::Body;
use axum::extract::{Path, Request, State};
use axum::http::{HeaderValue, Method, StatusCode, header};
use axum::response::{IntoResponse, Response};
use utoipa_axum::router::OpenApiRouter;
use utoipa_axum::routes;

use super::headers::{self, Range};
use crate::shared::Shared;
use crate::shared::error::Error;
use crate::shared::openapi::{Content, Refusals};
use crate::shared::upload::{self, Base};

pub fn router() -> OpenApiRouter<Shared> {
    OpenApiRouter::new().routes(routes!(download, info, save))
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

/// Download a file
///
/// Sends the current version of a file, or one range of it. Browsers save it and never show it.
#[utoipa::path(
    get,
    path = "/file/{id}",
    tag = "Files",
    operation_id = "download",
    params(
        ("id" = String, Path, description = "The file of the token."),
        ("Range" = Option<String>, Header, description = "One range of bytes, such as `bytes=0-99`. Several at once are ignored."),
        ("If-Range" = Option<String>, Header, description = "The `ETag` that the range belongs to. If another version is current, the whole file is sent."),
        ("If-None-Match" = Option<String>, Header, description = "`ETag`s that you have already."),
    ),
    responses(
        (status = 200, description = "The whole file.", body = inline(Content), content_type = "application/octet-stream", headers(
            ("ETag" = String, description = "The ID of the version, in quotes."),
            ("Content-Disposition" = String, description = "The name of the file."),
        )),
        (status = 206, description = "The range.", body = inline(Content), content_type = "application/octet-stream", headers(("Content-Range" = String))),
        (status = 304, description = "You have the current version."),
        (status = 416, description = "The range starts after the end of the file.", headers(("Content-Range" = String, description = "The size of the file."))),
        Refusals,
    ),
)]
async fn download(shared: State<Shared>, id: Path<String>, request: Request) -> Result<Response, Failed> {
    read(shared, id, request).await
}

/// Look at a file
///
/// The headers of a download, without the content.
#[utoipa::path(
    head,
    path = "/file/{id}",
    tag = "Files",
    operation_id = "info",
    params(("id" = String, Path, description = "The file of the token.")),
    responses(
        (status = 200, description = "The file is there.", headers(
            ("ETag" = String, description = "The ID of the version, in quotes."),
            ("Content-Length" = i64, description = "The size of the file."),
            ("Content-Type" = String),
            ("Content-Disposition" = String, description = "The name of the file."),
        )),
        Refusals,
    ),
)]
async fn info(shared: State<Shared>, id: Path<String>, request: Request) -> Result<Response, Failed> {
    read(shared, id, request).await
}

async fn read(State(shared): State<Shared>, Path(id): Path<String>, request: Request) -> Result<Response, Failed> {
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

/// Save a new version
///
/// Saves the body as the next version of a file that exists. If it breaks off, nothing is saved.
#[utoipa::path(
    put,
    path = "/file/{id}",
    tag = "Files",
    operation_id = "save",
    params(
        ("id" = String, Path, description = "The file of the token. The token must allow writing."),
        ("Content-Length" = i64, Header, description = "The size of the file."),
        ("If-Match" = Option<String>, Header, description = "The `ETag` that the new content was made from. Without it, whatever is current is replaced and stays in the history."),
    ),
    request_body(content = inline(Content), content_type = "application/octet-stream", description = "The whole file."),
    responses(
        (status = 204, description = "Saved.", headers(("ETag" = String, description = "The ID of the new version, in quotes."))),
        (status = 400, description = "A part of a file, or an `If-Match` that isn't one `ETag`."),
        (status = 408, description = "The body stopped arriving."),
        (status = 409, description = "The file has a newer version than the one in `If-Match`."),
        (status = 411, description = "No `Content-Length`."),
        (status = 412, description = "`If-None-Match` was sent. Only files that exist can be saved."),
        (status = 415, description = "The body has a content encoding."),
        Refusals,
    ),
)]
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
