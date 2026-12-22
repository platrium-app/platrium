package org.platrium.platrium.data

import java.time.Instant
import java.time.ZoneId
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.platrium.platrium.FakeFiles
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.TrashedItem
import org.platrium.platrium.data.files.allItems
import org.platrium.platrium.data.files.copyInto
import org.platrium.platrium.data.files.inBulk
import org.platrium.platrium.file
import org.platrium.platrium.folder
import org.platrium.platrium.ui.common.endOfDayIso

class FilesRepositoryTest {
    @Test
    fun allItemsReadsEveryPage() = runTest {
        val files = FakeFiles(folder("root", parent = null), file("a"), file("b"), file("c"), file("d"), file("e"))
        assertEquals(5, files.allItems(ItemSource.Folder("root")).size)
    }

    @Test
    fun copiesNeverShareAName() = runTest {
        val files = FakeFiles(folder("root", parent = null), folder("other"), file("a", "a.txt"), file("b", "a.txt", parent = "other"))
        val ids = files.copyInto("root", listOf(files.item("a"), files.item("b")))
        assertEquals(listOf("a copy.txt", "a copy 2.txt"), ids.map { files.item(it).name })
        assertEquals("a copy.txt", files.item(files.copyInto("other", listOf(files.item("a"))).single()).name)
    }

    @Test
    fun aCopyElsewhereKeepsTheName() = runTest {
        val files = FakeFiles(folder("root", parent = null), folder("other"), file("a", "a.txt"))
        assertEquals("a.txt", files.item(files.copyInto("other", listOf(files.item("a"))).single()).name)
    }

    @Test
    fun bulkChangesGoInBatchesAndFinishDespiteAFailure() = runTest {
        val sent = mutableListOf<Int>()
        val error = runCatching {
            inBulk(List(450) { "$it" }) { batch ->
                sent += batch.size
                if (sent.size < 3) GraphQLException("failed ${sent.size}") else null
            }
        }.exceptionOrNull()
        assertEquals(listOf(200, 200, 50), sent)
        assertEquals("failed 1", error?.message)
    }

    @Test
    fun daysLeftCountsWhatIsStillThere() {
        val now = Instant.parse("2026-01-01T12:00:00Z")
        fun left(purge: String) = TrashedItem(file("a"), "", purge).daysLeft(now)
        assertEquals(30, left("2026-01-31T12:00:00Z"))
        assertEquals(30, left("2026-01-31T11:59:00Z"))
        assertEquals(1, left("2026-01-02T12:00:00Z"))
        assertEquals(0, left("2026-01-02T11:00:00Z"))
        assertEquals(0, left("2025-12-31T00:00:00Z"))
        assertNull(left("soon"))
    }

    @Test
    fun anExpiryLastsThroughThePickedDayWhereTheUserIs() {
        val picked = Instant.parse("2026-03-10T00:00:00Z").toEpochMilli()
        assertEquals("2026-03-11T03:59:59Z", endOfDayIso(picked, ZoneId.of("America/New_York")))
        assertEquals("2026-03-10T14:59:59Z", endOfDayIso(picked, ZoneId.of("Asia/Tokyo")))
    }

    @Test
    fun messagesSayWhatToDo() {
        assertEquals("You don't have permission to do that.", userMessage(GraphQLException("raw", "FORBIDDEN")))
        assertEquals("Couldn't reach the server. Check your connection and try again.", userMessage(GraphQLException("x", isNetwork = true)))
        assertEquals("Name too long", userMessage(GraphQLException("Name too long", "BAD_REQUEST")))
    }
}
