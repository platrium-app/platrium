//! Errors, and the exit codes that scripts can tell them apart by.

use std::fmt::Display;

use platrium_sdk::errors::PlatriumError;

pub type Result<T> = std::result::Result<T, Error>;

#[derive(Debug)]
pub struct Error {
    pub message: String,
    pub exit: u8,
}

impl Error {
    pub fn new(message: impl Display) -> Self {
        Self { message: message.to_string(), exit: 1 }
    }

    /// The command can't be meant like this. It is the code of a mistyped option too.
    pub fn usage(message: impl Display) -> Self {
        Self { exit: 2, ..Self::new(message) }
    }

    /// Nobody is signed in, or the server doesn't take the token.
    pub fn signed_out(message: impl Display) -> Self {
        Self { exit: 3, ..Self::new(message) }
    }

    pub fn token_refused() -> Self {
        Self::signed_out("the server doesn't accept the token, sign in again with \"platrium login\"")
    }

    pub fn not_found(message: impl Display) -> Self {
        Self { exit: 4, ..Self::new(message) }
    }
}

impl Display for Error {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(&super::output::printable(&self.message))
    }
}

impl From<anyhow::Error> for Error {
    fn from(e: anyhow::Error) -> Self {
        match e.downcast::<PlatriumError>() {
            Ok(e) => e.into(),
            Err(e) => Self::new(format!("{e:#}")),
        }
    }
}

impl From<PlatriumError> for Error {
    fn from(e: PlatriumError) -> Self {
        match &e {
            PlatriumError::Unauthorized(_) => Self::token_refused(),
            PlatriumError::NotFound(_) => Self::not_found(reason(e.message())),
            _ => Self::new(reason(e.message())),
        }
    }
}

/// The SDK hands on the server's answer as it came, which is JSON with a message in it.
fn reason(answer: &str) -> String {
    let json = serde_json::from_str::<serde_json::Value>(answer).ok();
    json.and_then(|a| a["message"].as_str().map(str::to_string)).unwrap_or_else(|| answer.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn answers_of_the_server_are_readable() {
        let e = Error::from(PlatriumError::NotFound(r#"{"message":"no such folder"}"#.into()));
        assert_eq!((e.message.as_str(), e.exit), ("no such folder", 4));
        let e = Error::from(PlatriumError::ApiError("HTTP 502: bad gateway".into()));
        assert_eq!((e.message.as_str(), e.exit), ("HTTP 502: bad gateway", 1));
        assert_eq!(Error::from(PlatriumError::Unauthorized("{}".into())).exit, 3);
    }
}
