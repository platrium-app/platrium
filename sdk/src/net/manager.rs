use crate::net::transfers::*;
use std::collections::HashMap;
use std::sync::{Arc, Mutex, MutexGuard};
use tokio::sync::{Semaphore, SemaphorePermit, broadcast};
use tokio_util::sync::CancellationToken;

/// How much the transfers of a client do at once. The default is what the apps use. A program
/// that serves many people sets its own.
#[derive(Clone, Debug)]
pub struct Limits {
    /// Chunks being sent or fetched, over all transfers.
    pub transfers: usize,
    /// Chunks being hashed, over all uploads. Each is 4 MiB of memory.
    pub hashes: usize,
    /// Chunks that one download holds or fetches ahead of what was written.
    pub download_window: usize,
    /// Chunks that one upload from a stream keeps in memory at a time.
    pub upload_window: usize,
}

impl Default for Limits {
    fn default() -> Self {
        Self { transfers: 5, hashes: 5, download_window: if cfg!(test) { 3 } else { 8 }, upload_window: 2 }
    }
}

struct TransferState {
    /// Tells apart two transfers that used the same ID one after the other.
    serial: u64,
    direction: TransferDirection,
    status: TransferStatus,
    bytes_transferred: u64,
    total_bytes: u64,
    files_total: u32,
    files_done: u32,
    metadata: TransferMetadata,
    cancel: CancellationToken,
}

#[derive(Default)]
struct ActiveTransfers {
    by_id: HashMap<String, TransferState>,
    started: u64,
}

pub(crate) struct NetworkTransferManager {
    pub(crate) limits: Limits,
    io_semaphore: Semaphore,
    #[cfg(not(target_arch = "wasm32"))]
    pub(crate) hash_semaphore: Arc<Semaphore>,
    transfer_events: broadcast::Sender<NetTransferEvent>,
    active_transfers: Mutex<ActiveTransfers>,
}

/// A transfer that is running. If it is dropped before it completed or failed, which happens
/// when the caller stops waiting for it, it counts as cancelled.
pub(crate) struct Transfer {
    manager: Arc<NetworkTransferManager>,
    id: String,
    serial: u64,
    pub(crate) cancel: CancellationToken,
}

impl Drop for Transfer {
    fn drop(&mut self) {
        self.manager.abandon_transfer(&self.id, self.serial);
    }
}

const TAG: &str = "NetworkTransferManager";
impl NetworkTransferManager {
    pub(crate) fn new(limits: Limits) -> Self {
        let (transfer_events, _) = broadcast::channel(1024);
        Self {
            io_semaphore: Semaphore::new(limits.transfers),
            #[cfg(not(target_arch = "wasm32"))]
            hash_semaphore: Arc::new(Semaphore::new(limits.hashes)),
            limits,
            transfer_events,
            active_transfers: Mutex::default(),
        }
    }

