package org.platrium.platrium.data.files

import java.text.Normalizer
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId

/** What a search is limited to. Nothing is left out without a choice. */
data class SearchFilters(
    val kind: Kind? = null,
    val modified: Modified? = null,
    val place: Place? = null,
    val owner: Owner? = null,
) {
    enum class Kind { FOLDER, DOCUMENT, SPREADSHEET, PRESENTATION, PDF, IMAGE, VIDEO, AUDIO }

    enum class Modified {
        TODAY, WEEK, MONTH, YEAR, LAST_YEAR;

        /** From the first time, and before the second one. */
        fun range(today: LocalDate = LocalDate.now(), zone: ZoneId = ZoneId.systemDefault()): Pair<Instant, Instant?> {
            fun LocalDate.start() = atStartOfDay(zone).toInstant()
            val year = today.withDayOfYear(1)
            return when (this) {
                TODAY -> today.start() to null
                WEEK -> today.minusDays(7).start() to null
                MONTH -> today.minusDays(30).start() to null
                YEAR -> year.start() to null
                LAST_YEAR -> year.minusYears(1).start() to year.start()
            }
        }
    }

    sealed interface Place {
        data object MyDrive : Place
        data object SharedWithMe : Place
        data class Drive(val id: String) : Place
    }

    data class Owner(val id: String, val name: String)

    val isEmpty: Boolean get() = this == NONE

    companion object {
        val NONE = SearchFilters()
    }
}

data class SearchQuery(
    val text: String = "",
    val filters: SearchFilters = SearchFilters.NONE,
    /** What is in this folder comes first. */
    val folderId: String? = null,
    /** The user isn't done, so words of one or two letters are only looked for where a name starts. */
    val typing: Boolean = false,
) {
    val isEmpty: Boolean get() = text.isEmpty() && filters.isEmpty
}

/** Something a search found, with the folders it is in, the drive first. There are none for an item that was shared itself. */
data class SearchHit(val item: DriveItem, val location: List<String>)

/** What a search left out, because its words have only one or two letters. */
enum class Narrowing {
    /** Every name that doesn't start with the text. */
    NAME_START,

    /** Everything outside the drive that is open, or the user's own. */
    CURRENT_DRIVE,
}

data class SearchPage(val hits: List<SearchHit>, val nextCursor: String?, val narrowed: Narrowing? = null)

private val accents = Regex("\\p{Mn}+")
private val space = Regex("\\s+")

/** Without case and accents, as the server compares names. */
private fun simplify(text: String) = Normalizer.normalize(text, Normalizer.Form.NFKD).lowercase().replace(accents, "")

/**
 * The parts of a name that a search for [text] found. Where a word is there more than once,
 * this is where a word of the name starts with it, if there is such a place.
 */
fun nameMatches(name: String, text: String): List<IntRange> {
    val simple = StringBuilder()
    val from = mutableListOf<Int>() // where in the name each character of `simple` is from
    var at = 0
    while (at < name.length) {
        val letter = name.substring(at, at + Character.charCount(name.codePointAt(at)))
        simplify(letter).forEach { simple.append(it); from += at }
        at += letter.length
    }
    return simplify(text).split(space).filter { it.isNotEmpty() }.mapNotNull { word ->
        val found = generateSequence(simple.indexOf(word)) { simple.indexOf(word, it + 1) }.takeWhile { it >= 0 }.toList()
        val start = found.firstOrNull { it == 0 || !simple[it - 1].isLetterOrDigit() } ?: found.firstOrNull() ?: return@mapNotNull null
        // Up to the next letter, so an accent of its own stays with the one before it.
        from[start] until (from.getOrNull(start + word.length) ?: name.length).coerceAtLeast(from[start] + 1)
    }
}
