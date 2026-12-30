package org.platrium.platrium.data.files

import com.apollographql.apollo.ApolloClient
import com.apollographql.apollo.api.ApolloResponse
import com.apollographql.apollo.api.Mutation
import com.apollographql.apollo.api.Operation
import com.apollographql.apollo.api.Optional
import com.apollographql.apollo.api.Query
import com.apollographql.cache.normalized.FetchPolicy
import com.apollographql.cache.normalized.apolloStore
import com.apollographql.cache.normalized.doNotStore
import com.apollographql.cache.normalized.fetchPolicy
import com.apollographql.apollo.exception.ApolloNetworkException
import kotlinx.coroutines.CancellationException
import org.platrium.platrium.graphql.CopyFileMutation
import org.platrium.platrium.graphql.CreateFolderMutation
import org.platrium.platrium.graphql.CreateSharedDriveMutation
import org.platrium.platrium.graphql.DeleteFileVersionMutation
import org.platrium.platrium.graphql.DeleteForeverMutation
import org.platrium.platrium.graphql.DeleteItemsMutation
import org.platrium.platrium.graphql.GetDrivesQuery
import org.platrium.platrium.graphql.GetConfidentialityTagsQuery
import org.platrium.platrium.graphql.GetFileVersionsQuery
import org.platrium.platrium.graphql.GetFolderContentsQuery
import org.platrium.platrium.graphql.GetItemDetailsQuery
import org.platrium.platrium.graphql.GetItemQuery
import org.platrium.platrium.graphql.GetRecentFilesQuery
import org.platrium.platrium.graphql.GetTrashQuery
import org.platrium.platrium.graphql.MoveItemMutation
import org.platrium.platrium.graphql.NoteOpenedMutation
import org.platrium.platrium.graphql.RenameFileVersionMutation
import org.platrium.platrium.graphql.RenameItemMutation
import org.platrium.platrium.graphql.RestoreFileVersionMutation
import org.platrium.platrium.graphql.RestoreItemsMutation
import org.platrium.platrium.graphql.SearchQuery as ServerSearchQuery
import org.platrium.platrium.graphql.SetConfidentialityMutation
import org.platrium.platrium.graphql.SetFolderColorMutation
import org.platrium.platrium.graphql.SharedWithMeQuery
import org.platrium.platrium.graphql.fragment.DriveStorageFields
import org.platrium.platrium.graphql.fragment.ItemFields
import org.platrium.platrium.graphql.fragment.RecentFields
import org.platrium.platrium.graphql.fragment.TagFields
import org.platrium.platrium.graphql.type.DriveItemType
import org.platrium.platrium.graphql.type.DriveType
import org.platrium.platrium.graphql.type.SearchFilter
import org.platrium.platrium.graphql.type.SearchNarrowing
import org.platrium.platrium.graphql.type.SearchPlace
import org.platrium.platrium.graphql.type.SearchType
import org.platrium.platrium.graphql.type.ItemColor as ServerColor

/** Lists and changes files, folders and drives. Failures are [GraphQLException]s. */
interface FilesRepository {
    // With `saved`, these say what it was the last time. They fail if that isn't known.
    suspend fun drives(saved: Boolean = false): DriveList
    suspend fun items(source: ItemSource, after: String? = null, saved: Boolean = false): Page<DriveItem>
    suspend fun details(id: String, saved: Boolean = false): ItemDetails

    /** Forgets every saved list, because one had something the user may not see any more. */
    suspend fun forgetSavedLists()

    suspend fun item(id: String): DriveItem

    /** The first [count] of the files the user opened or edited, the latest first. */
    suspend fun recentFiles(count: Int, saved: Boolean = false): List<DriveItem>

    /** Finds files and folders by name. */
    suspend fun search(query: SearchQuery, after: String? = null): SearchPage

    /** The organization's confidentiality tags, the least confidential first. */
    suspend fun confidentialityTags(saved: Boolean = false): List<ConfidentialityTag>

    /** Puts a file on the user's list of recent files. */
    suspend fun noteOpened(fileId: String)

    /** Gives a folder a color for everyone, or takes it away. */
    suspend fun setColor(folderId: String, color: ItemColor?)

    /** Says how confidential something is, and with it everything inside. Null takes its tag away. */
    suspend fun setConfidentiality(id: String, tagId: String?)

    /** Everything in a drive's trash that the user may restore, last deleted first. */
    suspend fun trash(driveId: String): List<TrashedItem>

