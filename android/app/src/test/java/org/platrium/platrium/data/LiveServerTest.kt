package org.platrium.platrium.data

import com.apollographql.apollo.ApolloClient
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeNotNull
import org.junit.Before
import org.junit.Test
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.GraphQLFilesRepository
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.allItems
import org.platrium.platrium.data.sharing.SharingRepository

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
        apollo = ApolloClient.Builder().serverUrl(url.removeSuffix("/api") + "/graphql").addHttpHeader("Authorization", "Bearer $token").build()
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
}
