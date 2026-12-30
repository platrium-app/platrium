package org.platrium.platrium.documents

import android.app.AuthenticationRequiredException
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.res.AssetFileDescriptor
import android.database.Cursor
import android.database.MatrixCursor
import android.net.Uri
import android.os.Bundle
import android.os.CancellationSignal
import android.os.Handler
import android.os.HandlerThread
import android.os.ParcelFileDescriptor
import android.os.ProxyFileDescriptorCallback
import android.os.storage.StorageManager
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.provider.DocumentsContract.Root
import android.provider.DocumentsProvider
import android.system.ErrnoException
import android.system.OsConstants
import android.webkit.MimeTypeMap
import java.io.File
import java.io.FileNotFoundException
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.runBlocking
import org.platrium.platrium.MainActivity
import org.platrium.platrium.PlatriumApplication
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.core.transfer.RangeReader
import org.platrium.platrium.core.transfer.mimeTypeFor
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.Names
import org.platrium.platrium.data.files.allItems
import org.platrium.platrium.data.files.copyInto
import org.platrium.platrium.data.files.instantOf
import org.platrium.platrium.data.userMessage

/**
 * Shows the user's drives in the system's file picker and Files app, so any app can open
 * and save files there. Each signed-in account is a place of its own.
 *
 * The system calls these methods on background threads, and expects them to block.
 */
class PlatriumDocumentsProvider : DocumentsProvider() {
    private val container by lazy { (requireContext().applicationContext as PlatriumApplication).container }

    /** The folder each item was last seen in, by document id, to answer [isChildDocument] without the server. */
    private val parents = ConcurrentHashMap<String, String>()

    override fun onCreate() = true

    // ---- Listing -------------------------------------------------------

    override fun queryRoots(projection: Array<String>?): Cursor {
        val result = MatrixCursor(projection ?: ROOT_COLUMNS)
        val accounts = runBlocking { container.accounts.all() }
        for ((account, server) in accounts) {
            result.newRow()
                .add(Root.COLUMN_ROOT_ID, account.id)
                .add(Root.COLUMN_DOCUMENT_ID, DocumentId(account.id, null).toString())
                .add(Root.COLUMN_TITLE, requireContext().getString(R.string.app_name))
                .add(Root.COLUMN_SUMMARY, "${account.email} · ${account.organization ?: server.name}")
                .add(Root.COLUMN_ICON, R.mipmap.ic_launcher)
                .add(Root.COLUMN_FLAGS, Root.FLAG_SUPPORTS_CREATE or Root.FLAG_SUPPORTS_IS_CHILD)
        }
        result.setNotificationUri(requireContext().contentResolver, DocumentsContract.buildRootsUri(authority()))
        return result
    }

    override fun queryDocument(documentId: String, projection: Array<String>?): Cursor {
        val result = MatrixCursor(projection ?: DOCUMENT_COLUMNS)
        val id = parse(documentId)
        if (id.isRoot) {
            result.newRow()
                .add(Document.COLUMN_DOCUMENT_ID, documentId)
                .add(Document.COLUMN_DISPLAY_NAME, requireContext().getString(R.string.app_name))
                .add(Document.COLUMN_MIME_TYPE, Document.MIME_TYPE_DIR)
                .add(Document.COLUMN_FLAGS, 0)
        } else {
            val item = onDevice(id) ?: blocking { item(id) }
            // The other app knows a file it created by the id it got then.
            result.addItem(id.accountId, item, id)
        }
        return result
    }

