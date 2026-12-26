package org.platrium.platrium.core.transfer

import android.os.ParcelFileDescriptor
import java.io.File
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.withContext
import org.platrium.platrium.data.storageFull
import uniffi.platrium_sdk.DownloadDestination
import uniffi.platrium_sdk.DownloadItem
import uniffi.platrium_sdk.DownloadRequest
import uniffi.platrium_sdk.DownloadSession
import uniffi.platrium_sdk.DownloadSink
import uniffi.platrium_sdk.FailureKind
import uniffi.platrium_sdk.FileOpener
import uniffi.platrium_sdk.NetTransferEvent
import uniffi.platrium_sdk.PlatriumClient
import uniffi.platrium_sdk.TransferEventListener
import uniffi.platrium_sdk.UploadBatch
import uniffi.platrium_sdk.UploadOptions
import uniffi.platrium_sdk.UploadSource
import uniffi.platrium_sdk.UploadStatus

class UploadAnswer(
    val failures: List<TransferFailure>,
    /** The ids of the folders the upload made, by path. */
    val createdFolders: Map<String, String>,
)

/** Bytes done, and bytes in all. */
typealias OnProgress = (done: Long, total: Long) -> Unit

/** Moves file contents for one account. Cancelling the coroutine stops the transfer. */
interface FileTransfers {
    /** Uploads a tree into a folder as one transfer, whose events carry [transferId]. */
    suspend fun upload(job: UploadJob, opener: FileOpener, transferId: String): UploadAnswer

    /** Downloads files and whole folders into [sink] as one transfer. Returns what failed. */
    suspend fun save(itemIds: List<String>, sink: DownloadSink, transferId: String): List<TransferFailure>

    /** Downloads one version of a file into [target], which it replaces. */
    suspend fun download(fileId: String, versionId: String?, target: File, onProgress: OnProgress)

    /** Opens a file to read parts of it as they are needed. */
    suspend fun openRanges(fileId: String, versionId: String?): RangeReader

    /** Uploads a new file. */
    suspend fun uploadFile(parentId: String, name: String, file: File): SavedVersion

    /**
     * Uploads new contents for a file. [base] is the version they were made from, if known.
     *
     * They become the current version, whatever was current before. If that wasn't [base], it
     * stays in the file's history, marked, so two people saving at once lose nothing.
     */
    suspend fun replaceContents(fileId: String, name: String, file: File, base: String?): SavedVersion
}

/** What an upload made. */
data class SavedVersion(val fileId: String, val versionId: String)

class SdkFileTransfers(private val client: PlatriumClient) : FileTransfers {
    override suspend fun upload(job: UploadJob, opener: FileOpener, transferId: String): UploadAnswer {
        val batch = UploadBatch(opener)
        job.tree.folders.forEach { batch.addDirectory(it) }
        job.tree.files.forEach { batch.addFile(it.path, it.size.toULong(), it.token) }
        val result = stoppable(transferId) {
            client.files().uploadBatch(
                job.parentId, batch, UploadOptions(versionName = null, label = null, transferId = transferId),
            )
        }
        return UploadAnswer(
            failures = result.outcomes.filter { it.status == UploadStatus.FAILED }
                .map {
                    TransferFailure(it.path, if (it.failure == FailureKind.STORAGE_FULL) storageFull(it.message) else it.message ?: "Unknown error")
                },
            createdFolders = result.folders.associate { it.path to it.folderId },
        )
    }

    override suspend fun save(itemIds: List<String>, sink: DownloadSink, transferId: String): List<TransferFailure> {
        val request = DownloadRequest(
            items = itemIds.map { DownloadItem(it, versionId = null) }, label = null, transferId = transferId,
        )
        val result = stoppable(transferId) { client.files().downloadBatch(request, DownloadDestination.tree(sink)) }
        return result.failures.map { TransferFailure(it.path, it.message) }
    }

    override suspend fun download(fileId: String, versionId: String?, target: File, onProgress: OnProgress) {
        val files = client.files()
        val session = files.createDownloadSession(fileId, versionId)
        val total = session.fileSize().toLong()
        val id = session.sessionId()
        val listening = files.onTransferEvent(object : TransferEventListener {
            override fun onEvent(event: NetTransferEvent) {
                if (event.transferId == id) onProgress(event.bytesTransferred.toLong(), total)
            }
        })
        try {
            val descriptor = ParcelFileDescriptor.open(
                target,
                ParcelFileDescriptor.MODE_CREATE or ParcelFileDescriptor.MODE_TRUNCATE or ParcelFileDescriptor.MODE_WRITE_ONLY,
            )
            // An empty file has nothing to fetch.
            if (total == 0L) return descriptor.close()
            // The SDK takes the descriptor over and closes it.
            stoppable(id) { session.streamTo(DownloadDestination(descriptor.detachFd())) }
        } finally {
            listening.cancel()
        }
    }

    override suspend fun openRanges(fileId: String, versionId: String?): RangeReader {
        val session: DownloadSession = client.files().createDownloadSession(fileId, versionId)
        return RangeReader(session.fileSize().toLong()) { start, end -> session.readRange(start.toULong(), end.toULong()) }
    }

    override suspend fun uploadFile(parentId: String, name: String, file: File): SavedVersion =
        client.files().upload(parentId, source(name, file), versionName = null).let { SavedVersion(it.fileId, it.versionId) }

    override suspend fun replaceContents(fileId: String, name: String, file: File, base: String?): SavedVersion =
        client.files().overwrite(fileId, source(name, file), versionName = null, baseVersionId = base).let { SavedVersion(it.fileId, it.versionId) }

    /** The SDK takes the descriptor over and closes it. */
    private fun source(name: String, file: File) =
        UploadSource(name, ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY).detachFd())

    /** Tells the SDK too when the coroutine is cancelled, so nothing it started keeps running. */
    private suspend fun <T> stoppable(transferId: String, transfer: suspend () -> T): T = try {
        transfer()
    } catch (e: CancellationException) {
        withContext(NonCancellable) { client.files().cancelUpload(transferId) }
        throw e
    }

    companion object {
        fun newTransferId(): String = UUID.randomUUID().toString()
    }
}
