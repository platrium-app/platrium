package org.platrium.platrium.data

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.consumeAsFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.platrium.platrium.data.files.Change
import org.platrium.platrium.data.files.ChangePage
import org.platrium.platrium.data.files.DriveChanges
import org.platrium.platrium.data.files.FeedExpired
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.LiveServer
import org.platrium.platrium.data.files.LiveUpdates

@OptIn(ExperimentalCoroutinesApi::class)
class LiveUpdatesTest {
    private val heard = mutableListOf<String>()
    private var empty = 0
    private fun hear(changes: DriveChanges) {
        when (changes) {
            DriveChanges.Anything -> heard += "anything"
            is DriveChanges.Items -> {
                heard += changes.changes.map { it.id }
                if (changes.changes.isEmpty()) empty++
            }
        }
    }

    private fun TestScope.follow(updates: LiveUpdates) = backgroundScope.launch { updates.run(::hear) }.also { runCurrent() }

    @Test
    fun toldChangesAreReadFromTheFeed() = runTest {
        val server = FakeServer("a", "b")
        follow(LiveUpdates(server))
        server.change("a", "x")
        server.change("b", "y")
        runCurrent()
        assertEquals(listOf("x", "y"), heard)
    }

    @Test
    fun aDriveCanChangeWithoutAnythingInTheFeed() = runTest {
        val server = FakeServer("a")
        follow(LiveUpdates(server))
        val before = empty
        server.free("a")
        runCurrent()
        assertEquals(before + 1, empty)
        assertEquals(emptyList<String>(), heard)
    }

    @Test
    fun whatHappenedWithoutAConnectionIsNotMissed() = runTest {
        val server = FakeServer("a")
        val updates = LiveUpdates(server)
        val first = follow(updates)
        server.disconnect()
        server.isAway = true
        server.change("a", "x")
        server.change("a", "y")
        advanceTimeBy(31_000)
        assertEquals(emptyList<String>(), heard)
        server.isAway = false
        advanceTimeBy(31_000)
        assertEquals(listOf("x", "y"), heard)

        // The app went to the background and came back.
        first.cancel()
        runCurrent()
        server.change("a", "z")
        follow(updates)
        assertEquals(listOf("x", "y", "z"), heard)
    }

    @Test
    fun aPushMakesItLookOnce() = runTest {
        val server = FakeServer("a", "b")
        val updates = LiveUpdates(server)
        updates.look(::hear)
        assertEquals(listOf("anything"), heard)
        // Or the server would think that this device is still behind, and push no more.
        assertEquals(listOf("a", "b"), server.read)

        server.change("b", "x")
        updates.look(::hear)
        assertEquals(listOf("anything", "x"), heard)

        // While the app is open it hears of everything already.
        follow(updates)
        server.read.clear()
        updates.look(::hear)
        assertEquals(emptyList<String>(), server.read)
    }

    @Test
    fun aShareThatIsGoneIsNotFollowedAnyMore() = runTest {
        val server = FakeServer("a", "share")
        follow(LiveUpdates(server))
        server.remove("share")
        advanceTimeBy(2_000)
        assertEquals(listOf("anything"), heard)
        assertEquals(listOf("a"), server.followed)
    }

    @Test
    fun anExpiredTokenStartsOver() = runTest {
        val server = FakeServer("a")
        follow(LiveUpdates(server))
        server.expired = true
        server.change("a", "x")
        runCurrent()
        assertTrue(heard.isEmpty())
        server.expired = false
        advanceTimeBy(2_000)
        assertEquals(listOf("anything"), heard)
        server.change("a", "y")
        runCurrent()
        assertEquals(listOf("anything", "y"), heard)
    }

    @Test
    fun itEndsWhenSignedOut() = runTest {
        val server = FakeServer("a")
        val run = follow(LiveUpdates(server))
        server.signedOut = true
        server.disconnect()
        advanceTimeBy(31_000)
        assertTrue(run.isCompleted)
    }
}

private class FakeServer(vararg roots: String) : LiveServer {
    private val log = roots.associateWith { mutableListOf<String>() }.toMutableMap()
    private var live = Channel<List<String>>(Channel.UNLIMITED)
    var isAway = false
    var signedOut = false
    var expired = false
    var followed = listOf<String>()
    val read = mutableListOf<String>()

    fun change(root: String, item: String) {
        log.getValue(root) += item
        live.trySend(listOf(root))
    }

    /** More room in the drive isn't in the feed. */
    fun free(root: String) = live.trySend(listOf(root))

    fun remove(root: String) {
        log -= root
        live.trySend(listOf(root))
    }

    fun disconnect() = live.close(GraphQLException("", isNetwork = true))

    private fun check() {
        if (isAway) throw GraphQLException("", isNetwork = true)
        if (signedOut) throw GraphQLException("", "UNAUTHENTICATED")
    }

    override suspend fun roots(): Map<String, String> {
        check()
        return log.mapValues { "${it.value.size}" }
    }

    override suspend fun changes(rootId: String, since: String): ChangePage {
        check()
        read += rootId
        if (expired) throw FeedExpired()
        val changes = log[rootId] ?: throw GraphQLException("", "NOT_FOUND")
        // One at a time, to see that all pages are read.
        val next = minOf(since.toInt() + 1, changes.size)
        return ChangePage(changes.subList(since.toInt(), next).map { Change(it) }, "$next", next < changes.size)
    }

    override fun rootsChanged(rootIds: List<String>): Flow<List<String>> {
        followed = rootIds
        live = Channel<List<String>>(Channel.UNLIMITED).also { it.trySend(rootIds) }
        return live.consumeAsFlow()
    }
}
