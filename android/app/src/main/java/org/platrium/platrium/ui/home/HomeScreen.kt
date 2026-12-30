package org.platrium.platrium.ui.home

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.Drive
import org.platrium.platrium.ui.common.DriveIcon
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.LoadingBox
import org.platrium.platrium.ui.common.StorageRing
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.common.text
import org.platrium.platrium.ui.files.ItemAction
import org.platrium.platrium.ui.files.ItemActionsSheet
import org.platrium.platrium.ui.files.ItemTile
import org.platrium.platrium.ui.files.NameDialog
import org.platrium.platrium.ui.files.PlaceRow
import org.platrium.platrium.ui.files.SectionHeader
import org.platrium.platrium.ui.files.driveIcon
import org.platrium.platrium.ui.files.itemMenuGestures
import org.platrium.platrium.ui.navigation.AppBarActions
import org.platrium.platrium.ui.navigation.LocalAppChrome
import org.platrium.platrium.ui.navigation.Place

/** Where people start: what they worked on last, and everywhere to go. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun HomeScreen(session: AccountSession, onOpenFolder: (String) -> Unit, onOpenPlace: (Place) -> Unit) {
    val container = rememberContainer()
    val vm = appViewModel(key = "home-${session.key}") { HomeViewModel(session.files, session.account.id, it.changes) }
    val state by vm.state.collectAsStateWithLifecycle()
    val version by container.changes.version.collectAsStateWithLifecycle()
    val kept by container.kept.kept.collectAsStateWithLifecycle()
    val chrome = LocalAppChrome.current
    val gestures = itemMenuGestures(session.account.id)
    var naming by rememberSaveable { mutableStateOf(false) }
    var menuFor by remember { mutableStateOf<Drive?>(null) }
    val hasKept = kept[session.account.id].orEmpty().isNotEmpty()

    LifecycleResumeEffect(version) {
        vm.load()
        onPauseOrDispose {}
    }
    LaunchedEffect(state.userName, state.organization) {
        if (state.organization.isNotEmpty()) container.accounts.setNames(session.account.id, state.userName, state.organization)
    }
    LaunchedEffect(state.created) {
        state.created?.let {
            vm.createdOpened()
            onOpenFolder(it)
        }
    }
    LaunchedEffect(state.error) { state.error?.takeIf { state.drives.isNotEmpty() && !state.offline }?.let { chrome.snackbar.showSnackbar(it) } }

    Scaffold(
        snackbarHost = { SnackbarHost(chrome.snackbar) },
        topBar = {
            TopAppBar(
                title = {
                    Column {
                        Text(stringResource(R.string.nav_home))
                        Text(
                            if (state.offline) stringResource(R.string.server_unreachable) else state.organization,
                            style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
                            color = if (state.offline) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                        )
                    }
                },
                actions = { AppBarActions(showSearch = false) },
            )
        },
    ) { padding ->
        PullToRefreshBox(state.refreshing, vm::refresh, Modifier.padding(padding).fillMaxSize()) {
            when {
                state.loading -> LoadingBox()
                // Without a connection, what is kept on this device can still be opened.
                state.drives.isEmpty() && state.error != null && !hasKept -> EmptyState(
                    DriveIcon, state.error.orEmpty(), actionLabel = stringResource(R.string.retry), onAction = vm::retry,
                )
                else -> LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 16.dp)) {
                    if (state.recent.isNotEmpty()) {
                        item {
                            SectionHeader(stringResource(R.string.recent)) {
                                TextButton(onClick = { onOpenPlace(Place.Recent) }) { Text(stringResource(R.string.see_all)) }
                            }
                            LazyRow(contentPadding = PaddingValues(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                items(state.recent, key = { it.id }) { ItemTile(it, gestures, Modifier.width(176.dp).animateItem()) }
                            }
                        }
                    }
                    item {
                        SectionHeader(stringResource(R.string.drives)) {
                            if (state.creating) CircularProgressIndicator(Modifier.padding(12.dp).size(24.dp))
                            else if (state.canCreateSharedDrive) {
                                IconButton(onClick = { naming = true }) { Icon(Icons.Outlined.Add, stringResource(R.string.new_shared_drive)) }
                            }
                        }
                        if (state.drives.isEmpty()) {
                            Text(
                                state.error ?: stringResource(R.string.drives_empty), Modifier.padding(16.dp),
                                color = if (state.error != null) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                    }
                    // The user's own drives come first.
                    items(state.drives.sortedBy { it.isShared }, key = { it.id }) { DriveRow(it, onOpenFolder, onMore = { menuFor = it }) }
                    item { SectionHeader(stringResource(R.string.locations)) }
                    val places = Place.entries.filter {
                        when (it) {
                            Place.Recent -> false // above
                            Place.Kept -> hasKept
                            Place.Trash -> state.drives.isNotEmpty()
                            Place.Shared -> true
                        }
                    }
                    items(places, key = { it.route }) { PlaceRow(stringResource(it.label), it.icon) { onOpenPlace(it) } }
                }
            }
        }
    }

    menuFor?.let { drive ->
        val on = listOf(drive.item)
        // A drive isn't downloaded whole from here; its folders and files are.
        val actions = listOfNotNull(
            ItemAction.OPEN,
            ItemAction.SHARE.takeIf { drive.item.can(Capability.SHARE) },
            ItemAction.RENAME.takeIf { drive.isShared && drive.item.can(Capability.EDIT) },
            ItemAction.CONFIDENTIALITY.takeIf { chrome.hasTags && drive.item.can(Capability.EDIT) },
            ItemAction.INFO,
        )
        ItemActionsSheet(on, actions, icon = driveIcon(drive), onAction = { menuFor = null; chrome.act(it, on) }, onDismiss = { menuFor = null })
    }
    if (naming) {
        NameDialog(
            title = stringResource(R.string.new_shared_drive), initial = "", confirmLabel = stringResource(R.string.create),
            onConfirm = { naming = false; vm.createSharedDrive(it) }, onDismiss = { naming = false },
        )
    }
}

@Composable
private fun DriveRow(drive: Drive, onOpen: (String) -> Unit, onMore: () -> Unit) {
    ListItem(
        modifier = Modifier.clickable { onOpen(drive.id) },
        leadingContent = {
            Icon(
                driveIcon(drive), contentDescription = null, tint = MaterialTheme.colorScheme.primary,
            )
        },
        headlineContent = { Text(drive.name) },
        supportingContent = drive.storage?.let { { Text(it.text()) } },
        trailingContent = {
            Row(verticalAlignment = Alignment.CenterVertically) {
                StorageRing(drive.storage)
                IconButton(onClick = onMore) { Icon(Icons.Outlined.MoreVert, stringResource(R.string.more_options_for, drive.name)) }
            }
        },
    )
}