    /** Creates a shared drive, with the signed-in user as its admin, and returns its id. */
    suspend fun createSharedDrive(name: String): String
    suspend fun createFolder(parentId: String, name: String): String
    suspend fun rename(id: String, name: String)
    suspend fun move(id: String, parentId: String)

    /** Copies a file and returns the copy's id. Folders can't be copied. */
    suspend fun copyFile(id: String, parentId: String, name: String): String

    /** Every saved version of a file, newest first. */
    suspend fun versions(fileId: String): List<FileVersion>

    /** Makes an old version's contents current again, by adding a new version with them. */
    suspend fun restoreVersion(fileId: String, versionId: String)

    /** Labels a version. An empty name takes the label away. */
    suspend fun renameVersion(fileId: String, versionId: String, name: String)

    /** Deletes a version for good. The current one can't be deleted. */
    suspend fun deleteVersion(fileId: String, versionId: String)

    // These three change every item they can. If some couldn't be changed, they
    // throw the reason for the first one after doing the others.
    suspend fun moveToTrash(ids: List<String>)
    suspend fun restore(ids: List<String>)
    suspend fun deleteForever(ids: List<String>)
}

/** Does something that may fail without harm, such as reading a saved list. */
internal suspend fun unlessCancelled(block: suspend () -> Unit) {
    try {
        block()
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
    }
}

/** Everything in a folder, however many pages that takes. */
suspend fun FilesRepository.allItems(source: ItemSource, saved: Boolean = false): List<DriveItem> {
    val all = mutableListOf<DriveItem>()
    var cursor: String? = null
    do {
        val page = items(source, cursor, saved)
        all += page.items
        cursor = page.nextCursor
    } while (cursor != null)
    return all.distinctBy { it.id }
}

/**
 * Copies [items], which are all files, into a folder. A copy whose name is taken there,
 * as it always is next to the original, gets one of its own. Returns the copies' ids.
 */
suspend fun FilesRepository.copyInto(parentId: String, items: List<DriveItem>): List<String> {
    val taken = allItems(ItemSource.Folder(parentId)).map { it.name }.toMutableSet()
    return items.map { item ->
        val name = if (item.name in taken) Names.copyOf(item.name, taken) else item.name
        taken += name
        copyFile(item.id, parentId, name)
    }
}

internal fun ItemFields.toDriveItem(sharedRole: String? = null) = DriveItem(
    id = id,
    parentId = parentId,
    name = name,
    isFolder = type == DriveItemType.FOLDER,
    size = onFile?.size,
    mimeType = onFile?.mimeType,
    createdAt = createdAt,
    updatedAt = updatedAt,
    versionId = onFile?.versionId,
    isProcessing = onFile?.processing == true,
    hasThumbnail = onFile?.hasThumbnail == true,
    capabilities = myCapabilities.toSet(),
    sharedRole = sharedRole,
    color = ItemColor.of(onFolder?.color?.rawValue),
    confidentiality = confidentiality?.tagFields?.toTag(),
    ownTagId = ownConfidentiality?.id,
)

private fun TagFields.toTag() = ConfidentialityTag(id, name, description, ItemColor.of(color.rawValue))

internal fun SearchFilters.toServer(): SearchFilter? {
    if (isEmpty) return null
    val range = modified?.range()
    return SearchFilter(
        types = Optional.presentIfNotNull(kind?.let { listOf(SearchType.safeValueOf(it.name)) }),
        modifiedFrom = Optional.presentIfNotNull(range?.first?.toString()),
        modifiedBefore = Optional.presentIfNotNull(range?.second?.toString()),
        place = Optional.presentIfNotNull(
            when (place) {
                SearchFilters.Place.MyDrive -> SearchPlace.MY_DRIVE
                SearchFilters.Place.SharedWithMe -> SearchPlace.SHARED_WITH_ME
                is SearchFilters.Place.Drive, null -> null
            },
        ),
        driveId = Optional.presentIfNotNull((place as? SearchFilters.Place.Drive)?.id),
        ownerId = Optional.presentIfNotNull(owner?.id),
    )
}

private fun DriveStorageFields.toDriveStorage() = DriveStorage(storageUsed, versionsUsed, storageQuota, countsVersions)

private fun RecentFields.toDriveItem() =
    file.itemFields.toDriveItem().copy(activity = Activity(if (edited) Activity.Kind.EDITED else Activity.Kind.OPENED, at))

