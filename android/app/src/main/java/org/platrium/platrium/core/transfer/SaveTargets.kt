package org.platrium.platrium.core.transfer

import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Environment
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import android.provider.MediaStore.Downloads
import android.webkit.MimeTypeMap
import java.io.File
import org.platrium.platrium.data.files.Names

/** The MIME type for a name. One the system doesn't know must not make it add an extension. */
fun mimeTypeFor(name: String): String =
    MimeTypeMap.getSingleton().getMimeTypeFromExtension(name.substringAfterLast('.', "").lowercase())
        ?: "application/octet-stream"

/** Saves into the device's own Downloads folder, under `Download/Platrium`. Needs no permission. */
class DownloadsTarget(context: Context) : SaveTarget {
    private val resolver = context.contentResolver

    /** A folder is known by its path, a file by its row in the system's media database. */
    private sealed interface Place {
        data class Folder(val path: String) : Place
        data class Item(val uri: Uri) : Place
    }

    private val files = object : TreeSink<Place>() {
        override fun makeFolder(parent: Place?, name: String): Place? {
            val base = (parent as Place.Folder?)?.path ?: ROOT
            var folder = onDisk("$base/${Names.forDevice(name)}")
            // Inside a folder made here, nothing can be in the way.
            var n = 2
            while (parent == null && folder.exists()) folder = onDisk("$base/${Names.forDevice("$name ${n++}")}")
            return if (folder.mkdirs() || folder.isDirectory) Place.Folder("$base/${folder.name}") else null
        }

        override fun makeFile(parent: Place?, name: String, size: Long): OpenedFile<Place>? {
            val values = ContentValues().apply {
                put(Downloads.DISPLAY_NAME, Names.forDevice(name))
                put(Downloads.MIME_TYPE, mimeTypeFor(name))
                put(Downloads.RELATIVE_PATH, (parent as Place.Folder?)?.path ?: ROOT)
                put(Downloads.IS_PENDING, 1)
            }
            // The system picks another name when this one is taken.
            val uri = resolver.insert(Downloads.EXTERNAL_CONTENT_URI, values) ?: return null
            val descriptor = resolver.openFileDescriptor(uri, "w")
            if (descriptor == null) {
                resolver.delete(uri, null, null)
                return null
            }
            return OpenedFile(Place.Item(uri), descriptor.detachFd())
        }

        override fun complete(file: Place) {
            resolver.update((file as Place.Item).uri, ContentValues().apply { put(Downloads.IS_PENDING, 0) }, null, null)
        }

        override fun discard(file: Place) {
            resolver.delete((file as Place.Item).uri, null, null)
        }
    }

    override val sink: TreeSink<*> = files
    override val isDownloads = true
    override fun savedUri(): Uri? = (files.saved.singleOrNull() as? Place.Item)?.uri

    @Suppress("DEPRECATION") // Making a folder in Downloads has no other way, and is allowed.
    private fun onDisk(path: String) = File(Environment.getExternalStorageDirectory(), path)

    private companion object {
        val ROOT = "${Environment.DIRECTORY_DOWNLOADS}/Platrium"
    }
}

/** Saves into a folder the user picked, on this device or in another app's storage. */
class PickedFolderTarget(context: Context, private val access: UriAccess, private val tree: Uri) : SaveTarget {
    private val resolver = context.contentResolver
    private val root = DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))

    init {
        access.hold(tree, FLAGS)
    }

    override val sink = object : TreeSink<Uri>() {
        // Here too the storage picks another name when one is taken.
        override fun makeFolder(parent: Uri?, name: String): Uri? =
            DocumentsContract.createDocument(resolver, parent ?: root, Document.MIME_TYPE_DIR, Names.forDevice(name))

        override fun makeFile(parent: Uri?, name: String, size: Long): OpenedFile<Uri>? {
            val uri = DocumentsContract.createDocument(resolver, parent ?: root, mimeTypeFor(name), Names.forDevice(name))
                ?: return null
            val descriptor = resolver.openFileDescriptor(uri, "w")
            if (descriptor == null) {
                discard(uri)
                return null
            }
            return OpenedFile(uri, descriptor.detachFd())
        }

        override fun complete(file: Uri) = Unit

        override fun discard(file: Uri) {
            DocumentsContract.deleteDocument(resolver, file)
        }
    }

    override fun savedUri(): Uri? = sink.saved.singleOrNull()

    override fun release() = access.release(tree, FLAGS)

    private companion object {
        const val FLAGS = Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION
    }
}
