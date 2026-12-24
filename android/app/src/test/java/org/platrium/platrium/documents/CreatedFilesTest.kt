package org.platrium.platrium.documents

import android.provider.DocumentsContract.Document
import java.io.File
import java.io.IOException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.platrium.platrium.FakeFiles
import org.platrium.platrium.FakeTransfers
import org.platrium.platrium.core.transfer.TransferManager
import org.platrium.platrium.core.transfer.TransferState
import org.platrium.platrium.file
import org.platrium.platrium.folder

@OptIn(ExperimentalCoroutinesApi::class)
class CreatedFilesTest {
    @get:Rule val disk = TemporaryFolder()
    private val files = FakeFiles(folder("root", parent = null))
    private val server = FakeTransfers()
    private var signedIn = true

    /** One run of the app. A second one on the same disk is the app after its process was killed. */
    private inner class Run(scope: TestScope) {
        val created = CreatedFiles(File(disk.root, "created"))
        val manager = TransferManager(
            scope.backgroundScope, onActive = {}, onUploaded = {}, dispatcher = UnconfinedTestDispatcher(scope.testScheduler),
        )
        val uploads = CreatedFileUploads(created, manager) { if (signedIn) CreatedFileClients(files, server) else null }
        val state get() = manager.transfers.value.first().state

        fun create(name: String = "a.txt") = created.create("me", "root", name, "text/plain")
        fun write(id: DocumentId, contents: String) = uploads.save(id, created.draft(id).apply { writeText(contents) })
    }

    @Test
    fun theFirstContentsAreTheFirstVersion() = runTest {
        val app = Run(this)
        val id = app.create()
        app.write(id, "hello")
        assertEquals(mapOf("made-1" to listOf("hello")), server.versions)
        assertEquals("made-1", app.created.find(id)?.itemId)
        assertNull("nothing is left to upload", app.created.waiting(id))
    }

    @Test
    fun aFileClosedWithNothingWrittenIsMadeEmpty() = runTest {
        val app = Run(this)
        app.write(app.create(), "")
        assertEquals(mapOf("made-1" to listOf("")), server.versions)
    }

    @Test
    fun aFileNeverOpenedStaysOffTheServer() = runTest {
        val app = Run(this)
        val id = app.create()
        app.uploads.resume()
        Run(this).uploads.resume()
        assertTrue(server.versions.isEmpty())
        val item = checkNotNull(app.created.find(id)).asItem(id, null)
        assertEquals("a.txt" to 0L, item.name to item.size)
        val flags = documentFlags(item)
        assertTrue(flags and Document.FLAG_SUPPORTS_WRITE != 0)
        assertEquals("there is nothing on the server to copy", 0, flags and Document.FLAG_SUPPORTS_COPY)
    }

    @Test
    fun laterWritesMakeVersionsEvenAfterARestart() = runTest {
        val app = Run(this)
        val id = app.create()
        app.write(id, "one")
        app.write(id, "two")
        val next = Run(this)
        next.write(checkNotNull(DocumentId.parse(id.toString())), "three")
        assertEquals(mapOf("made-1" to listOf("one", "two", "three")), server.versions)
        assertEquals("each is made from the one before", listOf("made-1 v1", "made-1 v2"), server.bases)
        next.created.seen(id, "somebody's")
        next.write(id, "four")
        assertEquals("somebody's", server.bases.last())
    }

    @Test
    fun aFailedUploadKeepsTheContentsForAnotherTry() = runTest {
        val app = Run(this)
        val id = app.create()
        server.onWrite = { throw IOException("offline") }
        app.write(id, "hello")
        assertTrue(app.state is TransferState.Failed)
        assertEquals("hello", app.created.waiting(id)?.readText())

        server.onWrite = {}
        app.manager.retry(app.manager.transfers.value.single().id)
        assertEquals(TransferState.Done, app.state)
        assertEquals(mapOf("made-1" to listOf("hello")), server.versions)
    }

    @Test
    fun contentsLeftByAKilledProcessAreUploadedOnceTheAccountCanBeUsed() = runTest {
        server.onWrite = { throw IOException("offline") }
        val before = Run(this)
        val id = before.create()
        before.write(id, "hello")

        server.onWrite = {}
        signedIn = false
        val app = Run(this)
        app.uploads.resume()
        assertTrue(app.manager.transfers.value.isEmpty())
        signedIn = true
        app.uploads.resume()
        app.uploads.resume()
        assertEquals(mapOf("made-1" to listOf("hello")), server.versions)
        assertEquals("made-1", app.created.find(id)?.itemId)
    }

    @Test
    fun aWriteDuringTheFirstUploadIsAVersionOfTheSameFile() = runTest {
        val app = Run(this)
        val id = app.create()
        val gate = CompletableDeferred<Unit>()
        server.onWrite = { gate.await() }
        app.write(id, "one")
        app.write(id, "two")
        gate.complete(Unit)
        assertEquals(mapOf("made-1" to listOf("one", "two")), server.versions)
    }

    @Test
    fun givingUpOnAnOldWriteKeepsTheNewerOne() = runTest {
        val app = Run(this)
        val id = app.create()
        server.onWrite = { throw IOException("offline") }
        app.write(id, "one")
        val first = app.manager.transfers.value.single().id
        app.write(id, "two")
        app.manager.dismiss(first)
        server.onWrite = {}
        app.manager.retry(app.manager.transfers.value.single().id)
        assertEquals(mapOf("made-1" to listOf("two")), server.versions)
    }

    @Test
    fun aTakenNameGetsANumberWhenTheFileIsMade() = runTest {
        files.items["x"] = file("x", "a.txt")
        val app = Run(this)
        val id = app.create()
        app.write(id, "hello")
        assertEquals(listOf("a 2.txt"), server.names)
        assertEquals("a 2.txt", app.created.find(id)?.name)
    }

    @Test
    fun renamingAndDeletingWorkBeforeAndAfterTheFirstUpload() = runTest {
        val app = Run(this)
        val early = app.create()
        app.created.rename(early, "b.txt", files)
        app.write(early, "hello")
        assertEquals(listOf("b.txt"), server.names)

        files.items["made-1"] = file("made-1", "b.txt")
        app.created.rename(early, "c.txt", files)
        assertEquals("c.txt", files.items["made-1"]?.name)
        assertEquals("made-1", app.created.delete(early, files))
        assertNotNull(files.trash["made-1"])
        assertNull(app.created.find(early))

        val unwritten = app.create()
        assertNull(app.created.delete(unwritten, files))
        app.write(app.create().also { app.created.removeAccount("me") }.also { File(disk.root, "created/me/${it.itemId}").mkdirs() }, "late")
        assertEquals("a removed account's file isn't uploaded", 1, server.versions.size)
    }
}
