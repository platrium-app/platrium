package org.platrium.platrium.core.transfer

import java.io.IOException
import java.io.InterruptedIOException
import kotlinx.coroutines.runBlocking

/**
 * Reads a file on the server from any position, fetching pieces as they are needed. A media
 * player or another app reads through this, so it starts right away, can seek, and nothing
 * is saved. [read] blocks: call it from a thread that may.
 */
class RangeReader(
    val size: Long,
    /** Bytes `start..=end` of the file. */
    private val fetch: suspend (start: Long, end: Long) -> ByteArray,
) {
    private var piece = ByteArray(0)
    private var pieceStart = 0L
    private var nextLength = FIRST_PIECE

    /** Copies up to [length] bytes from [position] and returns how many, or 0 at the end of the file. */
    @Synchronized
    fun read(position: Long, buffer: ByteArray, offset: Int, length: Int): Int {
        if (position < 0) throw IOException("Can't read before the start of the file.")
        if (position >= size || length == 0) return 0
        if (position < pieceStart || position >= pieceStart + piece.size) load(position)
        val from = (position - pieceStart).toInt()
        val count = minOf(length, piece.size - from)
        piece.copyInto(buffer, offset, from, from + count)
        return count
    }

    private fun load(position: Long) {
        // Small pieces first, so a seek wastes little. Reading on in order makes them bigger.
        val inOrder = piece.isNotEmpty() && position == pieceStart + piece.size
        nextLength = if (inOrder) minOf(nextLength * 2, LARGEST_PIECE) else FIRST_PIECE
        val end = minOf(position + nextLength, size) - 1
        val bytes = try {
            runBlocking { fetch(position, end) }
        } catch (e: InterruptedException) {
            throw InterruptedIOException().apply { initCause(e) }
        } catch (e: IOException) {
            throw e
        } catch (e: Exception) {
            throw IOException(e.message, e)
        }
        if (bytes.isEmpty()) throw IOException("The file ended early.")
        piece = bytes
        pieceStart = position
    }

    internal companion object {
        const val FIRST_PIECE = 512 * 1024
        const val LARGEST_PIECE = 4 * 1024 * 1024
    }
}
