package org.platrium.platrium.core.transfer

import java.io.File
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.Names

/** Downloads into a file next to [target], which only gets its real name once it is complete. */
private suspend fun fetch(item: DriveItem, target: File, transfers: FileTransfers, onProgress: OnProgress): File {
    val folder = checkNotNull(target.parentFile)
    folder.mkdirs()
    val partial = File.createTempFile("partial", null, folder.parentFile)
    try {
        transfers.download(item.id, item.versionId, partial, onProgress)
        folder.mkdirs()
        if (!partial.renameTo(target)) throw java.io.IOException("Couldn't store the file on this device.")
        return target
    } finally {
        partial.delete()
    }
}

data class KeptFile(val itemId: String, val versionId: String, val file: File) {
    val name: String get() = file.name

    /** What is known of it without asking the server. */
    fun asItem() = DriveItem(
        id = itemId, parentId = null, name = name, isFolder = false, size = file.length(), mimeType = mimeTypeFor(name),
        versionId = versionId, capabilities = setOf(Capability.DOWNLOAD),
    )
}

/**
 * Files the user chose to keep on this device. They stay until the user removes them, and
 * open without a connection. Stored as `<account>/<item>/<version>/<name>`, so the folder
 * itself is the list.
 */
class KeptFiles(private val root: File, private val dispatcher: CoroutineDispatcher = Dispatchers.IO) {
    private val _kept = MutableStateFlow<Map<String, List<KeptFile>>>(emptyMap())

    /** By account id. */
    val kept: StateFlow<Map<String, List<KeptFile>>> = _kept.asStateFlow()

    suspend fun refresh() = withContext(dispatcher) { reread() }

    /** The kept copy of exactly this version, if there is one. */
    fun file(accountId: String, item: DriveItem): File? =
        // It may have been renamed on the server since.
        location(accountId, item)?.let { place -> place.takeIf { it.isFile } ?: place.parentFile?.listFiles()?.firstOrNull { it.isFile } }

    /** Whether any version of the file is kept. */
    fun has(accountId: String, itemId: String): Boolean = kept.value[accountId].orEmpty().any { it.itemId == itemId }

    suspend fun keep(accountId: String, item: DriveItem, transfers: FileTransfers, onProgress: OnProgress = { _, _ -> }) {
        withContext(dispatcher) {
            val target = location(accountId, item) ?: throw java.io.IOException("Only files can be kept on this device.")
            if (!target.isFile) fetch(item, target, transfers, onProgress)
            // Older versions, and the same one under an old name, are no longer needed.
            val version = checkNotNull(target.parentFile)
            version.listFiles()?.filter { it != target }?.forEach { it.delete() }
            version.parentFile?.listFiles()?.filter { it != version }?.forEach { it.deleteRecursively() }
            reread()
        }
    }

    suspend fun remove(accountId: String, itemIds: Collection<String>) = withContext(dispatcher) {
        itemIds.forEach { File(accountFolder(accountId), Names.forDevice(it)).deleteRecursively() }
        reread()
    }

    suspend fun removeAccount(accountId: String) = withContext(dispatcher) {
        accountFolder(accountId).deleteRecursively()
        reread()
    }

    private fun reread() {
        _kept.value = folders(root).associate { account ->
            account.name to folders(account).flatMap { item ->
                folders(item).flatMap { version ->
                    version.listFiles().orEmpty().filter { it.isFile }.map { KeptFile(item.name, version.name, it) }
                }
            }.sortedWith(compareBy(Names.naturalOrder) { it.name })
        }
    }

    private fun folders(of: File): List<File> = of.listFiles().orEmpty().filter { it.isDirectory }
    private fun accountFolder(accountId: String) = File(root, Names.forDevice(accountId))

    private fun location(accountId: String, item: DriveItem): File? {
        val version = item.versionId ?: return null
        return File(accountFolder(accountId), "${Names.forDevice(item.id)}/${Names.forDevice(version)}/${Names.forDevice(item.name)}")
    }
}

/**
 * Files fetched only to be looked at. Kept per version, so a new version is never shown as
 * the old one. The system may empty it, and so does the app after a while.
 */
class PreviewCache(private val root: File, private val dispatcher: CoroutineDispatcher = Dispatchers.IO) {
    suspend fun get(item: DriveItem, transfers: FileTransfers, onProgress: OnProgress = { _, _ -> }): File =
        withContext(dispatcher) {
            val version = item.versionId ?: throw java.io.IOException("Only files can be opened.")
            val target = File(root, "${Names.forDevice(version)}/${Names.forDevice(item.name)}")
            if (target.isFile) {
                target.parentFile?.setLastModified(System.currentTimeMillis())
                target
            } else {
                fetch(item, target, transfers, onProgress)
            }
        }

    /** Deletes what nobody looked at for [ageMillis]. Zero deletes everything. */
    suspend fun prune(ageMillis: Long) = withContext(dispatcher) {
        val now = System.currentTimeMillis()
        root.listFiles()?.filter { now - it.lastModified() >= ageMillis }?.forEach { it.deleteRecursively() }
    }
}

/** A file's contents on this device: the kept copy if there is one, else the preview cache's. */
class LocalCopies(val kept: KeptFiles, val previews: PreviewCache) {
    suspend fun get(accountId: String, item: DriveItem, transfers: FileTransfers, onProgress: OnProgress = { _, _ -> }): File =
        kept.file(accountId, item) ?: if (kept.has(accountId, item.id)) {
            // What is kept is an older version, so this is the time to replace it.
            kept.keep(accountId, item, transfers, onProgress)
            kept.file(accountId, item) ?: throw java.io.IOException("Couldn't store the file on this device.")
        } else {
            previews.get(item, transfers, onProgress)
        }
}