    override fun queryChildDocuments(parentDocumentId: String, projection: Array<String>?, sortOrder: String?): Cursor {
        val id = parse(parentDocumentId)
        val context = requireContext()
        val result = object : MatrixCursor(projection ?: DOCUMENT_COLUMNS) {
            var problem: String? = null
            override fun getExtras() = Bundle().apply { problem?.let { putString(DocumentsContract.EXTRA_ERROR, it) } }
        }
        try {
            val items = blocking {
                val files = session(id.accountId).files
                id.itemId?.let { files.allItems(ItemSource.Folder(it)) } ?: files.drives().drives.map { it.item }
            }
            items.forEach { result.addItem(id.accountId, it) }
        } catch (e: FileNotFoundException) {
            // The picker shows this above an empty folder, where an exception would show nothing.
            result.problem = e.message
        }
        result.setNotificationUri(context.contentResolver, DocumentsContract.buildChildDocumentsUri(authority(), parentDocumentId))
        return result
    }

    private fun MatrixCursor.addItem(accountId: String, item: DriveItem, document: DocumentId = DocumentId(accountId, item.id)) {
        val id = document.toString()
        parents[id] = DocumentId(accountId, item.parentId).toString()
        newRow()
            .add(Document.COLUMN_DOCUMENT_ID, id)
            .add(Document.COLUMN_DISPLAY_NAME, item.name)
            .add(Document.COLUMN_MIME_TYPE, typeOf(item))
            .add(Document.COLUMN_SIZE, item.size)
            .add(Document.COLUMN_LAST_MODIFIED, instantOf(item.updatedAt).toEpochMilli().takeIf { it > 0 })
            .add(Document.COLUMN_FLAGS, documentFlags(item))
    }

    override fun getDocumentType(documentId: String): String {
        val id = parse(documentId)
        return if (id.isRoot) Document.MIME_TYPE_DIR else typeOf(onDevice(id) ?: blocking { item(id) })
    }

    private fun typeOf(item: DriveItem) =
        if (item.isFolder) Document.MIME_TYPE_DIR else item.mimeType?.takeIf { it.isNotEmpty() } ?: mimeTypeFor(item.name)

    override fun isChildDocument(parentDocumentId: String, documentId: String): Boolean {
        val parent = parse(parentDocumentId)
        val child = parse(documentId)
        if (parent.accountId != child.accountId || child.isRoot) return false
        if (parent.isRoot) return true
        // An item can have moved since it was seen, so only the server can say no, or yes for good.
        return try {
            val created = container.created.find(child)
            if (created != null && created.itemId == null && created.folderId == parent.itemId) return true
            blocking {
                val item = if (created == null) child.item() else created.itemId ?: created.folderId
                session(child.accountId).files.details(item).path.any { it.id == parent.itemId }
            }
        } catch (_: FileNotFoundException) {
            generateSequence(parents[documentId]) { parents[it] }.take(MAX_DEPTH).any { it == parentDocumentId }
        }
    }

    // ---- Contents --------------------------------------------------------

    override fun openDocument(documentId: String, mode: String, signal: CancellationSignal?): ParcelFileDescriptor {
        val id = parse(documentId)
        container.created.find(id)?.let { file ->
            return blocking(signal) { if (mode == "r") openCreatedToRead(id, file) else openCreatedToWrite(id, file, mode) }
        }
        return blocking(signal) {
            val session = session(id.accountId)
            val item = item(id)
            if (item.isFolder) throw FileNotFoundException(item.name)
            if (mode == "r") openToRead(session, item) else openToWrite(session, item, mode)
        }
    }

    /** The version of each file that another app last read or wrote, which it will save changes to. */
    private val seen = java.util.concurrent.ConcurrentHashMap<String, String>()

    private suspend fun openToRead(session: AccountSession, item: DriveItem): ParcelFileDescriptor {
        item.versionId?.let { seen[item.id] = it }
        container.kept.file(session.account.id, item)?.let {
            return ParcelFileDescriptor.open(it, ParcelFileDescriptor.MODE_READ_ONLY)
        }
        val reader = session.transfers.openRanges(item.id, item.versionId)
        // A thread for each open file, so that a slow one doesn't hold up the others.
        val thread = HandlerThread("platrium-read").apply { start() }
        return requireContext().getSystemService(StorageManager::class.java).openProxyFileDescriptor(
            ParcelFileDescriptor.MODE_READ_ONLY, ReadCallback(reader, thread::quitSafely), Handler(thread.looper),
        )
    }

