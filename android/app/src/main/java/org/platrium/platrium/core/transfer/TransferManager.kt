package org.platrium.platrium.core.transfer

import android.net.Uri
import java.io.File
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.userMessage
import uniffi.platrium_sdk.FileOpener
import uniffi.platrium_sdk.NetTransferEvent
import uniffi.platrium_sdk.PlatriumClient
import uniffi.platrium_sdk.TransferEventListener
import uniffi.platrium_sdk.TransferStatus

/** The account a transfer runs for. It keeps its own client, so switching accounts doesn't stop it. */
class TransferContext(val accountId: String, val transfers: FileTransfers)

/** What the user picked for an upload. [release] ends the app's access to it. */
interface PickedFiles : FileOpener {
    /** Reads the disk, so call it off the main thread. */
    fun nodes(): List<LocalNode>
    fun release()
}

/** Where a download is written, and which of the saved files can be opened afterwards. */
interface SaveTarget {
    val sink: TreeSink<*>
    val isDownloads: Boolean get() = false
    fun savedUri(): Uri?
    fun release() = Unit
}

/**
 * Every upload and download the app started. Lives for the process; [TransferService]
 * keeps the process alive while something is running.
 */
class TransferManager(
    private val scope: CoroutineScope,
    /** Called when something starts, to keep the process alive. */
    private val onActive: () -> Unit,
    /** Called after an upload changed an account's files. */
    private val onUploaded: (accountId: String) -> Unit,
    private val dispatcher: CoroutineDispatcher = Dispatchers.IO,
) {
    private val _transfers = MutableStateFlow<List<Transfer>>(emptyList())
    val transfers: StateFlow<List<Transfer>> = _transfers.asStateFlow()

    private val _completed = MutableSharedFlow<Transfer>(extraBufferCapacity = 16)

    /** Emits each transfer as it finishes, wholly or partly. */
    val completed: SharedFlow<Transfer> = _completed.asSharedFlow()

    private class Run(val work: suspend (Run) -> List<TransferFailure>, val release: () -> Unit) {
        var job: Job? = null

        /** The SDK's id of the part running now. */
        @Volatile var sdkId: String? = null

        // What earlier parts of this transfer already moved.
        @Volatile var bytesBefore = 0L
        @Volatile var filesBefore = 0
    }

    private val runs = ConcurrentHashMap<String, Run>()
    private val listening = AtomicBoolean(false)

    /** The SDK has one transfer manager for the whole process, so one listener hears every account. */
    fun attach(client: PlatriumClient) {
        if (!listening.compareAndSet(false, true)) return
        client.files().onTransferEvent(object : TransferEventListener {
            override fun onEvent(event: NetTransferEvent) = this@TransferManager.onEvent(event)
        })
    }

    /** Uploads files and folders into a folder. */
    fun upload(context: TransferContext, folderId: String, names: List<String>, picked: PickedFiles) {
        val id = UUID.randomUUID().toString()
        // Null until the picked files were looked through. Trying again only covers what is left.
        var jobs: List<UploadJob>? = null
        add(Transfer(id, TransferKind.UPLOAD, names), Run(release = picked::release, work = { run ->
            val todo = jobs ?: listOf(UploadJob(folderId, LocalTree.of(picked.nodes()))).also { jobs = it }
            update(id) { t -> t.copy(totalBytes = todo.sumOf { it.tree.bytes }, filesTotal = todo.sumOf { it.tree.files.size }) }
            val failures = mutableListOf<TransferFailure>()
            val left = mutableListOf<UploadJob>()
            try {
                todo.forEachIndexed { index, job ->
                    if (job.tree.isEmpty) return@forEachIndexed
                    try {
                        val answer = part(run) { context.transfers.upload(job, picked, it) }
                        failures += answer.failures
                        left += job.tree.leftover(answer.failures.map { it.path }.toSet(), answer.createdFolders, job.parentId)
                    } catch (e: Exception) {
                        jobs = left + todo.drop(index)
                        throw e
                    }
                    run.bytesBefore += job.tree.bytes
                    run.filesBefore += job.tree.files.size
                }
                jobs = left
            } finally {
                // Even one that failed or was cancelled may have added something.
                onUploaded(context.accountId)
            }
            failures
        }))
    }

    /** Saves files and folders into a folder outside the app. */
    fun save(context: TransferContext, items: List<DriveItem>, target: SaveTarget) {
        val id = UUID.randomUUID().toString()
        add(Transfer(id, TransferKind.SAVE, items.map { it.name }, inDownloads = target.isDownloads), Run(release = {}, work = { run ->
            try {
                part(run) { context.transfers.save(items.map(DriveItem::id), target.sink, it) }
                    .also { update(id) { t -> t.copy(savedUri = target.savedUri()) } }
            } finally {
                target.sink.close()
                target.release()
            }
        }))
    }

    /** Keeps files inside the app, so they open without a download. */
    fun keep(context: TransferContext, items: List<DriveItem>, kept: KeptFiles) {
        val id = UUID.randomUUID().toString()
        var left = items
        val sizes = items.sumOf { it.size ?: 0 }
        val transfer = Transfer(id, TransferKind.KEEP, items.map { it.name }, totalBytes = sizes, filesTotal = items.size)
        add(transfer, Run(release = {}, work = {
            while (left.isNotEmpty()) {
                val before = sizes - left.sumOf { it.size ?: 0 }
                kept.keep(context.accountId, left.first(), context.transfers) { done, _ ->
                    update(id) { it.copy(state = TransferState.Running, bytes = before + done) }
                }
                left = left.drop(1)
                update(id) { it.copy(filesDone = items.size - left.size) }
            }
            emptyList()
        }))
    }

    /** Uploads what another app wrote into a file. [release] is called when [file] is no longer needed. */
    fun replaceContents(context: TransferContext, item: DriveItem, file: File, release: () -> Unit) {
        val id = UUID.randomUUID().toString()
        add(Transfer(id, TransferKind.UPLOAD, listOf(item.name)), Run(release = release, work = {
            context.transfers.replaceContents(item.id, item.name, file)
            onUploaded(context.accountId)
            emptyList()
        }))
    }

    fun cancel(id: String) {
        val run = runs.remove(id) ?: return
        update(id) { it.copy(state = TransferState.Cancelled, canRetry = false) }
        val job = run.job
        job?.cancel()
        // The picked files may still be open until the transfer has really stopped.
        if (job == null) run.release() else job.invokeOnCompletion { run.release() }
    }

    fun retry(id: String) {
        if (_transfers.value.none { it.id == id && it.canRetry }) return
        runs[id]?.let { start(id, it) }
    }

    /** Removes a transfer that isn't running from the list. */
    fun dismiss(id: String) = removeAll { it.id == id }

    fun clearFinished() = removeAll { true }

    private fun removeAll(matches: (Transfer) -> Boolean) {
        val gone = _transfers.value.filter { !it.state.isActive && matches(it) }.map { it.id }.toSet()
        _transfers.update { list -> list.filterNot { it.id in gone } }
        gone.forEach { runs.remove(it)?.release?.invoke() }
    }

    private fun add(transfer: Transfer, run: Run) {
        runs[transfer.id] = run
        _transfers.update { listOf(transfer) + it }
        start(transfer.id, run)
    }

    private fun start(id: String, run: Run) {
        run.bytesBefore = 0
        run.filesBefore = 0
        update(id) { it.copy(state = TransferState.Preparing, canRetry = false, bytes = 0, filesDone = 0) }
        onActive()
        val job = scope.launch(dispatcher, start = CoroutineStart.LAZY) {
            val result = try {
                val failures = run.work(run)
                if (failures.isEmpty()) TransferState.Done else TransferState.PartlyFailed(failures)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                TransferState.Failed(userMessage(e))
            }
            finish(id, run, result)
        }
        run.job = job
        job.start()
    }

    private fun finish(id: String, run: Run, result: TransferState) {
        if (runs[id] !== run) return // cancelled
        if (result == TransferState.Done && runs.remove(id, run)) run.release()
        val done = update(id) {
            it.copy(
                state = result,
                bytes = if (result == TransferState.Done) it.totalBytes else it.bytes,
                filesDone = if (result == TransferState.Done) it.filesTotal else it.filesDone,
                // Saving again would make a second copy of what was already saved.
                canRetry = result.isFailure && it.kind != TransferKind.SAVE,
            )
        }
        if (done != null) _completed.tryEmit(done)
    }

    /** Runs one SDK transfer as part of [run], under an id of its own. */
    private suspend fun <T> part(run: Run, body: suspend (transferId: String) -> T): T {
        val id = SdkFileTransfers.newTransferId()
        run.sdkId = id
        try {
            return body(id)
        } finally {
            run.sdkId = null
        }
    }

    internal fun onEvent(event: NetTransferEvent) {
        val (id, run) = runs.entries.firstOrNull { it.value.sdkId == event.transferId } ?: return
        update(id) { t ->
            if (!t.state.isActive) return@update t
            val moved = t.copy(
                state = if (event.status is TransferStatus.Preparing) t.state else TransferState.Running,
                bytes = run.bytesBefore + event.bytesTransferred.toLong(),
                filesDone = run.filesBefore + event.filesDone.toInt(),
            )
            // An upload's size is known from the start, a folder's being saved only as it is read.
            if (t.kind != TransferKind.SAVE) moved
            else moved.copy(totalBytes = event.totalBytes.toLong(), filesTotal = event.filesTotal.toInt())
        }
    }

    private fun update(id: String, change: (Transfer) -> Transfer): Transfer? {
        _transfers.update { list -> list.map { if (it.id == id) change(it) else it } }
        return _transfers.value.firstOrNull { it.id == id }
    }
}
