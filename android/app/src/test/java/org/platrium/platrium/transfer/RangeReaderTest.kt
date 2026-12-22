package org.platrium.platrium.transfer

import java.io.IOException
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test
import org.platrium.platrium.core.transfer.RangeReader

class RangeReaderTest {
    private val content = ByteArray(3 * 1024 * 1024) { (it % 251).toByte() }
    private val fetched = mutableListOf<LongRange>()
    private val reader = RangeReader(content.size.toLong()) { start, end ->
        fetched += start..end
        content.copyOfRange(start.toInt(), end.toInt() + 1)
    }

    @Test
    fun readsTheWholeFileInGrowingPieces() {
        val out = ByteArray(content.size)
        var done = 0
        while (true) {
            val count = reader.read(done.toLong(), out, done, 100_000.coerceAtMost(out.size - done))
            if (count == 0) break
            done += count
        }
        assertArrayEquals(content, out)
        val lengths = fetched.map { it.last - it.first + 1 }
        assertEquals(listOf(512L * 1024, 1024L * 1024, 1536L * 1024), lengths)
    }

    @Test
    fun aSeekStartsSmallAgain() {
        val buffer = ByteArray(10)
        reader.read(0, buffer, 0, 10)
        reader.read(2_000_000, buffer, 0, 10)
        assertArrayEquals(content.copyOfRange(2_000_000, 2_000_010), buffer)
        assertEquals(512L * 1024, fetched.last().let { it.last - it.first + 1 })
        reader.read(2_000_005, buffer, 0, 10)
        assertEquals(2, fetched.size)
    }

    @Test
    fun theEndIsTheEnd() {
        val buffer = ByteArray(10)
        assertEquals(0, reader.read(content.size.toLong(), buffer, 0, 10))
        assertEquals(3, reader.read(content.size - 3L, buffer, 0, 10))
    }

    @Test
    fun aFailureIsAnIoError() {
        val failing = RangeReader(10) { _, _ -> error("offline") }
        assertThrows(IOException::class.java) { failing.read(0, ByteArray(1), 0, 1) }
    }
}
