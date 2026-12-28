//! Keeps a picture of an account's files on this computer and follows the server's change feed.
//! What shows the files to the system, such as FUSE, is a thin layer on top.

#[cfg(unix)]
mod cache; // Windows keeps contents itself.
mod engine;
#[cfg(test)]
mod engine_tests;
mod names;
mod server;
mod store;

#[cfg(unix)]
pub use cache::{Cache, Reader};
pub use engine::Sync;
pub use names::clean;
pub use server::{Change, Changes, Item, Page, RemoteServer, Root, Server};
pub use store::Entry;

#[derive(Clone, Debug, PartialEq)]
pub enum Error {
    /// It doesn't exist, or the user can't reach it.
    Gone,
    /// The server doesn't take the token any more.
    SignedOut,
    /// The feed can't say what changed since a token, so everything has to be listed again.
    Expired,
    /// It may work later, for example when the server can be reached again.
    Failed(String),
}

pub type Result<T> = std::result::Result<T, Error>;

impl std::fmt::Display for Error {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str(match self {
            Self::Gone => "it is not there",
            Self::SignedOut => "the server doesn't accept the token any more",
            Self::Expired => "the token of the feed is too old",
            Self::Failed(why) => why,
        })
    }
}

impl std::error::Error for Error {}

impl From<rusqlite::Error> for Error {
    fn from(e: rusqlite::Error) -> Self {
        Self::Failed(format!("the database: {e}"))
    }
}

impl From<std::io::Error> for Error {
    fn from(e: std::io::Error) -> Self {
        Self::Failed(e.to_string())
    }
}
