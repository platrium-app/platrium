package org.platrium.platrium.ui.files

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.DriveFileRenameOutline
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.Restore
import androidx.compose.material3.Badge
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.FileVersion
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.formatBytes
import org.platrium.platrium.ui.common.formatDateTime

private val FileVersion.title: String get() = name ?: formatDateTime(createdAt)

private class VersionAction(val label: Int, val icon: ImageVector, val run: () -> Unit)

/** Every saved version of a file, and what can be done with each. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun VersionsSheet(session: AccountSession, file: DriveItem, onDismiss: () -> Unit) {
    val vm = appViewModel(key = "versions-${session.key}-${file.id}") {
        VersionsViewModel(session.files, session.account.id, it.changes, file.id)
    }
    val state by vm.state.collectAsStateWithLifecycle()
    var renaming by remember { mutableStateOf<FileVersion?>(null) }
    var deleting by remember { mutableStateOf<FileVersion?>(null) }
    val versions = state.versions

    LaunchedEffect(vm) { vm.load() }

    ModalBottomSheet(onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)) {
        ListItem(
            colors = ListItemDefaults.colors(containerColor = Color.Transparent),
            headlineContent = { Text(stringResource(R.string.version_history), style = MaterialTheme.typography.titleLarge) },
            supportingContent = { Text(file.name) },
        )
        if (state.busy) LinearProgressIndicator(Modifier.fillMaxWidth())
        state.error?.let { Text(it, Modifier.padding(horizontal = 16.dp, vertical = 8.dp), color = MaterialTheme.colorScheme.error) }
        when {
            versions != null -> LazyColumn(Modifier.padding(bottom = 16.dp)) {
                items(versions, key = { it.id }) { version ->
                    val actions = buildList {
                        if (file.can(Capability.EDIT)) {
                            if (!version.isCurrent) add(VersionAction(R.string.restore, Icons.Outlined.Restore) { vm.restore(version) })
                            add(VersionAction(R.string.rename, Icons.Outlined.DriveFileRenameOutline) { renaming = version })
                        }
                        if (file.can(Capability.DELETE) && !version.isCurrent) {
                            add(VersionAction(R.string.delete, Icons.Outlined.Delete) { deleting = version })
                        }
                    }
                    VersionRow(version, actions, enabled = !state.busy, Modifier.animateItem())
                }
            }
            state.error != null -> OutlinedButton(onClick = vm::load, Modifier.padding(16.dp)) { Text(stringResource(R.string.retry)) }
            else -> Box(Modifier.fillMaxWidth().padding(32.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
        }
    }

    renaming?.let { version ->
        NameDialog(
            title = stringResource(R.string.version_rename), initial = version.name.orEmpty(),
            confirmLabel = stringResource(R.string.rename), isOptional = true,
            onConfirm = { vm.rename(version, it); renaming = null }, onDismiss = { renaming = null },
        )
    }
    deleting?.let { version ->
        ConfirmDialog(
            title = stringResource(R.string.version_delete_title),
            body = stringResource(R.string.version_delete_body, version.title),
            confirmLabel = stringResource(R.string.delete),
            onConfirm = { vm.delete(version); deleting = null }, onDismiss = { deleting = null },
        )
    }
}

@Composable
private fun VersionRow(version: FileVersion, actions: List<VersionAction>, enabled: Boolean, modifier: Modifier = Modifier) {
    var menuOpen by remember { mutableStateOf(false) }
    ListItem(
        modifier = modifier,
        colors = ListItemDefaults.colors(containerColor = Color.Transparent),
        headlineContent = {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(version.title, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (version.isCurrent) {
                    Badge(containerColor = MaterialTheme.colorScheme.secondaryContainer) { Text(stringResource(R.string.version_current)) }
                }
            }
        },
        supportingContent = {
            Column {
                Text(listOfNotNull(version.name?.let { formatDateTime(version.createdAt) }, formatBytes(version.size)).joinToString(" · "))
                if (version.isReplacedUnseen) Text(stringResource(R.string.version_replaced_unseen), color = MaterialTheme.colorScheme.error)
            }
        },
        trailingContent = if (actions.isEmpty()) null else {
            {
                IconButton(onClick = { menuOpen = true }, enabled = enabled) {
                    Icon(Icons.Outlined.MoreVert, stringResource(R.string.more_options_for, version.title))
                    DropdownMenu(menuOpen, { menuOpen = false }) {
                        actions.forEach { action ->
                            DropdownMenuItem(
                                text = { Text(stringResource(action.label)) },
                                leadingIcon = { Icon(action.icon, null) },
                                onClick = { menuOpen = false; action.run() },
                            )
                        }
                    }
                }
            }
        },
    )
}
