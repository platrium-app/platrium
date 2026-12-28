//! Keeps a picture of an account's files on this computer, follows the server's change feed, and
//! sends what is changed here. What shows the files to the system, such as FUSE, is a thin layer
//! on top.

mod cache;
mod disk;
#[cfg(test)]
mod disk_tests;
mod engine;
#[cfg(test)]
mod engine_tests;
mod files;
mod keeping;
mod names;
mod sending;
#[cfg(test)]
mod sending_tests;
mod server;
mod store;
#[cfg(test)]
mod testing;

pub use disk::Staged;
pub use engine::{Folders, Sync, Timing};
pub use files::Version;
pub use names::{clean, is_temporary, numbered};
pub use server::{Change, Changes, Item, Page, RemoteServer, Rights, Root, Server};
pub use keeping::Keeping;
pub use store::{Entry, Unsent, rescue_all, shown_path, unsent};

#[derive(Clone, Debug, PartialEq)]
pub enum Error {
    /// It doesn't exist, or the user can't reach it.
    Gone,
    /// The server doesn't take the token any more.
    SignedOut,
    /// The feed can't say what changed since a token, so everything has to be listed again.
    Expired,
    /// The server said no and will say so again, or would if it was asked.
    Refused(String),
    /// Something else has that name.
    Exists,
    /// A folder that is to go has something in it.
    NotEmpty,
    /// No item can have that name.
    Invalid,
    /// There is no room left on this computer.
    Full,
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
            Self::Exists => "there is something with that name",
            Self::NotEmpty => "the folder is not empty",
            Self::Full => "the disk is full",
            Self::Invalid => "that name is not allowed",
            Self::Refused(why) | Self::Failed(why) => why,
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
        if e.kind() == std::io::ErrorKind::StorageFull { Self::Full } else { Self::Failed(e.to_string()) }
    }
}
