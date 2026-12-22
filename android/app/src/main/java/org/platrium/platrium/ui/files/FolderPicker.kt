package org.platrium.platrium.ui.files

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.CreateNewFolder
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material3.BottomAppBar
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.ui.common.DriveIcon
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.LoadingBox
import org.platrium.platrium.ui.common.appViewModel

/** A full-screen dialog to choose where [items] go. [requestId] keeps one use apart from the next. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun FolderPicker(
    session: AccountSession,
    purpose: PickerPurpose,
    items: List<DriveItem>,
    startId: String?,
    requestId: String,
    onChoose: (folderId: String) -> Unit,
    onDismiss: () -> Unit,
) {
    val vm = appViewModel(key = "picker-$requestId") { FolderPickerViewModel(session.files, purpose, items, startId) }
    val state by vm.state.collectAsStateWithLifecycle()
    var naming by remember { mutableStateOf(false) }
    val moving = purpose == PickerPurpose.MOVE

    Dialog(onDismiss, DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false)) {
        BackHandler(state.canGoUp, vm::up)
        Scaffold(
            topBar = {
                TopAppBar(
                    title = {
                        Column {
                            Text(stringResource(if (moving) R.string.move_title else R.string.copy_title))
                            Text(
                                state.folder?.name ?: if (state.loading) "" else stringResource(R.string.drives),
                                style = MaterialTheme.typography.bodyMedium,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                        }
                    },
                    navigationIcon = {
                        if (state.canGoUp) {
                            IconButton(onClick = vm::up) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.up)) }
                        } else {
                            IconButton(onClick = onDismiss) { Icon(Icons.Outlined.Close, stringResource(R.string.cancel)) }
                        }
                    },
                    actions = {
                        if (state.canCreate) {
                            IconButton(onClick = { naming = true }) {
                                Icon(Icons.Outlined.CreateNewFolder, stringResource(R.string.new_folder))
                            }
                        }
                    },
                )
            },
            bottomBar = {
                BottomAppBar {
                    Row(
                        Modifier.fillMaxWidth().padding(horizontal = 16.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        if (state.folder != null && !state.canCreate && !state.loading) {
                            Text(
                                stringResource(R.string.cannot_add_here), Modifier.weight(1f),
                                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                        TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) }
                        Button(onClick = { state.folder?.let { onChoose(it.id) } }, enabled = state.canChoose) {
                            Text(stringResource(if (moving) R.string.move_here else R.string.copy_here))
                        }
                    }
                }
            },
        ) { padding ->
            Box(Modifier.padding(padding).fillMaxSize()) {
                when {
                    state.loading -> LoadingBox()
                    state.error != null -> EmptyState(
                        Icons.Outlined.FolderOpen, state.error.orEmpty(),
                        actionLabel = stringResource(R.string.retry), onAction = vm::retry,
                    )
                    state.folders.isEmpty() -> EmptyState(Icons.Outlined.FolderOpen, stringResource(R.string.no_folders))
                    else -> LazyColumn(Modifier.fillMaxSize()) {
                        items(state.folders, key = { it.id }) { folder ->
                            val enabled = !vm.isMoving(folder)
                            val color = if (enabled) LocalContentColor.current else LocalContentColor.current.copy(alpha = 0.38f)
                            CompositionLocalProvider(LocalContentColor provides color) {
                                ListItem(
                                    modifier = Modifier.clickable(enabled) { vm.open(folder.id) },
                                    leadingContent = { Icon(if (state.folder == null) DriveIcon else Icons.Outlined.Folder, null, tint = color) },
                                    headlineContent = { Text(folder.name, color = color, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                )
                            }
                        }
                    }
                }
            }
        }
        if (naming) {
            NameDialog(
                title = stringResource(R.string.new_folder), initial = "", confirmLabel = stringResource(R.string.create),
                onConfirm = { naming = false; vm.createFolder(it) }, onDismiss = { naming = false },
            )
        }
    }
}
