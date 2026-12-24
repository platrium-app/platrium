package org.platrium.platrium.data

import com.apollographql.apollo.ApolloClient
import com.apollographql.cache.normalized.FetchPolicy
import com.apollographql.cache.normalized.doNotStore
import com.apollographql.cache.normalized.fetchPolicy
import com.apollographql.cache.normalized.memory.MemoryCacheFactory
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeNotNull
import org.junit.Before
import org.junit.Test
import org.platrium.platrium.core.network.RemoteLiveServer
import org.platrium.platrium.core.network.liveTransport
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.Change
import org.platrium.platrium.data.files.DriveChanges
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.GraphQLFilesRepository
import org.platrium.platrium.data.files.ItemColor
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.LiveUpdates
import org.platrium.platrium.data.files.allItems
import org.platrium.platrium.data.sharing.SharingRepository
import org.platrium.platrium.graphql.cache.Cache.cache

/**
 * Runs the repositories against a real engine. Skipped unless one is given, as
 * `KEEP=1 sdk/e2e/run.sh` does: it starts a throwaway engine and prints what to export.
 */
class LiveServerTest {
    private lateinit var apollo: ApolloClient
    private val files by lazy { GraphQLFilesRepository(apollo) }

    @Before
    fun connect() {
        val url = System.getenv("PLATRIUM_E2E_URL").orEmpty()
        val token = System.getenv("PLATRIUM_E2E_TOKEN")
        assumeNotNull(token)
        apollo = ApolloClient.Builder().serverUrl(url.removeSuffix("/api") + "/graphql").addHttpHeader("Authorization", "Bearer $token")
            .cache(MemoryCacheFactory()).fetchPolicy(FetchPolicy.NetworkOnly).doNotStore(true).build()
    }

    @After
    fun disconnect() {
        if (::apollo.isInitialized) apollo.close()
    }

    @Test
    fun foldersGoThroughTheirWholeLife() = runBlocking {
        val drive = files.drives().drives.first { !it.isShared }
        val top = files.createFolder(drive.id, "Live ${System.nanoTime()}")
        val a = files.createFolder(top, "A")
        val b = files.createFolder(top, "B")

        files.rename(a, "Renamed")
        files.move(b, a)
        assertEquals(listOf("Renamed"), files.allItems(ItemSource.Folder(top)).map { it.name })
        val details = files.details(b)
        assertEquals(listOf(top, a), details.path.map { it.id }.takeLast(2))
        assertTrue(details.item.can(Capability.TRASH))
        assertNotNull(files.details(drive.id).drive)

        files.moveToTrash(listOf(a))
        assertEquals(0, files.allItems(ItemSource.Folder(top)).size)
        val trashed = files.trash(drive.id).first { it.id == a }
        assertTrue("days left: ${trashed.daysLeft()}", (trashed.daysLeft() ?: 0) > 0)
        assertTrue(trashed.item.can(Capability.TRASH) && trashed.item.can(Capability.DELETE))

        files.restore(listOf(a))
        assertEquals(1, files.allItems(ItemSource.Folder(top)).size)

        files.moveToTrash(listOf(top))
        files.deleteForever(listOf(top))
        assertTrue(files.trash(drive.id).none { it.id == top })
        assertTrue(runCatching { files.item(top) }.exceptionOrNull().let { it is GraphQLException && it.isDenied })
    }

    @Test
    fun theServerTellsWhatChanged() = runBlocking {
        val url = System.getenv("PLATRIUM_E2E_URL").orEmpty()
        val token = System.getenv("PLATRIUM_E2E_TOKEN")
        val socket = ApolloClient.Builder().serverUrl(url)
            .subscriptionNetworkTransport(liveTransport(url.removeSuffix("/api") + "/graphql") { token }).build()
        val heard = mutableListOf<Change>()
        val updates = LiveUpdates(RemoteLiveServer(socket, url, { token }, {}))
        val run = launch { updates.run { heard += (it as DriveChanges.Items).changes } }
        delay(1000)
        val drive = files.drives().drives.first { !it.isShared }.id
        val made = files.createFolder(drive, "Heard ${System.nanoTime()}")
        withTimeout(5000) { while (Change(made, drive) !in heard) delay(20) }
        run.cancel()
        files.moveToTrash(listOf(made))
        socket.close()
    }

