//! What a token opens, and who works on it.

pub use platrium_sdk::client::files::FileTokenInfo;
use platrium_sdk::client::files::LockError;

use super::Engine;
use super::error::Error;

/// Why a lock could not be taken or released.
pub enum LockFailure {
    /// The file has another lock, or none.
    Locked(Option<String>),
    Other(Error),
}

impl From<LockError> for LockFailure {
    fn from(e: LockError) -> Self {
        match e {
            LockError::Locked(lock) => Self::Locked(lock.map(|l| l.lock_id)),
            LockError::Failed(e) => Self::Other(e.into()),
        }
    }
}

impl Engine {
    /// The file of the token, which must be the one that was asked for.
    pub async fn info(&self, id: &str) -> Result<FileTokenInfo, Error> {
        let info = self.0.token_info().await?;
        if info.file_id == id { Ok(info) } else { Err(Error::NotFound) }
    }

    /// The ID of the lock that a file has.
    pub async fn lock(&self, id: &str) -> Result<Option<String>, Error> {
        Ok(self.0.lock(id).await?.map(|l| l.lock_id))
    }

    /// See the SDK's `take_lock`.
    pub async fn take_lock(&self, id: String, lock: String, replaces: Option<String>, holder: Option<String>) -> Result<(), LockFailure> {
        Ok(self.0.take_lock(id, lock, replaces, holder).await?)
    }

    pub async fn release_lock(&self, id: &str, lock: &str) -> Result<(), LockFailure> {
        Ok(self.0.release_lock(id, lock).await?)
    }
}
