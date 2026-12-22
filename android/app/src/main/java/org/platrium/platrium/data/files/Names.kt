package org.platrium.platrium.data.files

import java.text.Collator

/** Rules for names of files and folders. */
object Names {
    /** "Report copy.pdf", then "Report copy 2.pdf": a name nothing in [taken] has. */
    fun copyOf(name: String, taken: Set<String>): String = unused(name, taken) { if (it == 1) " copy" else " copy $it" }

    /** The name itself if it is free, then "Report 2.pdf". */
    fun unique(name: String, taken: Set<String>): String =
        if (name in taken) unused(name, taken) { " ${it + 1}" } else name

    private fun unused(name: String, taken: Set<String>, suffix: (Int) -> String): String {
        val (base, extension) = split(name)
        return generateSequence(1) { it + 1 }.map { base + suffix(it) + extension }.first { it !in taken }
    }

    /** The extension keeps its dot. ".gitignore" has none, and "v1.2 notes" has none either. */
    private fun split(name: String): Pair<String, String> {
        val dot = name.lastIndexOf('.')
        if (dot <= 0 || dot == name.lastIndex || name.indexOf(' ', dot) >= 0) return name to ""
        return name.substring(0, dot) to name.substring(dot)
    }

    /**
     * A server name as a file name on this device. It can't point outside its
     * folder, and it fits what the file system takes (255 bytes).
     */
    fun forDevice(name: String): String {
        val clean = name.map { if (it == '/' || it == '\u0000') '_' else it }.joinToString("")
        if (clean.isBlank() || clean == "." || clean == "..") return "_"
        if (clean.toByteArray().size <= MAX_BYTES) return clean
        val (base, extension) = split(clean).let { if (it.second.toByteArray().size > 32) clean to "" else it }
        var short = base
        while ((short + extension).toByteArray().size > MAX_BYTES) {
            // Never cut a character in half.
            short = short.substring(0, short.offsetByCodePoints(short.length, -1))
        }
        return short + extension
    }

    private const val MAX_BYTES = 255

    /** The way people expect names to be ordered: "Photo 2" before "Photo 10", and letter case ignored. */
    val naturalOrder: Comparator<String> = Comparator { a, b ->
        val collator = Collator.getInstance().apply { strength = Collator.SECONDARY }
        val left = parts(a)
        val right = parts(b)
        for (i in 0 until minOf(left.size, right.size)) {
            val x = left[i]
            val y = right[i]
            val order = if (x[0] in '0'..'9' && y[0] in '0'..'9') {
                val m = x.trimStart('0')
                val n = y.trimStart('0')
                if (m.length != n.length) m.length.compareTo(n.length) else m.compareTo(n)
            } else {
                collator.compare(x, y)
            }
            if (order != 0) return@Comparator order
        }
        if (left.size != right.size) left.size.compareTo(right.size) else a.compareTo(b)
    }

    private val partPattern = Regex("[0-9]+|[^0-9]+")
    private fun parts(name: String): List<String> = partPattern.findAll(name).map { it.value }.toList()
}

enum class SortOrder {
    NAME, MODIFIED, SIZE;

    /** Folders always come first. */
    fun sort(items: List<DriveItem>): List<DriveItem> {
        val byName = compareBy(Names.naturalOrder, DriveItem::name)
        val order = when (this) {
            NAME -> byName
            MODIFIED -> items.associate { it.id to instantOf(it.updatedAt) }.let { times ->
                compareByDescending<DriveItem> { times[it.id] }.then(byName)
            }
            SIZE -> compareByDescending<DriveItem> { it.size ?: 0 }.then(byName)
        }
        return items.sortedWith(compareByDescending<DriveItem> { it.isFolder }.then(order))
    }
}
