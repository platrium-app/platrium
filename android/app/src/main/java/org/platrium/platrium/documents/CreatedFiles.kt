package org.platrium.platrium.documents

import java.io.File
import java.io.IOException
import java.util.Properties
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import org.platrium.platrium.core.network.NoTokenException
import org.platrium.platrium.core.transfer.FileTransfers
import org.platrium.platrium.core.transfer.TransferManager
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.Names
import org.platrium.platrium.data.files.allItems

/** A file another app created. The other app goes on using the document id it was given, so this is kept for good. */
data class CreatedFile(
    val folderId: String,
    val name: String,
    val mimeType: String,
    /** The item on the server. Null until the first contents are uploaded. */
    val itemId: String? = null,
    /** The version other apps last read or wrote, which their next contents are made from. */
    val versionId: String? = null,
    /** The number of the last contents written, and of the last ones uploaded. */
    val written: Int = 0,
    val uploaded: Int = 0,
)

/**
 * The files other apps created. The system wants an id for a new file before there is anything
 * in it, so the file only exists here at first. Its first contents create it on the server,
 * and its history starts with them.
 *
 * Stored as `<account>/<id>/`, with what is known of the file and the contents still to be
 * uploaded, so both outlive the process.
 */
class CreatedFiles(private val root: File) {
    private val locks = ConcurrentHashMap<DocumentId, Mutex>()

    fun create(accountId: String, folderId: String, name: String, mimeType: String): DocumentId {
        val id = DocumentId(accountId, PREFIX + UUID.randomUUID())
        if (!folder(id).mkdirs()) throw IOException("Couldn't store the file on this device.")
        store(id, CreatedFile(folderId, name, mimeType))
        return id
    }

    /** Null for every document that wasn't created here, or is gone. */
    @Synchronized
    fun find(id: DocumentId): CreatedFile? {
        if (!isNew(id.itemId)) return null
        val entry = File(folder(id), ENTRY).takeIf { it.isFile } ?: return null
        val values = Properties().apply { entry.inputStream().use(::load) }
        return CreatedFile(
            folderId = values.getProperty("folder"), name = values.getProperty("name"), mimeType = values.getProperty("type"),
            itemId = values.getProperty("item"), versionId = values.getProperty("version"),
            written = values.getProperty("written").toInt(), uploaded = values.getProperty("uploaded").toInt(),
        )
    }

    /** The newest contents that are not on the server yet. */
    @Synchronized
    fun waiting(id: DocumentId): File? = find(id)?.let { file ->
        contents(id).filter { it.first > file.uploaded }.maxByOrNull { it.first }?.second
    }

    /** Every file with contents to upload, with the number of the newest. */
    fun allWaiting(): List<Pair<DocumentId, Int>> = root.listFiles().orEmpty().flatMap { account ->
        account.listFiles().orEmpty().map { DocumentId(account.name, it.name) }
    }.mapNotNull { id -> waiting(id)?.let { id to it.name.removePrefix(CONTENTS).toInt() } }

    /** A new file for another app to write into. [commit] takes it over. */
    fun draft(id: DocumentId): File = File.createTempFile(DRAFT, null, folder(id))

    /** Makes what was written the file's contents, to be uploaded. Returns their number, or null if the file is gone. */
    @Synchronized
    fun commit(id: DocumentId, draft: File): Int? {
        val file = find(id) ?: return null
        val number = file.written + 1
        store(id, file.copy(written = number))
        if (!draft.renameTo(File(folder(id), "$CONTENTS$number"))) throw IOException("Couldn't store the file on this device.")
        return number
    }

    /** Uploads the newest contents, as a new file the first time and as a new version after that. */
    suspend fun upload(id: DocumentId, files: FilesRepository, transfers: FileTransfers) = locked(id) {
        val file = find(id) ?: return@locked
        val contents = waiting(id) ?: return@locked
        val number = contents.name.removePrefix(CONTENTS).toInt()
        if (file.itemId == null) {
            val taken = files.allItems(ItemSource.Folder(file.folderId)).map { it.name }.toSet()
            val name = Names.unique(file.name, taken)
            val saved = transfers.uploadFile(file.folderId, name, contents)
            change(id) { it.copy(name = name, itemId = saved.fileId, versionId = saved.versionId, uploaded = number) }
        } else {
            val saved = transfers.replaceContents(file.itemId, file.name, contents, file.versionId)
            change(id) { it.copy(versionId = saved.versionId, uploaded = number) }
        }
        discard(id, number)
    }

    /** Another app got this version of the file from the server. */
    fun seen(id: DocumentId, versionId: String?) = change(id) { it.copy(versionId = versionId) }

    /** Drops contents up to [number], which were uploaded or given up. Newer ones stay. */
    @Synchronized
    fun discard(id: DocumentId, number: Int) = contents(id).filter { it.first <= number }.forEach { it.second.delete() }