    @Test
    fun everyPageOfALargeFolderIsRead() = runBlocking {
        val top = files.createFolder(files.drives().drives.first { !it.isShared }.id, "Many ${System.nanoTime()}")
        repeat(205) { files.createFolder(top, "Folder $it") }
        val all = files.allItems(ItemSource.Folder(top))
        assertEquals(205, all.size)
        // More than the server takes in one call.
        files.moveToTrash(all.map { it.id })
        assertEquals(0, files.allItems(ItemSource.Folder(top)).size)
    }

    @Test
    fun listsAreSaved() = runBlocking {
        val top = files.createFolder(files.drives().drives.first { !it.isShared }.id, "Saved ${System.nanoTime()}")
        repeat(105) { files.createFolder(top, "Folder $it") }
        val source = ItemSource.Folder(top)
        assertTrue("never read", runCatching { files.allItems(source, saved = true) }.isFailure)
        val all = files.allItems(source)
        val details = files.details(top)

        files.createFolder(top, "Later")
        assertEquals(all, files.allItems(source, saved = true))
        assertEquals(details, files.details(top, saved = true))
        assertEquals(files.drives().drives.map { it.id }, files.drives(saved = true).drives.map { it.id })
        assertEquals(106, files.allItems(source).size)
        assertEquals(106, files.allItems(source, saved = true).size)

        files.forgetSavedLists()
        assertTrue(runCatching { files.allItems(source, saved = true) }.isFailure)
        files.moveToTrash(listOf(top))
    }

    /** Files are only made by uploading, so this one has to be there: its id is in `PLATRIUM_E2E_FILE`. */
    @Test
    fun versionsAreRestoredNamedAndDeleted() = runBlocking {
        val file = System.getenv("PLATRIUM_E2E_FILE")
        assumeNotNull(file)
        val before = files.versions(file)
        val old = before.last()
        files.restoreVersion(file, old.id)

        val after = files.versions(file)
        assertEquals(before.map { it.id }, after.drop(1).map { it.id })
        assertTrue(after.first().isCurrent && after.drop(1).none { it.isCurrent })
        assertEquals(old.size, after.first().size)
        assertEquals(after.first().id, files.item(file).versionId)

        val replaced = after[1]
        files.renameVersion(file, replaced.id, "Live")
        assertEquals("Live", files.versions(file)[1].name)
        files.renameVersion(file, replaced.id, "")
        assertEquals(null, files.versions(file)[1].name)

        assertTrue(runCatching { files.deleteVersion(file, after.first().id) }.exceptionOrNull() is GraphQLException)
        files.deleteVersion(file, replaced.id)
        assertTrue(files.versions(file).none { it.id == replaced.id })
    }

    @Test
    fun aSharedDriveHasNoOwner() = runBlocking {
        assertTrue(files.drives().canCreateSharedDrive)
        val id = files.createSharedDrive("Team ${System.nanoTime()}")
        assertTrue(files.drives().drives.first { it.id == id }.isShared)
        val sharing = SharingRepository(apollo)
        assertEquals(null, sharing.itemAccess(id).owner?.takeIf { it.type != "TENANT" })
        assertTrue(sharing.roles(id).isNotEmpty())
        sharing.searchDirectory("ex", id)
        files.items(ItemSource.SharedWithMe)
        Unit
    }

    @Test
    fun colorsTagsAndRecentFiles() = runBlocking {
        val drive = files.drives().drives.first { !it.isShared }.id
        val top = files.createFolder(drive, "Labels ${System.nanoTime()}")
        val inner = files.createFolder(top, "inner")
        files.setColor(top, ItemColor.PINK)
        assertEquals(ItemColor.PINK, files.item(top).color)
        files.setColor(top, null)
        assertEquals(null, files.item(top).color)

        files.confidentialityTags().lastOrNull()?.let { tag ->
            files.setConfidentiality(top, tag.id)
            assertEquals(tag, files.item(inner).confidentiality)
            assertEquals(null, files.item(inner).ownTagId)
            files.setConfidentiality(top, null)
            assertEquals(null, files.item(top).ownTagId)
        }

        files.allItems(ItemSource.Folder(drive)).firstOrNull { !it.isFolder }?.let { file ->
            files.noteOpened(file.id)
            assertEquals(file.id, files.items(ItemSource.Recent).items.first().id)
            assertNotNull(files.home(3).recent.first().activity)
        }
        files.moveToTrash(listOf(top))
    }
}
