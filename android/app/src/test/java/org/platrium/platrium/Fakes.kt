package org.platrium.platrium

import java.io.File
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import org.junit.rules.TestWatcher
import org.junit.runner.Description
import org.platrium.platrium.core.transfer.FileTransfers
import org.platrium.platrium.core.transfer.OnProgress
import org.platrium.platrium.core.transfer.RangeReader
import org.platrium.platrium.core.transfer.SavedVersion
import org.platrium.platrium.core.transfer.TransferFailure
import org.platrium.platrium.core.transfer.UploadAnswer
import org.platrium.platrium.core.transfer.UploadJob
import org.platrium.platrium.data.files.Breadcrumb
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.Drive
import org.platrium.platrium.data.files.ConfidentialityTag
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.DriveList
import org.platrium.platrium.data.files.DriveStorage
import org.platrium.platrium.data.files.FileVersion
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.SearchHit
import org.platrium.platrium.data.files.SearchPage
import org.platrium.platrium.data.files.SearchQuery
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.ItemDetails
import org.platrium.platrium.data.files.ItemColor
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.Page
import org.platrium.platrium.data.files.TrashedItem
import uniffi.platrium_sdk.DownloadSink
import uniffi.platrium_sdk.FileOpener

val ALL = setOf(
    Capability.SHARE, Capability.DOWNLOAD, Capability.EDIT, Capability.CREATE, Capability.MOVE, Capability.TRASH, Capability.DELETE,
)

fun file(id: String, name: String = id, parent: String? = "root", size: Long = 1, updated: String = "", can: Set<String> = ALL) =
    DriveItem(id, parent, name, isFolder = false, size = size, updatedAt = updated, versionId = "v-$id", capabilities = can)

fun folder(id: String, name: String = id, parent: String? = "root", can: Set<String> = ALL) =
    DriveItem(id, parent, name, isFolder = true, capabilities = can)

/** View models run their work on the main dispatcher, which tests have to provide. */
@OptIn(ExperimentalCoroutinesApi::class)
class MainDispatcherRule(val dispatcher: TestDispatcher = UnconfinedTestDispatcher()) : TestWatcher() {
    override fun starting(description: Description) = Dispatchers.setMain(dispatcher)
    override fun finished(description: Description) = Dispatchers.resetMain()
}

/** An in-memory drive. */
class FakeFiles(vararg items: DriveItem) : FilesRepository {
    val items = items.associateBy { it.id }.toMutableMap()
    val trash = mutableMapOf<String, TrashedItem>()
    val shared = mutableListOf<DriveItem>()

    /** The last one first. */
    val opened = mutableListOf<String>()
    var tags = listOf<ConfidentialityTag>()

    /** The versions of every file, newest first. */
    var versions = listOf<FileVersion>()

    /** Thrown by the next call of any kind, and by every one after it until cleared. */
    var failure: GraphQLException? = null
    var pageSize = 2

    /** The bytes in each drive, which may hold 100. */
    var used = 0L
    private var made = 0

    /** What each list was the last time, like the real cache. */
    private val savedLists = mutableMapOf<Any, Any>()

    @Suppress("UNCHECKED_CAST")
    private fun <T : Any> list(key: Any, saved: Boolean, read: () -> T): T {
        if (saved) return savedLists[key] as T? ?: throw GraphQLException("not saved")
        check()
        return read().also { savedLists[key] = it }
    }

    override suspend fun forgetSavedLists() = savedLists.clear()

    private fun check() {
        failure?.let { throw it }
    }

    private fun get(id: String) = items[id] ?: throw GraphQLException("", "NOT_FOUND")

    override suspend fun drives(saved: Boolean): DriveList = list("drives", saved) {
        DriveList("Alice", "Acme", items.values.filter { it.isDriveRoot }.map { Drive(it, isShared = it.id != "root", DriveStorage(used, 0, 100, countsVersions = false)) }, true)
    }

    override suspend fun items(source: ItemSource, after: String?, saved: Boolean): Page<DriveItem> = list(source to after, saved) {
        val all = when (source) {
            is ItemSource.Folder -> items.values.filter { it.parentId == get(source.id).id }
            ItemSource.SharedWithMe -> shared
            ItemSource.Recent -> opened.mapNotNull { items[it] }
        }
        val start = after?.toInt() ?: 0
        val end = start + pageSize
        Page(all.drop(start).take(pageSize), if (end < all.size) "$end" else null)
    }

    override suspend fun recentFiles(count: Int, saved: Boolean): List<DriveItem> = list("home", saved) {
        opened.mapNotNull { items[it] }.take(count)
    }

    /** Every search that was sent. */
    val searches = mutableListOf<SearchQuery>()

    override suspend fun search(query: SearchQuery, after: String?): SearchPage {
        searches += query
        check()
        val found = items.values.filter { query.text.lowercase() in it.name.lowercase() }
        val start = after?.toInt() ?: 0
        val end = start + pageSize
        return SearchPage(found.drop(start).take(pageSize).map { SearchHit(it, emptyList()) }, if (end < found.size) "$end" else null)
    }

