package org.platrium.platrium.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.platrium.platrium.data.files.Names
import org.platrium.platrium.data.files.SortOrder
import org.platrium.platrium.file
import org.platrium.platrium.folder

class NamesTest {
    @Test
    fun aCopyKeepsTheExtension() {
        assertEquals("Report copy.pdf", Names.copyOf("Report.pdf", setOf("Report.pdf")))
        assertEquals("Report copy 2.pdf", Names.copyOf("Report.pdf", setOf("Report.pdf", "Report copy.pdf")))
        assertEquals(".gitignore copy", Names.copyOf(".gitignore", emptySet()))
        assertEquals("v1.2 notes copy", Names.copyOf("v1.2 notes", emptySet()))
    }

    @Test
    fun uniqueOnlyChangesATakenName() {
        assertEquals("a.txt", Names.unique("a.txt", setOf("b.txt")))
        assertEquals("a 3.txt", Names.unique("a.txt", setOf("a.txt", "a 2.txt")))
    }

    @Test
    fun aNameOnTheDeviceCannotLeaveItsFolder() {
        assertEquals("_", Names.forDevice(".."))
        assertEquals("_", Names.forDevice(""))
        assertEquals(".._etc_passwd", Names.forDevice("../etc/passwd"))
    }

    @Test
    fun aLongNameIsCutBetweenCharactersAndKeepsItsExtension() {
        val short = Names.forDevice("😀".repeat(100) + ".jpeg")
        assertTrue(short.toByteArray().size <= 255)
        assertTrue(short.endsWith("😀.jpeg"))
    }

    @Test
    fun namesSortTheWayPeopleCount() {
        val names = listOf("Photo 10", "photo 2", "Photo 1", "album", "Photo 02b")
        assertEquals(listOf("album", "Photo 1", "photo 2", "Photo 02b", "Photo 10"), names.sortedWith(Names.naturalOrder))
    }

    @Test
    fun foldersComeFirstInEveryOrder() {
        val items = listOf(
            file("a", size = 1, updated = "2026-01-02T00:00:00Z"),
            file("b", size = 9, updated = "2026-01-01T00:00:00.5Z"),
            folder("z"),
        )
        assertEquals(listOf("z", "a", "b"), SortOrder.NAME.sort(items).map { it.id })
        assertEquals(listOf("z", "a", "b"), SortOrder.MODIFIED.sort(items).map { it.id })
        assertEquals(listOf("z", "b", "a"), SortOrder.SIZE.sort(items).map { it.id })
    }
}
