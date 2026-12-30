package org.platrium.platrium.documents

import android.provider.DocumentsContract.Document
import java.io.File
import java.time.Instant
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.DriveItem

/** A created file as other apps see it before the server has [contents], which are null if nothing was written yet. */
fun CreatedFile.asItem(id: DocumentId, contents: File?) = DriveItem(
    id = checkNotNull(id.itemId), parentId = folderId, name = name, isFolder = false, size = contents?.length() ?: 0, mimeType = mimeType,
    updatedAt = contents?.let { Instant.ofEpochMilli(it.lastModified()).toString() }.orEmpty(),
    capabilities = setOf(Capability.EDIT, Capability.DOWNLOAD, Capability.TRASH),
)

/** What another app may do with an item, as the flags the system's file picker understands. */
fun documentFlags(item: DriveItem): Int {
    var flags = 0
    fun allow(flag: Int, condition: Boolean) {
        if (condition) flags = flags or flag
    }
    allow(Document.FLAG_DIR_SUPPORTS_CREATE, item.isFolder && item.can(Capability.CREATE))
    allow(Document.FLAG_SUPPORTS_WRITE, !item.isFolder && item.can(Capability.EDIT) && item.can(Capability.DOWNLOAD))
    allow(Document.FLAG_SUPPORTS_RENAME, !item.isDriveRoot && item.can(Capability.EDIT))
    allow(Document.FLAG_SUPPORTS_DELETE, item.canTrash)
    allow(Document.FLAG_SUPPORTS_MOVE, !item.isDriveRoot && item.can(Capability.MOVE))
    allow(Document.FLAG_SUPPORTS_THUMBNAIL, item.hasThumbnail)
    allow(Document.FLAG_SUPPORTS_COPY, !item.isFolder && item.can(Capability.DOWNLOAD) && !CreatedFiles.isNew(item.id))
    return flags
}
