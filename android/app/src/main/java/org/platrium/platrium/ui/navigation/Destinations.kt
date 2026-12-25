package org.platrium.platrium.ui.navigation

import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Folder
import androidx.compose.material.icons.filled.Home
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.DownloadForOffline
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.FolderShared
import androidx.compose.material.icons.outlined.Home
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.ui.graphics.vector.ImageVector
import org.platrium.platrium.R
import org.platrium.platrium.ui.search.SearchOrigin

object Routes {
    const val HOME = "home"
    const val BROWSE = "browse"
    const val RECENT = "recent"
    const val SHARED = "shared"
    const val SETTINGS = "settings"
    const val TRASH = "trash"
    const val KEPT = "kept"
    const val DEVICES = "devices"
    const val TOKENS = "tokens"
    const val FOLDER = "folder/{id}"
    const val PREVIEW = "preview/{id}"
    const val SEARCH = "search?folder={folder}&top={top}"
    fun folder(id: String) = "folder/${android.net.Uri.encode(id)}"
    fun preview(id: String) = "preview/${android.net.Uri.encode(id)}"
    fun search(from: SearchOrigin?) =
        if (from == null) "search" else "search?folder=${android.net.Uri.encode(from.folderId)}&top=${android.net.Uri.encode(from.topId)}"
}

/** The top-level destinations shown in the navigation bar (or rail on wide screens). */
enum class TopLevel(val route: String, val label: Int, val icon: ImageVector, val selectedIcon: ImageVector) {
    Home(Routes.HOME, R.string.nav_home, Icons.Outlined.Home, Icons.Filled.Home),
    Browse(Routes.BROWSE, R.string.nav_browse, Icons.Outlined.Folder, Icons.Filled.Folder),
    Settings(Routes.SETTINGS, R.string.nav_settings, Icons.Outlined.Settings, Icons.Filled.Settings),
}

/** Everything in Browse that isn't a drive. A search finds these too. */
enum class Place(val route: String, val label: Int, val icon: ImageVector) {
    Recent(Routes.RECENT, R.string.recent, Icons.Outlined.Schedule),
    Shared(Routes.SHARED, R.string.shared_with_me, Icons.Outlined.FolderShared),
    /** Only there if something is kept on this device. */
    Kept(Routes.KEPT, R.string.on_this_device, Icons.Outlined.DownloadForOffline),
    Trash(Routes.TRASH, R.string.trash, Icons.Outlined.Delete),
}
