package org.platrium.platrium.ui.files

import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.DriveFileMove
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.automirrored.outlined.Send
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.DownloadForOffline
import androidx.compose.material.icons.outlined.DriveFileRenameOutline
import androidx.compose.material.icons.outlined.FileCopy
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.outlined.History
import androidx.compose.material.icons.outlined.Info
import androidx.compose.material.icons.outlined.Palette
import androidx.compose.material.icons.outlined.PersonAdd
import androidx.compose.material.icons.outlined.PrivacyTip
import androidx.compose.material.icons.outlined.RemoveCircleOutline
import androidx.compose.ui.graphics.vector.ImageVector
import org.platrium.platrium.R
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.DriveItem

/** Everything that can be done to files and folders in a list, in the order a menu shows it. */
enum class ItemAction(val label: Int, val icon: ImageVector) {
    OPEN(R.string.open, Icons.Outlined.FolderOpen),
    OPEN_WITH(R.string.open_with, Icons.AutoMirrored.Outlined.OpenInNew),
    SHARE(R.string.share, Icons.Outlined.PersonAdd),
    SEND(R.string.send_copy, Icons.AutoMirrored.Outlined.Send),
    RENAME(R.string.rename, Icons.Outlined.DriveFileRenameOutline),
    COLOR(R.string.folder_color, Icons.Outlined.Palette),
    CONFIDENTIALITY(R.string.confidentiality, Icons.Outlined.PrivacyTip),
    KEEP(R.string.keep, Icons.Outlined.DownloadForOffline),
    REMOVE_KEPT(R.string.keep_remove, Icons.Outlined.RemoveCircleOutline),
    DOWNLOAD(R.string.download, Icons.Outlined.Download),
    MOVE(R.string.move, Icons.AutoMirrored.Outlined.DriveFileMove),
    COPY(R.string.make_copy, Icons.Outlined.FileCopy),
    VERSIONS(R.string.version_history, Icons.Outlined.History),
    DELETE(R.string.delete, Icons.Outlined.Delete),
    INFO(R.string.get_info, Icons.Outlined.Info),
}

/** Whether a file can be looked at. The server only hands out contents to those who may download. */
val DriveItem.canOpen: Boolean get() = isFolder || can(Capability.DOWNLOAD)

/**
 * What to offer for [items], from what the server says the user may do. [keptIds] are the
 * files kept on this device. [canMove] is false where the items have no folder of the
 * user's own around them, as in "Shared with me". [hasTags] is whether there are
 * confidentiality tags to choose from.
 */
fun actionsFor(items: List<DriveItem>, keptIds: Set<String>, canMove: Boolean, hasTags: Boolean): List<ItemAction> {
    if (items.isEmpty()) return emptyList()
    val only = items.singleOrNull()
    val file = only?.takeIf { !it.isFolder }
    val allFiles = items.none { it.isFolder }
    val canDownload = items.all { it.can(Capability.DOWNLOAD) }
    return ItemAction.entries.filter { action ->
        when (action) {
            ItemAction.OPEN -> only?.canOpen == true
            ItemAction.OPEN_WITH, ItemAction.SEND -> file != null && canDownload
            ItemAction.SHARE -> only?.can(Capability.SHARE) == true
            ItemAction.RENAME -> only?.can(Capability.EDIT) == true
            ItemAction.COLOR -> items.all { it.canColor }
            ItemAction.CONFIDENTIALITY -> hasTags && only?.can(Capability.EDIT) == true
            ItemAction.KEEP -> allFiles && canDownload && items.any { it.id !in keptIds }
            ItemAction.REMOVE_KEPT -> items.any { it.id in keptIds }
            ItemAction.DOWNLOAD -> canDownload
            ItemAction.MOVE -> canMove && items.all { !it.isDriveRoot && it.can(Capability.MOVE) }
            ItemAction.COPY -> allFiles && canDownload
            ItemAction.VERSIONS -> file != null
            ItemAction.DELETE -> items.all { it.canTrash }
            ItemAction.INFO -> only != null
        }
    }
}