    private class ReadCallback(private val reader: RangeReader, private val onDone: () -> Unit) : ProxyFileDescriptorCallback() {
        override fun onGetSize(): Long = reader.size

        override fun onRead(offset: Long, size: Int, data: ByteArray): Int = try {
            var done = 0
            // Fewer bytes than asked for would mean the end of the file.
            while (done < size) {
                val count = reader.read(offset + done, data, done, size - done)
                if (count == 0) break
                done += count
            }
            done
        } catch (e: IOException) {
            throw ErrnoException("read", OsConstants.EIO, e)
        }

        override fun onRelease() = onDone()
    }

    /** The other app writes a file on this device, which becomes a new version once it is closed. */
    private suspend fun openToWrite(session: AccountSession, item: DriveItem, mode: String): ParcelFileDescriptor {
        val folder = File(requireContext().cacheDir, "$EDITS/${java.util.UUID.randomUUID()}").apply { mkdirs() }
        val file = File(folder, Names.forDevice(item.name))
        val startsEmpty = 't' in mode || mode == "w"
        // An app that replaces everything read the file before, maybe a while ago.
        val base = if (startsEmpty) seen[item.id] ?: item.versionId else item.versionId
        try {
            if (startsEmpty) file.createNewFile()
            else container.kept.file(session.account.id, item)?.copyTo(file)
                ?: session.transfers.download(item.id, item.versionId, file) { _, _ -> }
        } catch (e: Exception) {
            folder.deleteRecursively()
            throw e
        }
        return openDraft(file, mode, savesUnchanged = startsEmpty) { save ->
            if (!save) {
                folder.deleteRecursively()
            } else {
                container.transfers.write(session.account.id, item.name, release = { folder.deleteRecursively() }) {
                    seen[item.id] = session.transfers.replaceContents(item.id, item.name, file, base).versionId
                }
            }
        }
    }

    /** Lets the other app write into [file], and says whether to save it once it is closed. */
    private fun openDraft(file: File, mode: String, savesUnchanged: Boolean, onClose: (save: Boolean) -> Unit): ParcelFileDescriptor {
        val before = file.lastModified() to file.length()
        val thread = HandlerThread("platrium-write").apply { start() }
        return ParcelFileDescriptor.open(file, ParcelFileDescriptor.parseMode(mode), Handler(thread.looper)) { failure ->
            // An app that crashed may have written half a file.
            onClose(failure == null && (savesUnchanged || before != file.lastModified() to file.length()))
            thread.quitSafely()
        }
    }

    private suspend fun openCreatedToRead(id: DocumentId, file: CreatedFile): ParcelFileDescriptor {
        val contents = container.created.waiting(id)
        if (contents == null && file.itemId != null) {
            return item(id).let { container.created.seen(id, it.versionId); openToRead(session(id.accountId), it) }
        }
        // Nothing was written yet, so it reads as an empty file.
        val source = contents ?: container.created.draft(id)
        return ParcelFileDescriptor.open(source, ParcelFileDescriptor.MODE_READ_ONLY).also { if (contents == null) source.delete() }
    }

    /** Closing it uploads the contents: the first ones make the file, and later ones a new version. */
    private suspend fun openCreatedToWrite(id: DocumentId, file: CreatedFile, mode: String): ParcelFileDescriptor {
        val draft = container.created.draft(id)
        val startsEmpty = 't' in mode || mode == "w"
        val contents = container.created.waiting(id)
        val isNew = file.itemId == null && contents == null
        try {
            if (!startsEmpty && !isNew) {
                contents?.copyTo(draft, overwrite = true)
                    ?: item(id).let {
                        session(id.accountId).transfers.download(it.id, it.versionId, draft) { _, _ -> }
                        container.created.seen(id, it.versionId)
                    }
            }
        } catch (e: Exception) {
            draft.delete()
            throw e
        }
        // A new file is made even if nothing was written into it.
        return openDraft(draft, mode, savesUnchanged = startsEmpty || isNew) { save ->
            if (save) container.createdUploads.save(id, draft) else draft.delete()
        }
    }

