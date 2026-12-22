package org.platrium.platrium.ui.files

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.DownloadForOffline
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExtendedFloatingActionButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.Drive
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.LoadingBox
import org.platrium.platrium.ui.common.SharedFolderIcon
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.formatBytes
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.navigation.AppBarActions
import org.platrium.platrium.ui.navigation.LocalAppChrome

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun DrivesScreen(session: AccountSession, onOpenFolder: (String) -> Unit, onOpenTrash: () -> Unit, onOpenKept: () -> Unit) {
    val container = rememberContainer()
    val vm = appViewModel(key = "drives-${session.key}") { DrivesViewModel(session.files, session.account.id, it.changes) }
    val state by vm.state.collectAsStateWithLifecycle()
    val version by container.changes.version.collectAsStateWithLifecycle()
    val kept by container.kept.kept.collectAsStateWithLifecycle()
    val chrome = LocalAppChrome.current
    var naming by rememberSaveable { mutableStateOf(false) }
    var menuFor by remember { mutableStateOf<Drive?>(null) }
    val hasKept = kept[session.account.id].orEmpty().isNotEmpty()

    LaunchedEffect(version) { vm.refreshIfStale(version) }
    LaunchedEffect(state.created) {
        state.created?.let {
            vm.createdOpened()
            onOpenFolder(it)
        }
    }
    LaunchedEffect(state.error) { state.error?.takeIf { state.drives.isNotEmpty() }?.let { chrome.snackbar.showSnackbar(it) } }

    Scaffold(
        snackbarHost = { SnackbarHost(LocalAppChrome.current.snackbar) },
        topBar = { TopAppBar(title = { Text(stringResource(R.string.nav_files)) }, actions = { AppBarActions() }) },
        floatingActionButton = {
            if (state.canCreateSharedDrive) {
                ExtendedFloatingActionButton(
                    onClick = { if (!state.creating) naming = true },
                    icon = { if (state.creating) CircularProgressIndicator() else Icon(Icons.Outlined.Add, null) },
                    text = { Text(stringResource(R.string.new_shared_drive)) },
                )
            }
        },
    ) { padding ->
        PullToRefreshBox(state.refreshing, vm::refresh, Modifier.padding(padding).fillMaxSize()) {
            when {
                state.loading -> LoadingBox()
                // Without a connection, what is kept on this device can still be opened.
                state.drives.isEmpty() && !hasKept -> EmptyState(
                    Icons.Outlined.Folder, state.error ?: stringResource(R.string.drives_empty),
                    actionLabel = stringResource(R.string.retry).takeIf { state.error != null }, onAction = vm::retry,
                )
                else -> {
                    val (shared, mine) = state.drives.partition { it.isShared }
                    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 88.dp)) {
                        if (state.drives.isEmpty()) {
                            state.error?.let { item { Text(it, Modifier.padding(16.dp), color = MaterialTheme.colorScheme.error) } }
                        }
                        if (mine.isNotEmpty()) {
                            item { SectionHeader(stringResource(R.string.drives_private)) }
                            items(mine, key = { it.id }) { DriveRow(it, onOpenFolder, onMore = { menuFor = it }) }
                        }
                        if (shared.isNotEmpty()) {
                            item { SectionHeader(stringResource(R.string.drives_shared)) }
                            items(shared, key = { it.id }) { DriveRow(it, onOpenFolder, onMore = { menuFor = it }) }
                        }
                        item { HorizontalDivider(Modifier.padding(vertical = 8.dp)) }
                        if (hasKept) {
                            item {
                                PlaceRow(stringResource(R.string.on_this_device), Icons.Outlined.DownloadForOffline, onOpenKept)
                            }
                        }
                        if (state.drives.isNotEmpty()) {
                            item { PlaceRow(stringResource(R.string.trash), Icons.Outlined.Delete, onOpenTrash) }
                        }
                    }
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
            ItemAction.INFO,
            ItemAction.RENAME.takeIf { drive.isShared && drive.item.can(Capability.EDIT) },
        )
        ItemActionsSheet(on, actions, onAction = { menuFor = null; chrome.act(it, on) }, onDismiss = { menuFor = null })
    }
    if (naming) {
        NameDialog(
            title = stringResource(R.string.new_shared_drive), initial = "", confirmLabel = stringResource(R.string.create),
            onConfirm = { naming = false; vm.createSharedDrive(it) }, onDismiss = { naming = false },
        )
    }
}

@Composable
private fun SectionHeader(text: String) {
    Text(
        text,
        style = MaterialTheme.typography.labelLarge,
        color = MaterialTheme.colorScheme.primary,
        modifier = Modifier.padding(start = 16.dp, end = 16.dp, top = 16.dp, bottom = 4.dp).semantics { heading() },
    )
}

@Composable
private fun PlaceRow(label: String, icon: androidx.compose.ui.graphics.vector.ImageVector, onClick: () -> Unit) {
    ListItem(
        modifier = Modifier.clickable(onClick = onClick),
        leadingContent = { Icon(icon, null) },
        headlineContent = { Text(label) },
    )
}

@Composable
private fun DriveRow(drive: Drive, onOpen: (String) -> Unit, onMore: () -> Unit) {
    ListItem(
        modifier = Modifier.clickable { onOpen(drive.id) },
        leadingContent = {
            Icon(
                if (drive.isShared) SharedFolderIcon else Icons.Outlined.Folder,
                contentDescription = null, tint = MaterialTheme.colorScheme.primary,
            )
        },
        headlineContent = { Text(drive.name) },
        supportingContent = drive.storageUsed?.let { used ->
            {
                Text(
                    drive.storageQuota?.let { stringResource(R.string.storage_used_of, formatBytes(used), formatBytes(it)) }
                        ?: stringResource(R.string.storage_used, formatBytes(used)),
                )
            }
        },
        trailingContent = {
            IconButton(onClick = onMore) { Icon(Icons.Outlined.MoreVert, stringResource(R.string.more_options_for, drive.name)) }
        },
    )
}
