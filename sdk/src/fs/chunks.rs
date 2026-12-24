use crate::xplat::file::XPlatFile;
use crate::net::manager::NetworkTransferManager;
use sha2::{Digest, Sha256};

pub const CHUNK_SIZE_BYTES: u64 = 4 * 1024 * 1024; // 4MB

/// Maps a specific byte offset to its corresponding chunk index.
pub fn byte_to_chunk_index(byte_offset: u64) -> usize {
    (byte_offset / CHUNK_SIZE_BYTES) as usize
}

/// Returns a range of chunk indices that cover the specified byte range (start_byte to end_byte inclusive).
pub fn byte_range_to_chunk_indices(start_byte: u64, end_byte: u64) -> std::ops::RangeInclusive<usize> {
    let start_chunk = byte_to_chunk_index(start_byte);
    let end_chunk = byte_to_chunk_index(end_byte);
    start_chunk..=end_chunk
}

/// Returns the `(chunk_start_offset, chunk_end_offset)` offsets relative to the chunk's 4MB payload.
pub fn get_chunk_local_range(
    file_start_byte: u64,
    file_end_byte: u64,
    chunk_index: usize,
) -> (u64, u64) {
    let chunk_file_start_byte = (chunk_index as u64) * CHUNK_SIZE_BYTES;
    let chunk_file_end_byte = chunk_file_start_byte + CHUNK_SIZE_BYTES - 1;

    let req_file_start_byte = std::cmp::max(file_start_byte, chunk_file_start_byte);
    let req_file_end_byte = std::cmp::min(file_end_byte, chunk_file_end_byte);

    let chunk_start_offset = req_file_start_byte - chunk_file_start_byte;
    let chunk_end_offset = req_file_end_byte - chunk_file_start_byte;

    (chunk_start_offset, chunk_end_offset)
}

#[derive(Debug, Clone)]
pub struct ChunkMetadata {
    #[allow(dead_code)]
    pub index: usize,
    pub hash: String,
}

pub struct ChunkProcessor<'a> {
    pub xplat_file: &'a XPlatFile,
    pub file_size: u64,
    pub total_chunks: usize,
}

impl<'a> ChunkProcessor<'a> {
    pub fn new(xplat_file: &'a XPlatFile) -> Self {
        let file_size = xplat_file.size();
        let total_chunks = if file_size == 0 {
            0
        } else {
            ((file_size + CHUNK_SIZE_BYTES - 1) / CHUNK_SIZE_BYTES) as usize
        };

        Self {
            xplat_file,
            file_size,
            total_chunks,
        }
    }

    /// Checks if a given chunk index is the final EOF chunk of the file.
    pub fn is_eof_chunk(&self, index: usize) -> bool {
        self.total_chunks > 0 && index == self.total_chunks - 1
    }

    /// Scans a window of chunks starting from `start_index` up to `batch_size`.
    /// Reads 1 chunk at a time into memory, calculates SHA-256 hash, and immediately drops the byte buffer.
    /// The manager's limits bound the memory this takes, whatever the size of the file.
    /// A stream keeps its chunks, so that they can be read again to be sent.
    pub async fn scan_chunk_hashes(
        &self,
        start_index: usize,
        batch_size: usize,
        _manager: &NetworkTransferManager,
    ) -> Result<Vec<ChunkMetadata>, String> {
        let end_index = (start_index + batch_size).min(self.total_chunks);

        #[cfg(not(target_arch = "wasm32"))]
        {
            // Before anything is limited: a stream can take long to arrive, and must not keep
            // others from hashing.
            self.xplat_file.load((end_index as u64 * CHUNK_SIZE_BYTES).min(self.file_size)).await?;

            let mut handles = Vec::with_capacity(end_index - start_index);

            for idx in start_index..end_index {
                let offset = (idx as u64) * CHUNK_SIZE_BYTES;
                let size = if self.is_eof_chunk(idx) {
                    self.file_size - offset
                } else {
                    CHUNK_SIZE_BYTES
                };

                let xplat_file = self.xplat_file.clone();
                let permits = _manager.hash_semaphore.clone();

                handles.push(tokio::spawn(async move {
                    let _permit = permits.acquire().await.map_err(|e| e.to_string())?;
                    let buffer = xplat_file.read_exact_at(offset, size as usize).await?;

                    let hash = tokio::task::spawn_blocking(move || {
                        let mut hasher = Sha256::new();
                        hasher.update(&buffer);

                        let hash = format!("{:x}", hasher.finalize());
                        hash
                    })
                    .await
                    .map_err(|e| format!("Blocking task panicked: {}", e))?;

                    Ok::<ChunkMetadata, String>(ChunkMetadata { index: idx, hash })
                }));
            }

            let mut scanned = Vec::with_capacity(end_index - start_index);
            for handle in handles {
                scanned.push(handle.await.map_err(|e| e.to_string())??);
            }

            Ok(scanned)
        }

        #[cfg(target_arch = "wasm32")]
        {
            let mut scanned = Vec::with_capacity(end_index - start_index);
            for idx in start_index..end_index {
                let offset = (idx as u64) * CHUNK_SIZE_BYTES;
                let size = if self.is_eof_chunk(idx) {
                    self.file_size - offset
                } else {
                    CHUNK_SIZE_BYTES
                };

                let buffer = self.xplat_file.read_exact_at(offset, size as usize).await?;

                let mut hasher = Sha256::new();
                hasher.update(&buffer);
                let hash = format!("{:x}", hasher.finalize());

                scanned.push(ChunkMetadata { index: idx, hash });
            }

            Ok(scanned)
        }
    }

    /// Re-reads the exact byte payload for a specific chunk index on-demand (used for targeted HTTP PUTs or range requests).
    pub async fn read_single_chunk(&self, index: usize) -> Result<Vec<u8>, String> {
        let offset = (index as u64) * CHUNK_SIZE_BYTES;
        let size = if self.is_eof_chunk(index) {
            self.file_size - offset
        } else {
            CHUNK_SIZE_BYTES
        };

        self.xplat_file.read_exact_at(offset, size as usize).await
    }
}