    override fun openDocumentThumbnail(documentId: String, sizeHint: android.graphics.Point?, signal: CancellationSignal?): AssetFileDescriptor {
        val id = parse(documentId)
        val file = blocking(signal) { session(id.accountId).thumbnails.file(item(id)) } ?: throw FileNotFoundException()
        return AssetFileDescriptor(ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY), 0, AssetFileDescriptor.UNKNOWN_LENGTH)
    }

    // ---- Changes ---------------------------------------------------------

    override fun createDocument(parentDocumentId: String, mimeType: String, displayName: String): String {
        val parent = parse(parentDocumentId)
        val folderId = parent.itemId ?: throw FileNotFoundException(requireContext().getString(R.string.cannot_add_here))
        return changing(parent.accountId) { session ->
            if (mimeType == Document.MIME_TYPE_DIR) {
                val taken = session.files.allItems(ItemSource.Folder(folderId)).map { it.name }.toSet()
                parent.of(session.files.createFolder(folderId, Names.unique(displayName, taken))).toString()
            } else {
                if (!session.files.item(folderId).can(Capability.CREATE)) {
                    throw FileNotFoundException(requireContext().getString(R.string.cannot_add_here))
                }
                // The first contents make it on the server, so its history doesn't start with an empty file.
                container.created.create(parent.accountId, folderId, withExtension(displayName, mimeType), mimeType).toString()
            }
        }
    }

    /** Apps often leave the extension to the storage. */
    private fun withExtension(name: String, mimeType: String): String {
        val extension = MimeTypeMap.getSingleton().getExtensionFromMimeType(mimeType) ?: return name
        return if (mimeType == "application/octet-stream" || mimeTypeFor(name) == mimeType) name else "$name.$extension"
    }

    /** The id stays the same, which returning null says. */
    override fun renameDocument(documentId: String, displayName: String): String? {
        val id = parse(documentId)
        changing(id.accountId) {
            if (container.created.find(id) != null) container.created.rename(id, displayName, it.files)
            else it.files.rename(id.item(), displayName)
        }
        return null
    }

    /** Puts it in the trash, as deleting does everywhere in Platrium. */
    override fun deleteDocument(documentId: String) {
        val id = parse(documentId)
        changing(id.accountId) {
            val itemId = if (container.created.find(id) != null) container.created.delete(id, it.files)
            else id.item().also { item -> it.files.moveToTrash(listOf(item)) }
            container.kept.remove(id.accountId, listOfNotNull(itemId))
        }
        revokeDocumentPermission(documentId)
    }

    override fun moveDocument(sourceDocumentId: String, sourceParentDocumentId: String?, targetParentDocumentId: String): String {
        val (source, target) = pair(sourceDocumentId, targetParentDocumentId)
        changing(source.accountId) { it.files.move(itemId(source), target.item()) }
        return sourceDocumentId
    }

    override fun copyDocument(sourceDocumentId: String, targetParentDocumentId: String): String {
        val (source, target) = pair(sourceDocumentId, targetParentDocumentId)
        return changing(source.accountId) {
            target.of(it.files.copyInto(target.item(), listOf(it.files.item(itemId(source)))).single()).toString()
        }
    }

    // ---- Helpers ---------------------------------------------------------

    private fun authority() = authority(requireContext())
    private fun parse(id: String) = DocumentId.parse(id) ?: throw FileNotFoundException(id)
    private fun DocumentId.item() = itemId ?: throw FileNotFoundException(requireContext().getString(R.string.cannot_add_here))

    /** The id on the server. A file another app created has none until something is written into it. */
    private fun itemId(id: DocumentId): String {
        val created = container.created.find(id) ?: return id.item()
        return created.itemId ?: throw FileNotFoundException(created.name)
    }

    /** A created file as it is on this device, while the server doesn't have it or its newest contents. */
    private fun onDevice(id: DocumentId): DriveItem? {
        val file = container.created.find(id) ?: return null
        val contents = container.created.waiting(id)
        return if (file.itemId != null && contents == null) null else file.asItem(id, contents)
    }

    private fun pair(source: String, target: String): Pair<DocumentId, DocumentId> {
        val from = parse(source)
        val to = parse(target)
        // The system then copies the contents through this app itself.
        if (from.accountId != to.accountId) throw UnsupportedOperationException("The accounts differ.")
        return from to to
    }

    private suspend fun session(accountId: String): AccountSession = container.accounts.sessionFor(accountId) ?: run {
        if (container.accounts.all().none { it.first.id == accountId }) throw FileNotFoundException(accountId)
        // The picker offers to open the app, where the user can sign in again.
        val open = PendingIntent.getActivity(
            requireContext(), 0, Intent(requireContext(), MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE,
        )
        throw AuthenticationRequiredException(IllegalStateException("Signed out"), open)
    }

    private suspend fun item(id: DocumentId): DriveItem {
        val session = session(id.accountId)
        val itemId = itemId(id)
        return try {
            session.files.item(itemId)
        } catch (e: GraphQLException) {
            if (!e.isNetwork) throw e
            // Without a connection, what is kept on this device can still be opened.
            container.kept.refresh()
            container.kept.kept.value[id.accountId].orEmpty().firstOrNull { it.itemId == itemId }?.asItem() ?: throw e
        }
    }

    private fun <T> changing(accountId: String, block: suspend (AccountSession) -> T): T = blocking {
        try {
            block(session(accountId))
        } finally {
            container.changes.changed(accountId)
        }
    }

    /** Runs [block] to its end, and reports what goes wrong the way the caller expects. */
    private fun <T> blocking(signal: CancellationSignal? = null, block: suspend () -> T): T = try {
        runBlocking {
            val job = checkNotNull(coroutineContext[Job])
            signal?.setOnCancelListener { job.cancel() }
            block()
        }
    } catch (e: CancellationException) {
        throw android.os.OperationCanceledException(e.message)
    } catch (e: FileNotFoundException) {
        throw e
    } catch (e: SecurityException) {
        throw e // AuthenticationRequiredException is one.
    } catch (e: Exception) {
        throw FileNotFoundException(userMessage(e)).apply { initCause(e) }
    }

    companion object {
        private const val EDITS = "edits"
        private const val EDIT_AGE_MILLIS = 24L * 60 * 60 * 1000

        /** Drops files an earlier run of the app never got to upload or delete. */
        fun clearOldEdits(context: Context) {
            val oldest = System.currentTimeMillis() - EDIT_AGE_MILLIS
            File(context.cacheDir, EDITS).listFiles()?.filter { it.lastModified() < oldest }?.forEach { it.deleteRecursively() }
        }

        private const val MAX_DEPTH = 100

        private val ROOT_COLUMNS = arrayOf(
            Root.COLUMN_ROOT_ID, Root.COLUMN_DOCUMENT_ID, Root.COLUMN_TITLE, Root.COLUMN_SUMMARY, Root.COLUMN_ICON, Root.COLUMN_FLAGS,
        )
        private val DOCUMENT_COLUMNS = arrayOf(
            Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE, Document.COLUMN_SIZE,
            Document.COLUMN_LAST_MODIFIED, Document.COLUMN_FLAGS,
        )

        private fun authority(context: Context) = "${context.packageName}.documents"

        /** Makes open pickers read their folder again. A change is announced to everything below its address. */
        fun filesChanged(context: Context) {
            val documents = Uri.Builder().scheme("content").authority(authority(context)).appendPath("document").build()
            context.contentResolver.notifyChange(documents, null)
        }

        fun accountsChanged(context: Context) =
            context.contentResolver.notifyChange(DocumentsContract.buildRootsUri(authority(context)), null)
    }
}
