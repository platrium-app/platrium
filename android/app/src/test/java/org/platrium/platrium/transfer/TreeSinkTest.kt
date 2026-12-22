package org.platrium.platrium.transfer

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.platrium.platrium.core.transfer.TreeSink

private class MemorySink : TreeSink<String>() {
    val made = mutableListOf<String>()
    val completed = mutableListOf<String>()
    val discarded = mutableListOf<String>()
    var broken = false

    private fun make(parent: String?, name: String): String {
        if (broken) error("disk full")
        return listOfNotNull(parent, name).joinToString("/").also { made += it }
    }

    override fun makeFolder(parent: String?, name: String) = make(parent, name)
    override fun makeFile(parent: String?, name: String, size: Long) = OpenedFile(make(parent, name), 7)
    override fun complete(file: String) { completed += file }
    override fun discard(file: String) { discarded += file }
}

class TreeSinkTest {
    private val sink = MemorySink()

    @Test
    fun makesEachFolderOnce() {
        assertTrue(sink.createDir("A/B"))
        assertEquals(7, sink.openForWrite("A/B/c.txt", 1u))
        assertEquals(listOf("A", "A/B", "A/B/c.txt"), sink.made)
    }

    @Test
    fun refusesPathsThatLeaveTheFolder() {
        for (path in listOf("../x", "a/../../x", "/etc/x", "a//b", "")) {
            assertEquals(path, -1, sink.openForWrite(path, 1u))
            assertFalse(path, sink.createDir(path))
        }
        assertEquals(emptyList<String>(), sink.made)
    }

    @Test
    fun onlyCompleteFilesStay() {
        listOf("a", "b", "c").forEach { sink.openForWrite(it, 1u) }
        sink.finished("a", true)
        sink.finished("b", false)
        sink.close()
        assertEquals(listOf("a"), sink.saved)
        assertEquals(listOf("b", "c"), sink.discarded)
        assertEquals(-1, sink.openForWrite("d", 1u))
    }

    @Test
    fun aFailingDiskIsReportedNotThrown() {
        sink.broken = true
        assertEquals(-1, sink.openForWrite("a", 1u))
        assertFalse(sink.createDir("b"))
    }
}
