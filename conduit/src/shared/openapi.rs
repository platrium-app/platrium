//! Descriptions that every part's OpenAPI uses.

use utoipa::{IntoResponses, ToSchema};

/// What a file holds.
#[derive(ToSchema)]
#[schema(value_type = String, format = Binary)]
pub struct Content(#[allow(dead_code)] Vec<u8>);

/// Answers that any request with a token can get.
#[derive(IntoResponses)]
#[allow(dead_code)]
pub enum Refusals {
    /// No file token, or one that has ended.
    #[response(status = 401)]
    Unauthorized,
    /// There is no such file, or the token doesn't allow this.
    #[response(status = 404)]
    NotFound,
    /// The engine or storage failed.
    #[response(status = 502)]
    Failed,
    /// Too many requests at once.
    #[response(status = 503, headers(("Retry-After" = i32, description = "Seconds to wait.")))]
    Busy,
}
