package org.platrium.platrium.ui.navigation

import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material.icons.outlined.SwapVert
import androidx.compose.material3.Badge
import androidx.compose.material3.BadgedBox
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import org.platrium.platrium.R
import org.platrium.platrium.core.transfer.Transfer
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.ui.common.Avatar
import org.platrium.platrium.ui.files.ItemAction
import org.platrium.platrium.ui.search.SearchOrigin

/** What every screen inside the signed-in app can ask of the shell around it. */
class AppChrome(
    val avatarName: String,
    val transfers: List<Transfer>,
    val snackbar: SnackbarHostState,
    val openAccounts: () -> Unit,
    val openTransfers: () -> Unit,
    /** Null to search from no folder in particular. */
    val openSearch: (SearchOrigin?) -> Unit,
    /** Does something to files or folders, asking the user what it needs to know. */
    val act: (ItemAction, List<DriveItem>) -> Unit,
    /** Whether there are confidentiality tags to choose from. */
    val hasTags: Boolean,
    val createFolder: (parentId: String, name: String) -> Unit,
    /** Call this before starting a transfer. */
    val askForNotifications: () -> Unit,
)

val LocalAppChrome = staticCompositionLocalOf<AppChrome> { error("AppChrome not provided") }

/** The top-bar actions shared by every screen: search, where the navigation bar isn't enough, transfers, and the account switcher. */
@Composable
fun AppBarActions(searchFrom: SearchOrigin? = null, showSearch: Boolean = true) {
    val chrome = LocalAppChrome.current
    if (showSearch) {
        IconButton(onClick = { chrome.openSearch(searchFrom) }) { Icon(Icons.Outlined.Search, stringResource(R.string.search)) }
    }
    if (chrome.transfers.isNotEmpty()) {
        val active = chrome.transfers.count { it.state.isActive }
        val failed = chrome.transfers.any { it.state.isFailure }
        IconButton(onClick = chrome.openTransfers) {
            BadgedBox(
                badge = {
                    if (active > 0) Badge(containerColor = MaterialTheme.colorScheme.primary) { Text("$active") }
                    else if (failed) Badge()
                },
            ) { Icon(Icons.Outlined.SwapVert, contentDescription = stringResource(R.string.transfers)) }
        }
    }
    val label = stringResource(R.string.accounts)
    IconButton(onClick = chrome.openAccounts) {
        Avatar(chrome.avatarName, Modifier.semantics(mergeDescendants = true) { contentDescription = label })
    }
}
