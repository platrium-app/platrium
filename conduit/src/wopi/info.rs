//! CheckFileInfo: what an editor has to know about a file and its user.

use serde::Serialize;
use utoipa::ToSchema;

use crate::shared::lock::FileTokenInfo;

/// What an editor has to know about a file and its user.
#[derive(Serialize, ToSchema)]
#[serde(rename_all = "PascalCase")]
pub struct FileInfo {
    /// The name of the file.
    base_file_name: String,
    /// Whose drive the file is in. Not the ID that Platrium uses elsewhere, because WOPI allows
    /// letters and digits only.
    owner_id: String,
    /// Bytes.
    size: i64,
    /// Who the token acts as, written like `OwnerId`.
    user_id: String,
    user_friendly_name: String,
    /// The current version. Another one for every save.
    version: String,
    /// Whether the user may save.
    user_can_write: bool,
    read_only: bool,
    /// Always true: an editor can't make new files.
    user_can_not_write_relative: bool,
    supports_update: bool,
    supports_locks: bool,
    supports_get_lock: bool,
    /// Lock IDs can have 1024 characters.
    supports_extended_lock_length: bool,
}

impl From<FileTokenInfo> for FileInfo {
    fn from(f: FileTokenInfo) -> Self {
        Self {
            base_file_name: f.name,
            owner_id: identity(&f.owner_id),
            size: f.size,
            user_id: identity(&f.user_id),
            user_friendly_name: f.user_name,
            version: f.version_id,
            user_can_write: f.may_write,
            read_only: !f.may_write,
            user_can_not_write_relative: true,
            supports_update: true,
            supports_locks: true,
            supports_get_lock: true,
            supports_extended_lock_length: true,
        }
    }
}

/// An ID in letters and digits. Ours have `-` and `_` too, and leaving those out could make two
/// of them the same.
fn identity(id: &str) -> String {
    id.bytes().map(|b| format!("{b:02x}")).collect()
}
