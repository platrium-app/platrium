package org.platrium.platrium.transfer

import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.platrium.platrium.FakeTransfers
import org.platrium.platrium.core.transfer.LocalNode
import org.platrium.platrium.core.transfer.PickedFiles
import org.platrium.platrium.core.transfer.TransferContext
import org.platrium.platrium.core.transfer.TransferFailure
import org.platrium.platrium.core.transfer.TransferManager
import org.platrium.platrium.core.transfer.TransferState
import org.platrium.platrium.core.transfer.UploadAnswer
import org.platrium.platrium.data.files.GraphQLException

private class Picked(vararg names: String) : PickedFiles {
    private val files = names.map { file ->
        object : LocalNode {
            override val name = file
            override val isFolder = false
            override val size = 10L
            override val token = file
            override fun children() = emptyList<LocalNode>()
        }
    }
    var released = 0
    override fun nodes(): List<LocalNode> = files
    override fun release() { released++ }
    override fun openFile(token: String) = -1
}

@OptIn(ExperimentalCoroutinesApi::class)
class TransferManagerTest {
    private val fake = FakeTransfers()
    private val context = TransferContext("me", fake)
    private var uploaded = 0

    private fun TestScope.manager() =
        TransferManager(backgroundScope, onActive = {}, onUploaded = { uploaded++ }, dispatcher = UnconfinedTestDispatcher(testScheduler))

    private val TransferManager.only get() = transfers.value.single()

    @Test
    fun aFinishedUploadLetsGoOfTheFiles() = runTest {
        val manager = manager()
        val picked = Picked("a", "b")
        manager.upload(context, "root", listOf("a", "b"), picked)
        assertEquals(TransferState.Done, manager.only.state)
        assertEquals(20, manager.only.bytes)
        assertEquals(2, manager.only.filesDone)
        assertEquals(1, picked.released)
        assertEquals(1, uploaded)
    }

    @Test
    fun retryOnlyUploadsWhatFailed() = runTest {
        val manager = manager()
        val picked = Picked("a", "b")
        fake.onUpload = { _, _ -> UploadAnswer(listOf(TransferFailure("b", "no space")), emptyMap()) }
        manager.upload(context, "root", listOf("a", "b"), picked)
        assertTrue(manager.only.state is TransferState.PartlyFailed)
        assertTrue(manager.only.canRetry)
        assertEquals(0, picked.released)

        fake.onUpload = { _, _ -> UploadAnswer(emptyList(), emptyMap()) }
        manager.retry(manager.only.id)
        assertEquals(listOf("b"), fake.uploads.last().tree.files.map { it.path })
        assertEquals(TransferState.Done, manager.only.state)
        assertEquals(1, picked.released)
    }

    @Test
    fun aTotalFailureCanBeTriedAgainWhole() = runTest {
        val manager = manager()
        fake.onUpload = { _, _ -> throw GraphQLException("raw", "FORBIDDEN") }
        manager.upload(context, "root", listOf("a"), Picked("a"))
        assertEquals(TransferState.Failed("You don't have permission to do that."), manager.only.state)
        fake.onUpload = { _, _ -> UploadAnswer(emptyList(), emptyMap()) }
        manager.retry(manager.only.id)
        assertEquals(fake.uploads[0], fake.uploads[1])
    }

    @Test
    fun cancellingStopsAndReleases() = runTest {
        val manager = manager()
        val picked = Picked("a")
        val stopped = CompletableDeferred<Unit>()
        fake.onUpload = { _, _ ->
            try {
                awaitCancellation()
            } finally {
                stopped.complete(Unit)
            }
        }
        manager.upload(context, "root", listOf("a"), picked)
        assertTrue(manager.only.state.isActive)
        manager.dismiss(manager.only.id)
        assertEquals("a running transfer can't be dismissed", 1, manager.transfers.value.size)

        manager.cancel(manager.only.id)
        stopped.await()
        assertEquals(TransferState.Cancelled, manager.only.state)
        assertFalse(manager.only.canRetry)
        assertEquals(1, picked.released)
        manager.clearFinished()
        assertEquals(0, manager.transfers.value.size)
        assertEquals(1, picked.released)
    }

    @Test
    fun dismissingAFailureReleasesTheFiles() = runTest {
        val manager = manager()
        val picked = Picked("a")
        fake.onUpload = { _, _ -> error("broken") }
        manager.upload(context, "root", listOf("a"), picked)
        assertEquals(0, picked.released)
        manager.dismiss(manager.only.id)
        assertEquals(1, picked.released)
    }
}
