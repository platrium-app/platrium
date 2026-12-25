package org.platrium.platrium.data

import java.time.LocalDate
import java.time.ZoneOffset
import org.junit.Assert.assertEquals
import org.junit.Test
import org.platrium.platrium.data.files.SearchFilters.Modified
import org.platrium.platrium.data.files.nameMatches

class SearchTest {
    private fun matches(text: String, name: String) = nameMatches(name, text).map { name.substring(it) }

    @Test
    fun matchesIgnoreCaseAndAccents() {
        assertEquals(listOf("Résumé"), matches("resume", "My Résumé.pdf"))
        assertEquals(listOf("Re\u0301sume\u0301"), matches("resume", "My Re\u0301sume\u0301.pdf"))
        assertEquals(listOf("Report", "2026"), matches("report 2026", "2026 Report.pdf"))
        assertEquals(emptyList<String>(), matches("x", "report"))
        assertEquals(emptyList<String>(), matches(" ", "report"))
    }

    @Test
    fun matchesTheStartOfAWordFirst() {
        assertEquals(listOf(10..13), nameMatches("Unplanned plan", "plan"))
        assertEquals(listOf(3..5), nameMatches("Unplanned plan", "lan"))
    }

    @Test
    fun modifiedRanges() {
        fun range(modified: Modified) = modified.range(LocalDate.of(2026, 3, 5), ZoneOffset.UTC).toList().map { it?.toString() }
        assertEquals(listOf("2026-03-05T00:00:00Z", null), range(Modified.TODAY))
        assertEquals(listOf("2026-02-26T00:00:00Z", null), range(Modified.WEEK))
        assertEquals(listOf("2026-02-03T00:00:00Z", null), range(Modified.MONTH))
        assertEquals(listOf("2026-01-01T00:00:00Z", null), range(Modified.YEAR))
        assertEquals(listOf("2025-01-01T00:00:00Z", "2026-01-01T00:00:00Z"), range(Modified.LAST_YEAR))
    }
}
