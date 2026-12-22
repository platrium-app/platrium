package org.platrium.platrium.core.transfer

import android.content.ContentResolver
import android.content.Context
import android.content.Intent
import android.database.Cursor
import android.net.Uri
import android.os.ParcelFileDescriptor
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.provider.OpenableColumns
import android.system.ErrnoException
import android.system.Os
import android.system.OsConstants
import java.io.File
import java.io.IOException

/**
 * Keeps the app's access to what the user picked until a transfer no longer needs it.
 * Without this, access ends with the screen that asked for it.
 */
class UriAccess(private val resolver: ContentResolver) {
    private val holders = mutableMapOf<Uri, Int>()

    @Synchronized
    fun hold(uri: Uri, flags: Int) {
        try {
            resolver.takePersistableUriPermission(uri, flags)
        } catch (_: SecurityException) {
            // Not every app offers lasting access. What it gave is enough while the app is open.
            return
        }
        holders.merge(uri, 1, Int::plus)
    }

    @Synchronized
    fun release(uri: Uri, flags: Int) {
        val left = (holders[uri] ?: return) - 1
        if (left > 0) {
            holders[uri] = left
            return
        }
        holders.remove(uri)
        try {
            resolver.releasePersistableUriPermission(uri, flags)
        } catch (_: SecurityException) {
            // Already gone.
        }
    }
}

/** Files, photos or one folder the user picked in one of the system's pickers. */
class PickedContent(
    private val context: Context,
    private val access: UriAccess,
    private val uris: List<Uri>,
    private val isFolder: Boolean,
) : PickedFiles {
    private val resolver = context.contentResolver
    private val copies = File(context.cacheDir, "uploads/${FOLDERS.incrementAndGet()}-${System.nanoTime()}")

    init {
        uris.forEach { access.hold(it, Intent.FLAG_GRANT_READ_URI_PERMISSION) }
    }

    /** What the user picked, by name. Reads from other apps, so call it off the main thread. */
    fun names(): List<String> = uris.map { uri ->
        val document = if (isFolder) DocumentsContract.buildDocumentUriUsingTree(uri, DocumentsContract.getTreeDocumentId(uri)) else uri
        try {
            resolver.query(document, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)
                ?.use { row -> if (row.moveToFirst()) row.text(OpenableColumns.DISPLAY_NAME) else null }
        } catch (_: Exception) {
            null
        } ?: uri.lastPathSegment.orEmpty().substringAfterLast('/')
    }

    override fun nodes(): List<LocalNode> =
        if (isFolder) uris.map(::pickedFolder) else uris.map(::pickedFile)

    override fun release() {
        uris.forEach { access.release(it, Intent.FLAG_GRANT_READ_URI_PERMISSION) }
        copies.deleteRecursively()
    }

    override fun openFile(token: String): Int = try {
        if (token.startsWith("/")) {
            ParcelFileDescriptor.open(File(token), ParcelFileDescriptor.MODE_READ_ONLY).detachFd()
        } else {
            openContent(Uri.parse(token))
        }
    } catch (_: Exception) {
        -1
    }

    private fun openContent(uri: Uri): Int {
        val descriptor = resolver.openFileDescriptor(uri, "r") ?: return -1
        if (canSeek(descriptor)) return descriptor.detachFd()
        // The SDK reads from any position, which a pipe can't do.
        descriptor.close()
        val copy = copy(uri)
        return ParcelFileDescriptor.open(copy, ParcelFileDescriptor.MODE_READ_ONLY).detachFd().also { copy.delete() }
    }

    private fun canSeek(descriptor: ParcelFileDescriptor): Boolean = try {
        Os.lseek(descriptor.fileDescriptor, 0, OsConstants.SEEK_CUR)
        true
    } catch (_: ErrnoException) {
        false
    }

    private fun copy(uri: Uri): File {
        copies.mkdirs()
        val file = File.createTempFile("copy", null, copies)
        val input = resolver.openInputStream(uri) ?: throw IOException("The file can't be read.")
        input.use { from -> file.outputStream().use { from.copyTo(it) } }
        return file
    }

    private fun pickedFile(uri: Uri): LocalNode {
        val columns = arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE)
        val found = resolver.query(uri, columns, null, null, null)?.use { row ->
            if (row.moveToFirst()) row.text(OpenableColumns.DISPLAY_NAME) to row.number(OpenableColumns.SIZE) else null
        }
        val name = found?.first ?: uri.lastPathSegment?.substringAfterLast('/') ?: "file"
        found?.second?.let { return Node(name, size = it, token = uri.toString()) }
        // The upload has to know the size before it starts.
        val copy = copy(uri)
        return Node(name, size = copy.length(), token = copy.path)
    }

    private fun pickedFolder(tree: Uri): LocalNode {
        val id = DocumentsContract.getTreeDocumentId(tree)
        val name = resolver.query(
            DocumentsContract.buildDocumentUriUsingTree(tree, id), arrayOf(Document.COLUMN_DISPLAY_NAME), null, null, null,
        )?.use { row -> if (row.moveToFirst()) row.text(Document.COLUMN_DISPLAY_NAME) else null }
        return folder(tree, id, name ?: "Folder")
    }

    private fun folder(tree: Uri, id: String, name: String): LocalNode = Node(name, isFolder = true) {
        val children = mutableListOf<LocalNode>()
        val columns = arrayOf(
            Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE, Document.COLUMN_SIZE,
        )
        val rows = resolver.query(DocumentsContract.buildChildDocumentsUriUsingTree(tree, id), columns, null, null, null)
            ?: throw IOException("The folder “$name” can't be read.")
        rows.use { row ->
            while (row.moveToNext()) {
                val childId = row.text(Document.COLUMN_DOCUMENT_ID) ?: continue
                val childName = row.text(Document.COLUMN_DISPLAY_NAME) ?: continue
                val uri = DocumentsContract.buildDocumentUriUsingTree(tree, childId)
                children += when {
                    row.text(Document.COLUMN_MIME_TYPE) == Document.MIME_TYPE_DIR -> folder(tree, childId, childName)
                    else -> row.number(Document.COLUMN_SIZE)?.let { Node(childName, size = it, token = uri.toString()) }
                        ?: pickedFile(uri)
                }
            }
        }
        children
    }

    private fun Cursor.text(column: String): String? =
        getColumnIndex(column).takeIf { it >= 0 && !isNull(it) }?.let(::getString)

    private fun Cursor.number(column: String): Long? =
        getColumnIndex(column).takeIf { it >= 0 && !isNull(it) }?.let(::getLong)

    private class Node(
        override val name: String,
        override val isFolder: Boolean = false,
        override val size: Long = 0,
        override val token: String = "",
        private val list: () -> List<LocalNode> = { emptyList() },
    ) : LocalNode {
        override fun children() = list()
    }

    companion object {
        private val FOLDERS = java.util.concurrent.atomic.AtomicInteger()

        /** Drops copies left by an earlier run of the app. */
        fun clearCopies(context: Context) {
            File(context.cacheDir, "uploads").deleteRecursively()
        }
    }
}
