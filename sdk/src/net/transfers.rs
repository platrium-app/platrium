use serde::{Deserialize, Serialize};

#[derive(Clone, Debug, Serialize, Deserialize, uniffi::Enum)]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
pub enum TransferDirection {
    Upload,
    Download,
}

#[derive(Clone, Debug, Serialize, Deserialize, uniffi::Enum)]
#[serde(tag = "type")]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
pub enum TransferMetadata {
    FileUploadEvent {
        folder_id: String,
        file_name: String,
    },

    /// Several files and folders uploaded together as one transfer.
    BatchUploadEvent {
        folder_id: String,
        /// What to call the transfer: the folder's name, or "12 files".
        label: String,
    },

    /// Several files and folders downloaded together as one transfer.
    BatchDownloadEvent {
        /// What to call the transfer: the folder's name, or "12 files".
        label: String,
    },

    /// New content for an existing file, uploaded as its next version.
    FileVersionUploadEvent {
        file_id: String,
        file_name: String,
    },

    FileDownloadEvent {
        file_id: String,
    },
    // Example of Future Transfer Type:
    // StaticAsset {
    //     asset_id: String,
    // },
}

#[derive(Clone, Debug, Serialize, Deserialize, uniffi::Enum)]
#[serde(tag = "type")]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
pub enum TransferStatus {
    Preparing,
    Transferring,
    Completed,
    Error { message: String },
    Cancelled,
}

#[derive(Clone, Debug, Serialize, Deserialize, uniffi::Record)]
#[serde(rename_all = "camelCase")]
#[cfg_attr(target_arch = "wasm32", derive(tsify::Tsify))]
#[cfg_attr(target_arch = "wasm32", tsify(into_wasm_abi, from_wasm_abi))]
pub struct NetTransferEvent {
    pub transfer_id: String,
    pub direction: TransferDirection,
    pub status: TransferStatus,
    pub bytes_transferred: u64,
    pub total_bytes: u64,
    /// How many files the transfer covers, and how many are finished. A single
    /// file is 1 of 1 once it completes.
    pub files_total: u32,
    pub files_done: u32,
    pub metadata: TransferMetadata,
}