    suspend fun rename(id: DocumentId, name: String, files: FilesRepository) = locked(id) {
        find(id)?.itemId?.let { files.rename(it, name) }
        change(id) { it.copy(name = name) }
    }

    /** Puts the file in the trash if it is on the server, and forgets it. Returns the id it had there. */
    suspend fun delete(id: DocumentId, files: FilesRepository): String? = locked(id) {
        val itemId = find(id)?.itemId
        itemId?.let { files.moveToTrash(listOf(it)) }
        forget(folder(id))
        itemId
    }

    fun removeAccount(accountId: String) = forget(File(root, Names.forDevice(accountId)))

    /** Deletes what an app was still writing when an earlier run of this one ended. */
    fun clearOldDrafts(ageMillis: Long) {
        val oldest = System.currentTimeMillis() - ageMillis
        root.walk().maxDepth(3).filter { it.name.startsWith(DRAFT) && it.lastModified() < oldest }.forEach { it.delete() }
    }

    private suspend fun <T> locked(id: DocumentId, block: suspend () -> T): T =
        locks.getOrPut(id) { Mutex() }.withLock { block() }

    @Synchronized
    private fun change(id: DocumentId, change: (CreatedFile) -> CreatedFile) {
        // It may have been removed with its account meanwhile.
        find(id)?.let { store(id, change(it)) }
    }

    @Synchronized
    private fun forget(folder: File) {
        folder.deleteRecursively()
    }

    /** Replaces the entry in one step, so it is never half written. */
    private fun store(id: DocumentId, file: CreatedFile) {
        val values = Properties()
        values.setProperty("folder", file.folderId)
        values.setProperty("name", file.name)
        values.setProperty("type", file.mimeType)
        file.itemId?.let { values.setProperty("item", it) }
        file.versionId?.let { values.setProperty("version", it) }
        values.setProperty("written", file.written.toString())
        values.setProperty("uploaded", file.uploaded.toString())
        val next = File(folder(id), "$ENTRY.new")
        next.outputStream().use { values.store(it, null) }
        if (!next.renameTo(File(folder(id), ENTRY))) throw IOException("Couldn't store the file on this device.")
    }

    private fun contents(id: DocumentId): List<Pair<Int, File>> = folder(id).listFiles().orEmpty()
        .mapNotNull { file -> if (file.name.startsWith(CONTENTS)) file.name.removePrefix(CONTENTS).toInt() to file else null }

    private fun folder(id: DocumentId) = File(root, "${Names.forDevice(id.accountId)}/${Names.forDevice(checkNotNull(id.itemId))}")

    companion object {
        /** Whether an id was given out here, not by the server. */
        fun isNew(itemId: String?) = itemId?.startsWith(PREFIX) == true

        /** No id of the server's has a colon. */
        private const val PREFIX = "new:"
        private const val ENTRY = "entry"
        private const val CONTENTS = "contents-"
        private const val DRAFT = "draft-"
    }
}

/** What uploading into an account takes. */
class CreatedFileClients(val files: FilesRepository, val transfers: FileTransfers)

/** Uploads the contents of created files as transfers the user can see, try again and cancel. */
class CreatedFileUploads(
    private val created: CreatedFiles,
    private val transfers: TransferManager,
    /** Null when the account is signed out. */
    private val clients: suspend (accountId: String) -> CreatedFileClients?,
) {
    private val started: MutableSet<Pair<DocumentId, Int>> = ConcurrentHashMap.newKeySet()

    /** Takes over what an app wrote, and uploads it. */
    fun save(id: DocumentId, draft: File) {
        try {
            store(id, draft)
        } catch (_: IOException) {
            // The device may be full. As a transfer, the user sees it and can try again.
            val name = created.find(id)?.name ?: return
            transfers.write(id.accountId, name, release = { draft.delete() }) { store(id, draft) }
        }
    }

    private fun store(id: DocumentId, draft: File) {
        val number = created.commit(id, draft)
        if (number == null) draft.delete() else start(id, number)
    }

    /** Uploads what an earlier run of the app didn't get to. */
    suspend fun resume() = created.allWaiting().forEach { (id, number) ->
        // The others wait until their account is signed in again.
        if (clients(id.accountId) != null) start(id, number)
    }

    private fun start(id: DocumentId, number: Int) {
        val name = created.find(id)?.name ?: return
        if (!started.add(id to number)) return
        transfers.write(
            id.accountId, name,
            release = {
                created.discard(id, number)
                started -= id to number
            },
        ) {
            // Asked for on each try, as the user may have signed in again since the last.
            val clients = clients(id.accountId) ?: throw NoTokenException()
            created.upload(id, clients.files, clients.transfers)
        }
    }
}