    override suspend fun confidentialityTags(saved: Boolean): List<ConfidentialityTag> = list("tags", saved) { tags }

    override suspend fun noteOpened(fileId: String) {
        check()
        opened.remove(fileId)
        opened.add(0, fileId)
    }

    override suspend fun setColor(folderId: String, color: ItemColor?) {
        check()
        items[folderId] = get(folderId).copy(color = color)
    }

    override suspend fun setConfidentiality(id: String, tagId: String?) {
        check()
        items[id] = get(id).copy(ownTagId = tagId, confidentiality = tags.firstOrNull { it.id == tagId })
    }

    override suspend fun item(id: String): DriveItem {
        check()
        return get(id)
    }

    override suspend fun details(id: String, saved: Boolean): ItemDetails = list(id, saved) {
        val path = generateSequence(get(id).parentId) { items[it]?.parentId }.map { Breadcrumb(it, get(it).name) }.toList()
        ItemDetails(get(id), path.reversed())
    }

    override suspend fun trash(driveId: String): List<TrashedItem> {
        check()
        return if (driveId == "root") trash.values.toList() else emptyList()
    }

    override suspend fun createSharedDrive(name: String): String {
        check()
        return "drive-${++made}".also { items[it] = folder(it, name, parent = null) }
    }

    override suspend fun createFolder(parentId: String, name: String): String {
        check()
        return "folder-${++made}".also { items[it] = folder(it, name, parentId) }
    }

    override suspend fun rename(id: String, name: String) {
        check()
        items[id] = get(id).copy(name = name)
    }

    override suspend fun move(id: String, parentId: String) {
        check()
        items[id] = get(id).copy(parentId = parentId)
    }

    override suspend fun copyFile(id: String, parentId: String, name: String): String {
        check()
        return "copy-${++made}".also { items[it] = get(id).copy(id = it, parentId = parentId, name = name) }
    }

    override suspend fun versions(fileId: String): List<FileVersion> {
        check()
        return versions
    }

    override suspend fun restoreVersion(fileId: String, versionId: String) {
        check()
        val old = versions.first { it.id == versionId }
        versions = listOf(old.copy(id = "restored-${++made}", name = null, isCurrent = true)) + versions.map { it.copy(isCurrent = false) }
    }

    override suspend fun renameVersion(fileId: String, versionId: String, name: String) {
        check()
        versions = versions.map { if (it.id == versionId) it.copy(name = name.ifEmpty { null }) else it }
    }

    override suspend fun deleteVersion(fileId: String, versionId: String) {
        check()
        versions = versions.filter { it.id != versionId }
    }

    override suspend fun moveToTrash(ids: List<String>) {
        check()
        ids.forEach { trash[it] = TrashedItem(checkNotNull(items.remove(it)), "", "") }
    }

    override suspend fun restore(ids: List<String>) {
        check()
        ids.forEach { items[it] = checkNotNull(trash.remove(it)).item }
    }

    override suspend fun deleteForever(ids: List<String>) {
        check()
        ids.forEach(trash::remove)
    }
}

/** Transfers that end at once, or as the test says. */
class FakeTransfers : FileTransfers {
    val uploads = mutableListOf<UploadJob>()
    val downloads = mutableListOf<String>()
    var onUpload: suspend (UploadJob, String) -> UploadAnswer = { _, _ -> UploadAnswer(emptyList(), emptyMap()) }
    var onSave: suspend (DownloadSink, String) -> List<TransferFailure> = { _, _ -> emptyList() }
    var onDownload: suspend (File) -> Unit = { it.writeText("contents") }

    override suspend fun upload(job: UploadJob, opener: FileOpener, transferId: String): UploadAnswer {
        uploads += job
        return onUpload(job, transferId)
    }

    override suspend fun save(itemIds: List<String>, sink: DownloadSink, transferId: String) = onSave(sink, transferId)

    override suspend fun download(fileId: String, versionId: String?, target: File, onProgress: OnProgress) {
        downloads += fileId
        onDownload(target)
    }

    override suspend fun openRanges(fileId: String, versionId: String?) = RangeReader(0) { _, _ -> ByteArray(0) }

    /** The contents of each version of each file, by file id, and the names files were made with. */
    val versions = mutableMapOf<String, MutableList<String>>()
    val names = mutableListOf<String>()

    /** Runs before each write of a whole file, to fail or wait. */
    var onWrite: suspend () -> Unit = {}

    /** The versions that new contents were said to be made from. */
    val bases = mutableListOf<String?>()

    override suspend fun uploadFile(parentId: String, name: String, file: File): SavedVersion {
        val contents = file.readText()
        onWrite()
        names += name
        val id = "made-${names.size}"
        versions[id] = mutableListOf(contents)
        return SavedVersion(id, "$id v1")
    }

    override suspend fun replaceContents(fileId: String, name: String, file: File, base: String?): SavedVersion {
        val contents = file.readText()
        onWrite()
        bases += base
        versions.getValue(fileId) += contents
        return SavedVersion(fileId, "$fileId v${versions.getValue(fileId).size}")
    }
}
