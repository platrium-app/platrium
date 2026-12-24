package org.platrium.platrium.data.files

/** The colors folders and confidentiality tags can have, in the order they are offered. */
enum class ItemColor {
    RED, ORANGE, YELLOW, GREEN, TEAL, BLUE, PURPLE, PINK, GRAY;

    companion object {
        /** Null for one this version of the app doesn't know. */
        fun of(name: String?): ItemColor? = entries.firstOrNull { it.name == name }
    }
}

/** How confidential something is, in the words of the organization. It informs and blocks nothing. */
data class ConfidentialityTag(val id: String, val name: String, val description: String = "", val color: ItemColor? = null)

/** How confidential a tag is among these, which are sorted. No tag comes before all of them. */
fun List<ConfidentialityTag>.level(id: String?): Int = indexOfFirst { it.id == id }

/** Whether the user may give [item] this tag. Making it less confidential takes more than editing. */
fun List<ConfidentialityTag>.mayChange(item: DriveItem, to: String?): Boolean =
    item.can(if (level(to) < level(item.ownTagId)) Capability.MANAGE else Capability.EDIT)

/** Why something is in a list of recent items. */
data class Activity(val kind: Kind, val at: String) {
    enum class Kind { OPENED, EDITED, SHARED }
}

/** What the home screen shows: the files the user opened or edited, and what was shared with them, the latest first. */
data class HomeLists(val recent: List<DriveItem> = emptyList(), val shared: List<DriveItem> = emptyList())