    fn active(&self) -> MutexGuard<'_, ActiveTransfers> {
        self.active_transfers.lock().expect("transfers lock")
    }

    /// Request a slot to perform a chunk transfer. This enforces the global concurrency limit.
    pub(crate) async fn acquire_slot(&self) -> SemaphorePermit<'_> {
        self.io_semaphore
            .acquire()
            .await
            .expect("Semaphore closed unexpectedly")
    }

    pub(crate) fn subscribe_events(&self) -> broadcast::Receiver<NetTransferEvent> {
        self.transfer_events.subscribe()
    }

    /// Initializes a new transfer of one file (Preparing state)
    pub(crate) fn init_transfer(
        self: &Arc<Self>,
        transfer_id: &str,
        direction: TransferDirection,
        total_bytes: u64,
        metadata: TransferMetadata,
    ) -> Transfer {
        self.init_batch_transfer(transfer_id, direction, total_bytes, 1, metadata)
    }

    /// Initializes a new transfer covering `files_total` files (Preparing state)
    pub(crate) fn init_batch_transfer(
        self: &Arc<Self>,
        transfer_id: &str,
        direction: TransferDirection,
        total_bytes: u64,
        files_total: u32,
        metadata: TransferMetadata,
    ) -> Transfer {
        let cancel = CancellationToken::new();
        log::debug!(target: TAG, "Init Transfer: ID {} ({} bytes, {} files)", transfer_id, total_bytes, files_total);

        let mut active = self.active();
        active.started += 1;
        let serial = active.started;
        let state = TransferState {
            serial,
            direction,
            status: TransferStatus::Preparing,
            bytes_transferred: 0,
            total_bytes,
            files_total,
            files_done: 0,
            metadata,
            cancel: cancel.clone(),
        };
        self.emit(transfer_id, &state);
        active.by_id.insert(transfer_id.to_string(), state);
        Transfer { manager: self.clone(), id: transfer_id.to_string(), serial, cancel }
    }

    fn emit(&self, transfer_id: &str, state: &TransferState) {
        let _ = self.transfer_events.send(NetTransferEvent {
            transfer_id: transfer_id.to_string(),
            direction: state.direction.clone(),
            status: state.status.clone(),
            bytes_transferred: state.bytes_transferred,
            total_bytes: state.total_bytes,
            files_total: state.files_total,
            files_done: state.files_done,
            metadata: state.metadata.clone(),
        });
    }

    /// Changes a transfer, if it is still running, and emits an event.
    fn update(&self, transfer_id: &str, change: impl FnOnce(&mut TransferState)) {
        if let Some(state) = self.active().by_id.get_mut(transfer_id) {
            change(state);
            self.emit(transfer_id, state);
        }
    }

    /// Ends a transfer, if it is still running, and emits an event.
    fn end(&self, transfer_id: &str, change: impl FnOnce(&mut TransferState)) {
        let mut active = self.active();
        if let Some(mut state) = active.by_id.remove(transfer_id) {
            change(&mut state);
            self.emit(transfer_id, &state);
        }
    }

    /// Transitions a transfer to the Transferring state
    pub(crate) fn start_transfer(&self, transfer_id: &str) {
        self.update(transfer_id, |s| s.status = TransferStatus::Transferring);
    }

    /// Adds to the transferred bytes and emits a progress event.
    pub(crate) fn add_transferred_bytes(&self, transfer_id: &str, bytes: u64) {
        self.update(transfer_id, |s| {
            s.bytes_transferred += bytes;
            s.status = TransferStatus::Transferring;
            log::debug!(target: TAG, "Transfer Progress: ID {} ({}/{} bytes)", transfer_id, s.bytes_transferred, s.total_bytes);
        });
    }

    /// Adds to what a transfer covers, for a download whose size is only learned page by page.
    pub(crate) fn grow_transfer(&self, transfer_id: &str, bytes: u64, files: u32) {
        self.update(transfer_id, |s| {
            s.total_bytes += bytes;
            s.files_total += files;
        });
    }

    /// Counts one file of the transfer as finished, successfully or not, and emits a progress event.
    pub(crate) fn file_finished(&self, transfer_id: &str) {
        self.update(transfer_id, |s| {
            s.files_done += 1;
            s.status = TransferStatus::Transferring;
        });
    }

    /// Emits completion
    pub(crate) fn complete_transfer(&self, transfer_id: &str) {
        self.end(transfer_id, |s| {
            // A single file is done when it completes, whether or not the caller counted it.
            if s.files_total == 1 {
                s.files_done = 1;
            }
            s.status = TransferStatus::Completed;
        });
    }

    /// Emits error
    pub(crate) fn emit_error(&self, transfer_id: &str, error: String) {
        self.end(transfer_id, |s| s.status = TransferStatus::Error { message: error });
    }

    /// Cancels a running transfer and cleans up its state.
    pub(crate) fn cancel_transfer(&self, transfer_id: &str) {
        self.end(transfer_id, |s| {
            s.cancel.cancel();
            s.status = TransferStatus::Cancelled;
        });
    }

    fn abandon_transfer(&self, transfer_id: &str, serial: u64) {
        let running = self.active().by_id.get(transfer_id).is_some_and(|s| s.serial == serial);
        if running {
            self.cancel_transfer(transfer_id);
        }
    }

    #[cfg(test)]
    pub(crate) fn running(&self) -> usize {
        self.active().by_id.len()
    }

    #[cfg(test)]
    pub(crate) fn free_slots(&self) -> usize {
        self.io_semaphore.available_permits()
    }
}
