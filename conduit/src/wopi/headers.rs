//! WOPI's own headers, and how it answers when something went wrong.

use axum::http::{HeaderMap, HeaderName, HeaderValue, StatusCode, header};
use axum::response::{IntoResponse, Response};

use crate::shared::error::Error;
use crate::shared::lock::LockFailure;

pub const OVERRIDE: HeaderName = HeaderName::from_static("x-wopi-override");
pub const LOCK: HeaderName = HeaderName::from_static("x-wopi-lock");
pub const OLD_LOCK: HeaderName = HeaderName::from_static("x-wopi-oldlock");
pub const ITEM_VERSION: HeaderName = HeaderName::from_static("x-wopi-itemversion");
pub const MAX_EXPECTED_SIZE: HeaderName = HeaderName::from_static("x-wopi-maxexpectedsize");
const REQUESTING_APPLICATION: HeaderName = HeaderName::from_static("x-wopi-requestingapplication");

/// A header that says something.
pub fn value(headers: &HeaderMap, name: HeaderName) -> Option<String> {
    headers.get(name)?.to_str().ok().filter(|v| !v.is_empty()).map(str::to_string)
}

/// What the editor calls itself.
pub fn editor(headers: &HeaderMap) -> Option<String> {
    let name = value(headers, REQUESTING_APPLICATION).or_else(|| value(headers, header::USER_AGENT))?;
    Some(name.chars().take(255).collect())
}

pub enum Refusal {
    /// The file has another lock than the editor thinks, or none.
    Locked(Option<String>),
    /// The request has no `X-WOPI-Lock`.
    NoLock,
    TooLarge,
    Unsupported,
    Other(Error),
}

impl From<Error> for Refusal {
    fn from(e: Error) -> Self {
        Self::Other(e)
    }
}

impl From<LockFailure> for Refusal {
    fn from(e: LockFailure) -> Self {
        match e {
            LockFailure::Locked(lock) => Self::Locked(lock),
            LockFailure::Other(e) => Self::Other(e),
        }
    }
}

impl IntoResponse for Refusal {
    fn into_response(self) -> Response {
        match self {
            // An empty header says that there is no lock.
            Self::Locked(lock) => (StatusCode::CONFLICT, held(lock)).into_response(),
            Self::NoLock => StatusCode::BAD_REQUEST.into_response(),
            Self::TooLarge => StatusCode::PRECONDITION_FAILED.into_response(),
            Self::Unsupported => StatusCode::NOT_IMPLEMENTED.into_response(),
            Self::Other(e) => match e {
                Error::Unauthorized => StatusCode::UNAUTHORIZED,
                Error::NotFound => StatusCode::NOT_FOUND,
                Error::Conflict => StatusCode::CONFLICT,
                // The only thing about space that an editor knows.
                Error::StorageFull => StatusCode::PAYLOAD_TOO_LARGE,
                Error::Processing => StatusCode::SERVICE_UNAVAILABLE,
                Error::Refused => StatusCode::BAD_REQUEST,
                Error::NoLength => StatusCode::LENGTH_REQUIRED,
                Error::Encoded => StatusCode::UNSUPPORTED_MEDIA_TYPE,
                Error::CutShort => StatusCode::REQUEST_TIMEOUT,
                Error::Failed => StatusCode::INTERNAL_SERVER_ERROR,
            }
            .into_response(),
        }
    }
}

/// The header that tells an editor which lock the file has.
pub fn held(lock: Option<String>) -> [(HeaderName, HeaderValue); 1] {
    [(LOCK, lock.and_then(|l| l.parse().ok()).unwrap_or(HeaderValue::from_static("")))]
}
