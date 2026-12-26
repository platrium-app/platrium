use platrium_restapi::apis::Error;

#[derive(Debug, uniffi::Error)]
pub enum PlatriumError {
    /// The server rejected the credentials (HTTP 401): the token is missing, revoked or expired.
    Unauthorized(String),
    /// The server rejected the request (HTTP 400), e.g. an invalid or already-used authorization code.
    BadRequest(String),
    /// The caller may not do this (HTTP 403, or the server's refusal of one entry of a batch).
    Forbidden(String),
    /// The item is missing, or not visible to the caller (HTTP 404).
    NotFound(String),
    /// The change lost a race (HTTP 409): the file has a newer version than the upload was based on.
    /// Nothing was written. Chunks already sent stay on the server, so retrying is cheap: upload as a
    /// new file, or start over from the newer version, or overwrite to replace whatever is current.
    Conflict(String),
    /// The drive, or the whole organization, has not enough space left (HTTP 507). The same upload
    /// fails again until somebody frees space or raises the limit.
    StorageFull(String),
    /// The file was uploaded so recently that the storage is still taking it in. Try again in a moment.
    Processing(String),
    ApiError(String),
    InternalError(String),
}

impl PlatriumError {
    /// The variant's name, which JavaScript callers see as `error.name`.
    pub fn kind(&self) -> &'static str {
        match self {
            PlatriumError::Unauthorized(_) => "Unauthorized",
            PlatriumError::BadRequest(_) => "BadRequest",
            PlatriumError::Forbidden(_) => "Forbidden",
            PlatriumError::NotFound(_) => "NotFound",
            PlatriumError::Conflict(_) => "Conflict",
            PlatriumError::StorageFull(_) => "StorageFull",
            PlatriumError::Processing(_) => "Processing",
            PlatriumError::ApiError(_) => "ApiError",
            PlatriumError::InternalError(_) => "InternalError",
        }
    }

    /// The message without the variant prefix that `Display` adds.
    pub fn message(&self) -> &str {
        match self {
            PlatriumError::Unauthorized(m)
            | PlatriumError::BadRequest(m)
            | PlatriumError::Forbidden(m)
            | PlatriumError::NotFound(m)
            | PlatriumError::Conflict(m)
            | PlatriumError::StorageFull(m)
            | PlatriumError::Processing(m)
            | PlatriumError::ApiError(m)
            | PlatriumError::InternalError(m) => m,
        }
    }

    /// Maps a generated-client error onto the SDK's error type, keeping the HTTP
    /// statuses apps need to react to.
    pub(crate) fn from_api<E: std::fmt::Debug>(err: Error<E>) -> Self {
        match err {
            Error::ResponseError(resp) => match resp.status.as_u16() {
                401 => PlatriumError::Unauthorized(resp.content),
                400 => PlatriumError::BadRequest(resp.content),
                403 => PlatriumError::Forbidden(resp.content),
                404 => PlatriumError::NotFound(resp.content),
                409 => PlatriumError::Conflict(resp.content),
                507 => PlatriumError::StorageFull(resp.content),
                _ => PlatriumError::ApiError(format!("HTTP {}: {}", resp.status, resp.content)),
            },
            other => PlatriumError::ApiError(other.to_string()),
        }
    }
}

impl std::fmt::Display for PlatriumError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            PlatriumError::Unauthorized(msg) => write!(f, "Unauthorized: {}", msg),
            PlatriumError::BadRequest(msg) => write!(f, "Bad Request: {}", msg),
            PlatriumError::Forbidden(msg) => write!(f, "Forbidden: {}", msg),
            PlatriumError::NotFound(msg) => write!(f, "Not Found: {}", msg),
            PlatriumError::Conflict(msg) => write!(f, "Conflict: {}", msg),
            PlatriumError::StorageFull(msg) => write!(f, "Storage Full: {}", msg),
            PlatriumError::Processing(msg) => write!(f, "Processing: {}", msg),
            PlatriumError::ApiError(msg) => write!(f, "API Error: {}", msg),
            PlatriumError::InternalError(msg) => write!(f, "Internal Error: {}", msg),
        }
    }
}

impl std::error::Error for PlatriumError {}

/// Rejected promises carry a real `Error` whose `name` is the variant, so a caller can
/// tell a conflict from a failure with `err.name === "Conflict"`.
#[cfg(target_arch = "wasm32")]
impl From<PlatriumError> for wasm_bindgen::JsValue {
    fn from(err: PlatriumError) -> Self {
        let js = js_sys::Error::new(err.message());
        js.set_name(err.kind());
        js.into()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use platrium_restapi::apis::ResponseContent;
    use reqwest::StatusCode;

    fn response(status: u16, body: &str) -> Error<()> {
        Error::ResponseError(ResponseContent {
            status: StatusCode::from_u16(status).unwrap(),
            content: body.to_string(),
            entity: None,
        })
    }

    #[test]
    fn statuses_map_to_typed_errors() {
        assert!(matches!(PlatriumError::from_api(response(401, "x")), PlatriumError::Unauthorized(_)));
        assert!(matches!(PlatriumError::from_api(response(400, "x")), PlatriumError::BadRequest(_)));
        assert!(matches!(PlatriumError::from_api(response(500, "x")), PlatriumError::ApiError(_)));
        assert!(matches!(PlatriumError::from_api(response(403, "x")), PlatriumError::Forbidden(_)));
        assert!(matches!(PlatriumError::from_api(response(404, "x")), PlatriumError::NotFound(_)));
        assert!(matches!(PlatriumError::from_api(response(507, "x")), PlatriumError::StorageFull(_)));
        match PlatriumError::from_api(response(409, r#"{"message":"the file changed"}"#)) {
            PlatriumError::Conflict(m) => assert!(m.contains("the file changed"), "{m}"),
            other => panic!("{other:?}"),
        }
    }

    #[test]
    fn kind_and_message_are_stable_for_callers() {
        let e = PlatriumError::Conflict("moved on".into());
        assert_eq!((e.kind(), e.message()), ("Conflict", "moved on"));
        assert_eq!(e.to_string(), "Conflict: moved on");
    }
}
