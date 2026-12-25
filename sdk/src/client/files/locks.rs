//! Locks, which say that somebody works on a file. For Rust programs: the apps don't use them.

use platrium_restapi::apis::{Error, files_api};
use platrium_restapi::models;
pub use platrium_restapi::models::{FilesFileLock as FileLock, FilesFileTokenInfo as FileTokenInfo};

use super::upload::{Target, entry_of, single};
use super::{Api, UploadOptions, UploadResult, UploadSource};
use crate::errors::PlatriumError;

#[derive(Debug)]
pub enum LockError {
    /// The file doesn't have the expected lock, but this one, or none.
    Locked(Option<FileLock>),
    Failed(PlatriumError),
}

impl LockError {
    fn from_api<E: std::fmt::Debug>(e: Error<E>) -> Self {
        if let Error::ResponseError(r) = &e
            && r.status.as_u16() == 409
            && let Ok(conflict) = serde_json::from_str::<models::FilesFileLockConflict>(&r.content)
        {
            return Self::Locked(conflict.lock.map(|l| *l));
        }
        Self::Failed(PlatriumError::from_api(e))
    }
}

impl Api {
    /// What the file token of this client opens.
    pub async fn token_info(&self) -> Result<FileTokenInfo, PlatriumError> {
        files_api::file_token_describe(&self.0.api_config).await.map_err(PlatriumError::from_api)
    }

    /// A file's lock, if it has one.
    pub async fn lock(&self, file_id: &str) -> Result<Option<FileLock>, PlatriumError> {
        let found = files_api::file_locks_read(&self.0.api_config, file_id).await.map_err(PlatriumError::from_api)?;
        Ok(found.lock.map(|l| *l))
    }

    /// Locks a file for 30 minutes. `replaces` is the lock that the file must have now: the same
    /// ID renews it. Without it, the file must have no lock, or `lock_id` already. `holder` is
    /// what takes the lock, such as the name of an editor.
    pub async fn take_lock(&self, file_id: String, lock_id: String, replaces: Option<String>, holder: Option<String>) -> Result<(), LockError> {
        let request = models::FilesFileLockRequest { file_id, lock_id, replaces, holder };
        files_api::file_locks_take(&self.0.api_config, request).await.map_err(LockError::from_api)?;
        Ok(())
    }

    pub async fn release_lock(&self, file_id: &str, lock_id: &str) -> Result<(), LockError> {
        files_api::file_locks_release(&self.0.api_config, file_id, lock_id).await.map_err(LockError::from_api)
    }

    /// Uploads new content as the next version of a file whose lock you hold. What somebody else
    /// saved meanwhile stays in the history and is marked. Without the lock, nothing is saved and
    /// the call fails with `Conflict`.
    pub async fn upload_with_lock(&self, file_id: String, lock_id: String, source: &UploadSource) -> Result<UploadResult, PlatriumError> {
        let target = Target::Version { file_id, base_version_id: None, force: false, lock_id: Some(lock_id) };
        let inner = self.0.clone();
        single(inner.run_upload(target, vec![entry_of(source)], &UploadOptions::default()).await?)
    }
}
