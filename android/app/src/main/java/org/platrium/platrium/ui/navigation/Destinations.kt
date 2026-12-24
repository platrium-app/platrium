package org.platrium.platrium.ui.navigation

import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Folder
import androidx.compose.material.icons.filled.Home
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Home
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.ui.graphics.vector.ImageVector
import org.platrium.platrium.R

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
    fun folder(id: String) = "folder/${android.net.Uri.encode(id)}"
    fun preview(id: String) = "preview/${android.net.Uri.encode(id)}"
}

/** The top-level destinations shown in the navigation bar (or rail on wide screens). */
enum class TopLevel(val route: String, val label: Int, val icon: ImageVector, val selectedIcon: ImageVector) {
    Home(Routes.HOME, R.string.nav_home, Icons.Outlined.Home, Icons.Filled.Home),
    Browse(Routes.BROWSE, R.string.nav_browse, Icons.Outlined.Folder, Icons.Filled.Folder),
    Settings(Routes.SETTINGS, R.string.nav_settings, Icons.Outlined.Settings, Icons.Filled.Settings),
}
