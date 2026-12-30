package org.platrium.platrium.data.files

import java.time.Instant
import kotlin.math.roundToInt
import java.time.format.DateTimeParseException

/** A server timestamp. One that can't be read counts as the oldest possible. */
fun instantOf(iso: String): Instant = try {
    Instant.parse(iso)
} catch (_: DateTimeParseException) {
    Instant.EPOCH
}

/** Item capabilities the server reports in `myCapabilities`. */
object Capability {
    const val SHARE = "SHARE"
    const val DOWNLOAD = "DOWNLOAD"
    const val EDIT = "EDIT"
    const val CREATE = "CREATE"
    const val MOVE = "MOVE"

    /** Change who may do what, and make it less confidential. */
    const val MANAGE = "MANAGE"

    /** Put in the trash, and take out again. */
    const val TRASH = "TRASH"

    /** Delete for good. */
    const val DELETE = "DELETE"
}

/** A file or folder as the UI shows it, whichever query it came from. */
data class DriveItem(
    val id: String,
    /** Null for a drive's root. */
    val parentId: String?,
    val name: String,
    val isFolder: Boolean,
    val size: Long? = null,
    val mimeType: String? = null,
    val createdAt: String = "",
    val updatedAt: String = "",
    /** The file's current version. Null for folders. */
    val versionId: String? = null,
    /** Whether the storage is still taking in a file that was just uploaded, so that opening it has to wait. */
    val isProcessing: Boolean = false,
    /** Whether the current version has a thumbnail. */
    val hasThumbnail: Boolean = false,
    val capabilities: Set<String> = emptySet(),
    /** The role it was shared with, in "Shared with me". */
    val sharedRole: String? = null,
    /** A folder's color, the same for everyone. */
    val color: ItemColor? = null,
    /** How confidential it is, whether because of its own tag or of a folder above. */
    val confidentiality: ConfidentialityTag? = null,
    /** The tag set on the item itself. */
    val ownTagId: String? = null,
    /** Set in a list of recent items. */
    val activity: Activity? = null,
) {
    fun can(capability: String) = capability in capabilities

    /** The version whose thumbnail to show, if there is one. */
    val thumbnailVersion: String? get() = versionId.takeIf { hasThumbnail }

    val isDriveRoot: Boolean get() = parentId == null

    /** Whether it can get a color. A drive never can. */
    val canColor: Boolean get() = isFolder && !isDriveRoot && can(Capability.EDIT)

    /** Whether it can go to the trash. A drive never can. */
    val canTrash: Boolean get() = !isDriveRoot && can(Capability.TRASH)
}

data class Drive(
    val item: DriveItem,
    val isShared: Boolean,
    val storage: DriveStorage?,
) {
    val id: String get() = item.id
    val name: String get() = item.name
}

/** The drives of the user, who is called [userName] and belongs to [organization]. */
data class DriveList(val userName: String, val organization: String, val drives: List<Drive>, val canCreateSharedDrive: Boolean)

data class Page<T>(val items: List<T>, val nextCursor: String?)

data class Breadcrumb(val id: String, val name: String)

/** Everything the info sheet shows about an item. */
data class ItemDetails(
    val item: DriveItem,
    /** The folders above the item, outermost first, as far up as the user can see. */
    val path: List<Breadcrumb>,
    /** Null for folders. */
    val versionCount: Int? = null,
    /** The label of the current version, if it has one. */
    val versionName: String? = null,
    /** Set for a drive's root. */
    val drive: DriveUsage? = null,
)

data class DriveUsage(val isShared: Boolean, val storage: DriveStorage)

/** How much a drive holds, and how much it may. */
data class DriveStorage(
    /** The bytes in the current versions of its files, with those in the trash. */
    val files: Long,
    /** The bytes in the older ones. */
    val versions: Long,
    /** Null if it is unlimited. */
    val limit: Long?,
    /** Whether the older ones count toward the limit. */
    val countsVersions: Boolean,
) {
    enum class Level { LOW, MEDIUM, HIGH }

    /** What counts toward the limit. */
    val counted: Long get() = files + if (countsVersions) versions else 0

    /** Null without a limit. */
    val percent: Int? get() = limit?.let { if (it > 0) (counted.toDouble() / it * 100).roundToInt() else 100 }

    /** The same colors as on the web. */
    val level: Level
        get() = when (percent ?: 0) {
            in 0..50 -> Level.LOW
            in 51..75 -> Level.MEDIUM
            else -> Level.HIGH
        }
}

/** Something in a drive's trash. Its item only allows restoring it, and deleting it for good. */
data class TrashedItem(val item: DriveItem, val trashedAt: String, val purgeAfter: String) {
    val id: String get() = item.id

    /** Whole days it can still be restored; 0 for less than one. Null if the date can't be read. */
    fun daysLeft(now: Instant = Instant.now()): Int? {
        val purge = instantOf(purgeAfter)
        if (purge == Instant.EPOCH) return null
        val seconds = purge.epochSecond - now.epochSecond
        if (seconds < SECONDS_PER_DAY) return 0
        // Rounded up, so that something just deleted has all of its days.
        return ((seconds + SECONDS_PER_DAY - 1) / SECONDS_PER_DAY).toInt()
    }

    private companion object {
        const val SECONDS_PER_DAY = 86_400L
    }
}

/** One saved upload of a file. Its contents never change. */
data class FileVersion(
    val id: String,
    /** A label somebody gave it. */
    val name: String? = null,
    val size: Long,
    val createdAt: String,
    /** Whether it is what the file shows now. */
    val isCurrent: Boolean = false,
    /** Whether the save after it was made without knowing about it. */
    val isReplacedUnseen: Boolean = false,
)

/** Where a list of items comes from. */
sealed interface ItemSource {
    data class Folder(val id: String) : ItemSource
    data object SharedWithMe : ItemSource

    /** The files the user opened or edited, the latest first. */
    data object Recent : ItemSource
}

/** [code] is the server's stable error code (`FORBIDDEN`, `NOT_FOUND`, `UNAUTHENTICATED`, ...), when it sent one. */
class GraphQLException(message: String, val code: String? = null, val isNetwork: Boolean = false) : Exception(message) {
    /** The item is gone, or the user may not open it. */
    val isDenied: Boolean get() = code == "FORBIDDEN" || code == "NOT_FOUND"
}