/** Unwraps a response, turning transport and GraphQL errors into one exception type. */
internal fun <D : Operation.Data> ApolloResponse<D>.dataOrFail(): D {
    data?.let { if (!hasErrors()) return it }
    val error = errors?.firstOrNull()
    throw GraphQLException(
        message = error?.message ?: exception?.message.orEmpty(),
        code = error?.extensions?.get("code") as? String,
        isNetwork = error == null && exception is ApolloNetworkException,
    )
}

/** The most items the server changes in one call. */
internal const val MAX_BULK = 200

/**
 * Changes all of [ids], as many at a time as the server takes. [send] returns the
 * first failure of its batch. The other items are done even then, and the first
 * failure overall is thrown at the end.
 */
internal suspend fun inBulk(ids: List<String>, send: suspend (List<String>) -> GraphQLException?) {
    var failure: GraphQLException? = null
    for (batch in ids.chunked(MAX_BULK)) {
        val failed = send(batch)
        failure = failure ?: failed
    }
    failure?.let { throw it }
}

class GraphQLFilesRepository(private val apollo: ApolloClient) : FilesRepository {
    private suspend fun <D : Query.Data> read(query: Query<D>): D = apollo.query(query).execute().dataOrFail()

    /** Saves the server's answer, or with [saved] gives the last one. */
    private suspend fun <D : Query.Data> readList(query: Query<D>, saved: Boolean): D =
        apollo.query(query).fetchPolicy(if (saved) FetchPolicy.CacheOnly else FetchPolicy.NetworkOnly).doNotStore(false).execute().dataOrFail()

    override suspend fun forgetSavedLists() {
        apollo.apolloStore.clearAll()
    }

    private suspend fun <D : Mutation.Data> change(mutation: Mutation<D>): D = apollo.mutation(mutation).execute().dataOrFail()

    override suspend fun drives(saved: Boolean): DriveList {
        val data = readList(GetDrivesQuery(), saved)
        return DriveList(
            userName = data.me.displayName,
            organization = data.me.tenantName,
            drives = data.drives.map {
                Drive(
                    item = it.itemFields.toDriveItem(),
                    isShared = it.driveMetadata?.driveStorageFields?.driveType == DriveType.SHARED,
                    storage = it.driveMetadata?.driveStorageFields?.toDriveStorage(),
                )
            },
            canCreateSharedDrive = data.canCreateSharedDrive,
        )
    }

    override suspend fun items(source: ItemSource, after: String?, saved: Boolean): Page<DriveItem> {
        val first = Optional.present(PAGE_SIZE)
        val cursor = Optional.presentIfNotNull(after)
        return when (source) {
            is ItemSource.Folder -> readList(GetFolderContentsQuery(source.id, first, cursor), saved).folderContents.let { page ->
                Page(
                    items = page.edges.map { it.node.itemFields.toDriveItem() },
                    nextCursor = page.pageInfo.endCursor?.takeIf { page.pageInfo.hasNextPage },
                )
            }
            ItemSource.SharedWithMe -> readList(SharedWithMeQuery(first, cursor), saved).sharedWithMe.let { page ->
                Page(
                    items = page.edges.map { it.node.item.itemFields.toDriveItem(sharedRole = it.node.role) },
                    nextCursor = page.pageInfo.endCursor?.takeIf { page.pageInfo.hasNextPage },
                )
            }
            ItemSource.Recent -> readList(GetRecentFilesQuery(first, cursor), saved).recentFiles.let { page ->
                Page(
                    items = page.edges.map { it.node.recentFields.toDriveItem() },
                    nextCursor = page.pageInfo.endCursor?.takeIf { page.pageInfo.hasNextPage },
                )
            }
        }
    }

    override suspend fun recentFiles(count: Int, saved: Boolean): List<DriveItem> =
        readList(GetRecentFilesQuery(Optional.present(count)), saved).recentFiles.edges.map { it.node.recentFields.toDriveItem() }

    override suspend fun search(query: SearchQuery, after: String?): SearchPage {
        val page = read(
            ServerSearchQuery(
                text = query.text, filter = Optional.presentIfNotNull(query.filters.toServer()),
                currentFolderId = Optional.presentIfNotNull(query.folderId), typing = query.typing,
                first = Optional.present(SEARCH_PAGE_SIZE), after = Optional.presentIfNotNull(after),
            ),
        ).search
        return SearchPage(
            hits = page.edges.map { edge -> SearchHit(edge.node.item.itemFields.toDriveItem(), edge.node.location.map { it.name }) },
            nextCursor = page.pageInfo.endCursor?.takeIf { page.pageInfo.hasNextPage },
            narrowed = when (page.narrowed) {
                SearchNarrowing.NAME_START -> Narrowing.NAME_START
                SearchNarrowing.CURRENT_DRIVE -> Narrowing.CURRENT_DRIVE
                else -> null
            },
        )
    }

