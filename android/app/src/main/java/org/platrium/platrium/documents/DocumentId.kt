package org.platrium.platrium.documents

/** Names one item of one account to other apps. A root's id is its account's id alone. */
data class DocumentId(val accountId: String, val itemId: String?) {
    /** The list of drives, which is no item itself. */
    val isRoot: Boolean get() = itemId == null

    override fun toString() = if (itemId == null) accountId else "$accountId/$itemId"

    fun of(itemId: String) = copy(itemId = itemId)

    companion object {
        fun parse(id: String): DocumentId? {
            val parts = id.split('/')
            if (parts.size > 2 || parts.any { it.isEmpty() }) return null
            return DocumentId(parts[0], parts.getOrNull(1))
        }
    }
}
