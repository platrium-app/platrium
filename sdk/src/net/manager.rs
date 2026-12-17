use crate::net::transfers::*;
use std::collections::HashMap;
use std::sync::Arc;
use std::sync::atomic::{AtomicU32, AtomicU64, Ordering};
use tokio::sync::{RwLock, Semaphore, SemaphorePermit, broadcast};
use tokio_util::sync::CancellationToken;

struct TransferState {
    pub(crate) direction: TransferDirection,
    pub(crate) status: RwLock<TransferStatus>,
    pub(crate) bytes_transferred: Arc<AtomicU64>,
    pub(crate) total_bytes: AtomicU64,
    pub(crate) files_total: AtomicU32,
    pub(crate) files_done: Arc<AtomicU32>,
    pub(crate) metadata: TransferMetadata,
    pub(crate) token: CancellationToken,
}

pub(crate) struct NetworkTransferManager {
    io_semaphore: Arc<Semaphore>,
    transfer_events: broadcast::Sender<NetTransferEvent>,
    active_transfers: RwLock<HashMap<String, TransferState>>,
}

const TAG: &str = "NetworkTransferManager";
impl NetworkTransferManager {
    pub(crate) fn new(concurrency_limit: usize) -> Self {
        let (transfer_events, _) = broadcast::channel(1024);
        Self {
            io_semaphore: Arc::new(Semaphore::new(concurrency_limit)),
            transfer_events,
            active_transfers: RwLock::new(HashMap::new()),
        }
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
    pub(crate) async fn init_transfer(
        &self,
        transfer_id: &str,
        direction: TransferDirection,
        total_bytes: u64,
        metadata: TransferMetadata,
    ) -> CancellationToken {
        self.init_batch_transfer(transfer_id, direction, total_bytes, 1, metadata)
            .await
    }

    /// Initializes a new transfer covering `files_total` files (Preparing state)
    pub(crate) async fn init_batch_transfer(
        &self,
        transfer_id: &str,
        direction: TransferDirection,
        total_bytes: u64,
        files_total: u32,
        metadata: TransferMetadata,
    ) -> CancellationToken {
        let token = CancellationToken::new();
        let state = TransferState {
            direction: direction.clone(),
            status: RwLock::new(TransferStatus::Preparing),
            bytes_transferred: Arc::new(AtomicU64::new(0)),
            total_bytes: AtomicU64::new(total_bytes),
            files_total: AtomicU32::new(files_total),
            files_done: Arc::new(AtomicU32::new(0)),
            metadata: metadata.clone(),
            token: token.clone(),
        };

        let mut lock = self.active_transfers.write().await;
        log::debug!(target: TAG, "Init Transfer: ID {} ({} bytes, {} files)", transfer_id, total_bytes, files_total);
        let event = Self::event(transfer_id, &state, TransferStatus::Preparing);
        lock.insert(transfer_id.to_string(), state);
        let _ = self.transfer_events.send(event);

        token
    }

    fn event(transfer_id: &str, state: &TransferState, status: TransferStatus) -> NetTransferEvent {
        NetTransferEvent {
            transfer_id: transfer_id.to_string(),
            direction: state.direction.clone(),
            status,
            bytes_transferred: state.bytes_transferred.load(Ordering::Relaxed),
            total_bytes: state.total_bytes.load(Ordering::Relaxed),
            files_total: state.files_total.load(Ordering::Relaxed),
            files_done: state.files_done.load(Ordering::Relaxed),
            metadata: state.metadata.clone(),
        }
    }

    /// Transitions a transfer to the Transferring state
    pub(crate) async fn start_transfer(&self, transfer_id: &str) {
        let lock = self.active_transfers.read().await;
        if let Some(state) = lock.get(transfer_id) {
            let mut status_lock = state.status.write().await;
            *status_lock = TransferStatus::Transferring;
            let _ = self
                .transfer_events
                .send(Self::event(transfer_id, state, TransferStatus::Transferring));
        }
    }

    /// Atomically increments the transferred bytes and emits a progress event.
    pub(crate) async fn add_transferred_bytes(&self, transfer_id: &str, bytes: u64) {
        let lock = self.active_transfers.read().await;
        if let Some(state) = lock.get(transfer_id) {
            let new_bytes = state.bytes_transferred.fetch_add(bytes, Ordering::Relaxed) + bytes;
            log::debug!(target: TAG, "Transfer Progress: ID {} ({}/{} bytes)", transfer_id, new_bytes, state.total_bytes.load(Ordering::Relaxed));
            let _ = self
                .transfer_events
                .send(Self::event(transfer_id, state, TransferStatus::Transferring));
        }
    }

    /// Adds to what a transfer covers, for a download whose size is only learned page by page.
    pub(crate) async fn grow_transfer(&self, transfer_id: &str, bytes: u64, files: u32) {
        let lock = self.active_transfers.read().await;
        if let Some(state) = lock.get(transfer_id) {
            state.total_bytes.fetch_add(bytes, Ordering::Relaxed);
            state.files_total.fetch_add(files, Ordering::Relaxed);
            let status = state.status.read().await.clone();
            let _ = self.transfer_events.send(Self::event(transfer_id, state, status));
        }
    }

    /// Counts one file of the transfer as finished, successfully or not, and emits a progress event.
    pub(crate) async fn file_finished(&self, transfer_id: &str) {
        let lock = self.active_transfers.read().await;
        if let Some(state) = lock.get(transfer_id) {
            state.files_done.fetch_add(1, Ordering::Relaxed);
            let _ = self
                .transfer_events
                .send(Self::event(transfer_id, state, TransferStatus::Transferring));
        }
    }

    /// Emits completion
    pub(crate) async fn complete_transfer(&self, transfer_id: &str) {
        let mut lock = self.active_transfers.write().await;
        if let Some(state) = lock.remove(transfer_id) {
            // A single file is done when it completes, whether or not the caller counted it.
            if state.files_total.load(Ordering::Relaxed) == 1 {
                state.files_done.store(1, Ordering::Relaxed);
            }
            let _ = self
                .transfer_events
                .send(Self::event(transfer_id, &state, TransferStatus::Completed));
        }
    }

    /// Emits error
    pub(crate) async fn emit_error(&self, transfer_id: &str, error: String) {
        let mut lock = self.active_transfers.write().await;
        if let Some(state) = lock.remove(transfer_id) {
            let _ = self.transfer_events.send(Self::event(
                transfer_id,
                &state,
                TransferStatus::Error { message: error },
            ));
        }
    }

    /// Cancels a running transfer and cleans up its state.
    pub(crate) async fn cancel_transfer(&self, transfer_id: &str) {
        let mut lock = self.active_transfers.write().await;
        if let Some(state) = lock.remove(transfer_id) {
            state.token.cancel();
            let _ = self
                .transfer_events
                .send(Self::event(transfer_id, &state, TransferStatus::Cancelled));
        }
    }
}