    override suspend fun confidentialityTags(saved: Boolean): List<ConfidentialityTag> =
        readList(GetConfidentialityTagsQuery(), saved).confidentialityTags.map { it.tagFields.toTag() }

    override suspend fun noteOpened(fileId: String) {
        change(NoteOpenedMutation(fileId))
    }

    override suspend fun setColor(folderId: String, color: ItemColor?) {
        change(SetFolderColorMutation(folderId, Optional.present(color?.let { ServerColor.safeValueOf(it.name) })))
    }

    override suspend fun setConfidentiality(id: String, tagId: String?) {
        change(SetConfidentialityMutation(id, Optional.present(tagId)))
    }

    override suspend fun item(id: String): DriveItem =
        read(GetItemQuery(id)).item?.itemFields?.toDriveItem() ?: throw missing()

    override suspend fun details(id: String, saved: Boolean): ItemDetails {
        val data = readList(GetItemDetailsQuery(id), saved)
        val item = data.item ?: throw missing()
        val versions = item.onFile?.versions
        return ItemDetails(
            item = item.itemFields.toDriveItem(),
            path = item.path.filter { it.id != id }.map { Breadcrumb(it.id, it.name) },
            versionCount = versions?.size,
            versionName = versions?.firstOrNull { it.isCurrent }?.name,
            drive = data.drives.firstOrNull { it.id == id }?.driveMetadata?.let {
                DriveUsage(it.driveStorageFields.driveType == DriveType.SHARED, it.driveStorageFields.toDriveStorage())
            },
        )
    }

    override suspend fun trash(driveId: String): List<TrashedItem> {
        val all = mutableListOf<TrashedItem>()
        var cursor: String? = null
        do {
            val page = read(GetTrashQuery(driveId, Optional.present(PAGE_SIZE), Optional.presentIfNotNull(cursor))).trash
            all += page.edges.map { TrashedItem(it.node.item.itemFields.toDriveItem(), it.node.trashedAt, it.node.purgeAfter) }
            cursor = page.pageInfo.endCursor?.takeIf { page.pageInfo.hasNextPage }
        } while (cursor != null)
        return all.sortedByDescending { instantOf(it.trashedAt) }
    }

    override suspend fun createSharedDrive(name: String): String = change(CreateSharedDriveMutation(name)).createSharedDrive.id

    override suspend fun createFolder(parentId: String, name: String): String =
        change(CreateFolderMutation(parentId, name)).createFolder.id

    override suspend fun rename(id: String, name: String) {
        change(RenameItemMutation(id, name))
    }

    override suspend fun move(id: String, parentId: String) {
        change(MoveItemMutation(id, parentId))
    }

    override suspend fun copyFile(id: String, parentId: String, name: String): String =
        change(CopyFileMutation(id, parentId, name)).copyFile.id

    override suspend fun versions(fileId: String): List<FileVersion> =
        read(GetFileVersionsQuery(fileId)).item?.onFile?.versions?.map {
            FileVersion(it.id, it.name, it.size, it.createdAt, it.isCurrent, it.replacedUnseen)
        }
            ?: throw missing()

    override suspend fun restoreVersion(fileId: String, versionId: String) {
        change(RestoreFileVersionMutation(fileId, versionId))
    }

    override suspend fun renameVersion(fileId: String, versionId: String, name: String) {
        change(RenameFileVersionMutation(fileId, versionId, Optional.present(name)))
    }

    override suspend fun deleteVersion(fileId: String, versionId: String) {
        change(DeleteFileVersionMutation(fileId, versionId))
    }

    override suspend fun moveToTrash(ids: List<String>) = inBulk(ids) { batch ->
        change(DeleteItemsMutation(batch)).deleteItems.firstOrNull()?.let { GraphQLException(it.message, it.code) }
    }

    override suspend fun restore(ids: List<String>) = inBulk(ids) { batch ->
        change(RestoreItemsMutation(batch)).restoreItems.firstOrNull()?.let { GraphQLException(it.message, it.code) }
    }

    override suspend fun deleteForever(ids: List<String>) = inBulk(ids) { batch ->
        change(DeleteForeverMutation(batch)).deleteForever.firstOrNull()?.let { GraphQLException(it.message, it.code) }
    }

    private fun missing() = GraphQLException("", "NOT_FOUND")

    private companion object {
        const val PAGE_SIZE = 200
        const val SEARCH_PAGE_SIZE = 20
    }
}
