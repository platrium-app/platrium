//! What can go wrong. Every part turns it into its own answers.

use platrium_sdk::errors::PlatriumError;

#[derive(Debug, PartialEq)]
pub enum Error {
    /// No file token, or one that has ended.
    Unauthorized,
    /// The file isn't there, or the token isn't for it. Nobody is told which.
    NotFound,
    /// The file has another version than the one that the request is about.
    Conflict,
    /// The drive or the organization has not enough space left.
    StorageFull,
    /// The storage is still taking the file in.
    Processing,
    /// The engine refused the request.
    Refused,
    /// A body whose length the client didn't say.
    NoLength,
    /// A body that isn't the file as it is.
    Encoded,
    /// The client stopped sending.
    CutShort,
    /// The engine or its storage failed. What they said is logged, and not passed on.
    Failed,
}

impl From<PlatriumError> for Error {
    fn from(e: PlatriumError) -> Self {
        match e {
            PlatriumError::Unauthorized(_) => Self::Unauthorized,
            PlatriumError::NotFound(_) | PlatriumError::Forbidden(_) => Self::NotFound,
            PlatriumError::Conflict(_) => Self::Conflict,
            PlatriumError::StorageFull(_) => Self::StorageFull,
            PlatriumError::Processing(_) => Self::Processing,
            PlatriumError::BadRequest(_) => Self::Refused,
            PlatriumError::ApiError(_) | PlatriumError::InternalError(_) => {
                eprintln!("error: {e}");
                Self::Failed
            }
        }
    }
}
