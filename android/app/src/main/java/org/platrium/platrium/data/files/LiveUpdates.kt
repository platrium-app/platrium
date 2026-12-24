package org.platrium.platrium.data.files

import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.takeWhile

/** Something that changed, as the change feed tells it. */
data class Change(
    val id: String,
    /** The folder it is in now. Null for a drive's root, and if the user can't reach it any more. */
    val parentId: String? = null,
)

/** What changed on the server. */
sealed interface DriveChanges {
    data class Items(val changes: List<Change>) : DriveChanges

    /** Anything may have: a drive or shared item came or went, or the feed can't tell. */
    data object Anything : DriveChanges

    /** Whether one of these items changed, or something came into [folderId]. */
    fun touch(ids: Collection<String>, folderId: String? = null): Boolean = when (this) {
        Anything -> true
        is Items -> changes.any { it.id in ids || (folderId != null && (it.id == folderId || it.parentId == folderId)) }
    }
}

/** What the change feed says. Its failures are [GraphQLException]s, or [FeedExpired]. */
interface LiveServer {
    /** The drives and the items shared with the user, each with a token for how it is now. */
    suspend fun roots(): Map<String, String>
    suspend fun changes(rootId: String, since: String): ChangePage

    /** Says which of these changed. Starts with all of them, and ends or fails with the connection. */
    fun rootsChanged(rootIds: List<String>): Flow<List<String>>
}

data class ChangePage(val changes: List<Change>, val next: String, val more: Boolean)

/** The feed can't say what changed since this token. */
class FeedExpired : Exception()

/**
 * Notices what changes on the server while the app is open.
 *
 * The server only says which drives and shared items changed. What did is read from the
 * change feed, with the token of the last time. After every connect the server names all
 * of them, so nothing that happened without a connection is missed.
 */
class LiveUpdates(private val server: LiveServer, private val retry: Duration = 30.seconds) {
    /** How far each root was read. Kept between two calls of [run]. */
    private var tokens: Map<String, String>? = null

    /** A root is gone, or its token was too old. */
    private var lost = false

    /** Follows the server until cancelled, or until the account is signed out. */
    suspend fun run(onChange: (DriveChanges) -> Unit) {
        while (true) {
            try {
                val roots = server.roots()
                compare(roots, onChange)
                val ids = roots.keys.take(MAX_ROOTS)
                if (ids.isNotEmpty()) server.rootsChanged(ids).takeWhile { read(it, onChange) }.collect {}
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if ((e as? GraphQLException)?.code == "UNAUTHENTICATED") return
                // Tried again below.
            }
            delay(if (lost) minOf(retry, 1.seconds) else retry)
        }
    }

    /** Finds what happened since the last time, also to the list of roots itself. */
    private suspend fun compare(roots: Map<String, String>, onChange: (DriveChanges) -> Unit) {
        val before = tokens
        // A root that is known keeps its token until what changed since was read.
        val now = roots.mapValues { (id, token) -> before?.get(id) ?: token }
        tokens = now
        if (before == null) return
        val isOther = lost || before.keys != now.keys
        lost = false
        if (isOther) onChange(DriveChanges.Anything)
        read(roots.filter { (id, token) -> now[id] != token }.keys, onChange)
    }

    /** Returns false if a root is gone, or can't be read from its token. */
    private suspend fun read(rootIds: Collection<String>, onChange: (DriveChanges) -> Unit): Boolean {
        for (id in rootIds) {
            var token = tokens?.get(id) ?: continue
            val changes = mutableListOf<Change>()
            try {
                do {
                    val page = server.changes(id, token)
                    changes += page.changes
                    token = page.next
                } while (page.more)
            } catch (e: Exception) {
                if (e !is FeedExpired && (e as? GraphQLException)?.isDenied != true) throw e
                // Told once the roots were read again, or what happens until then would be missed.
                tokens = tokens.orEmpty() - id
                lost = true
                return false
            }
            // Only now, so that nothing is lost if a page can't be read.
            tokens = tokens.orEmpty() + (id to token)
            if (changes.isNotEmpty()) onChange(DriveChanges.Items(changes))
        }
        return true
    }

    private companion object {
        /** What the server follows for one connection at most. */
        const val MAX_ROOTS = 1000
    }
}
