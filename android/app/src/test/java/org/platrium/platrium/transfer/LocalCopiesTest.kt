package org.platrium.platrium.transfer

import java.io.File
import java.io.IOException
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.platrium.platrium.FakeTransfers
import org.platrium.platrium.core.transfer.KeptFiles
import org.platrium.platrium.core.transfer.LocalCopies
import org.platrium.platrium.core.transfer.PreviewCache
import org.platrium.platrium.file

class LocalCopiesTest {
    @get:Rule val disk = TemporaryFolder()
    private val transfers = FakeTransfers()
    private lateinit var kept: KeptFiles
    private lateinit var previews: PreviewCache
    private lateinit var copies: LocalCopies
    private val item = file("a", "a.txt")

    @Before
    fun setUp() {
        kept = KeptFiles(File(disk.root, "kept"))
        previews = PreviewCache(File(disk.root, "previews"))
        copies = LocalCopies(kept, previews)
    }

    @Test
    fun aKeptFileOpensWithoutADownload() = runTest {
        kept.keep("me", item, transfers)
        assertEquals("contents", copies.get("me", item, transfers).readText())
        assertEquals(listOf("a"), transfers.downloads)
        assertNull(kept.file("someone-else", item))
    }

    @Test
    fun keptFilesAreFoundAgainAfterARestart() = runTest {
        kept.keep("me", item, transfers)
        val again = KeptFiles(File(disk.root, "kept")).apply { refresh() }
        val found = again.kept.value.getValue("me").single()
        assertEquals("a" to "a.txt", found.itemId to found.name)
        assertEquals("v-a", found.versionId)
    }

    @Test
    fun aNewVersionReplacesTheKeptOne() = runTest {
        kept.keep("me", item, transfers)
        transfers.onDownload = { it.writeText("newer") }
        assertEquals("newer", copies.get("me", item.copy(versionId = "v2"), transfers).readText())
        assertEquals(listOf("v2"), kept.kept.value.getValue("me").map { it.versionId })
    }

    @Test
    fun aRenamedFileIsNotDownloadedAgain() = runTest {
        kept.keep("me", item, transfers)
        copies.get("me", item.copy(name = "b.txt"), transfers)
        assertEquals(1, transfers.downloads.size)
    }

    @Test
    fun aFailedDownloadLeavesNothing() = runTest {
        transfers.onDownload = { it.writeText("half"); throw IOException("offline") }
        assertTrue(runCatching { kept.keep("me", item, transfers) }.isFailure)
        assertTrue(runCatching { previews.get(item, transfers) }.isFailure)
        assertNull(kept.file("me", item))
        assertEquals(emptyList<File>(), disk.root.walk().filter { it.isFile }.toList())
    }

    @Test
    fun removingAnAccountRemovesOnlyItsFiles() = runTest {
        kept.keep("me", item, transfers)
        kept.keep("you", item, transfers)
        kept.removeAccount("me")
        assertFalse(kept.has("me", "a"))
        assertTrue(kept.has("you", "a"))
    }

    @Test
    fun previewsAreCachedByVersionAndPruned() = runTest {
        previews.get(item, transfers)
        previews.get(item, transfers)
        assertEquals(1, transfers.downloads.size)
        previews.get(item.copy(versionId = "v2"), transfers)
        assertEquals(2, transfers.downloads.size)
        previews.prune(60_000)
        previews.get(item, transfers)
        assertEquals(2, transfers.downloads.size)
        previews.prune(0)
        previews.get(item, transfers)
        assertEquals(3, transfers.downloads.size)
    }
}
