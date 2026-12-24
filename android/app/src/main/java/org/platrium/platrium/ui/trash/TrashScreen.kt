package org.platrium.platrium.ui.trash

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.DeleteForever
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.RestoreFromTrash
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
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
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.TrashedItem
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.LoadingBox
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.iconFor
import org.platrium.platrium.ui.common.tint
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.files.ConfirmDialog
import org.platrium.platrium.ui.files.Notice
import org.platrium.platrium.ui.files.SelectionBar
import org.platrium.platrium.ui.navigation.AppBarActions
import org.platrium.platrium.ui.navigation.LocalAppChrome

/** Deleted files and folders, until the server removes them for good. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TrashScreen(session: AccountSession, onBack: () -> Unit) {
    val container = rememberContainer()
    val vm = appViewModel(key = "trash-${session.key}") { TrashViewModel(session.files, session.account.id, it.changes) }
    val state by vm.state.collectAsStateWithLifecycle()
    val version by container.changes.version.collectAsStateWithLifecycle()
    val chrome = LocalAppChrome.current
    val resources = LocalResources.current
    var deleting by remember { mutableStateOf<List<TrashedItem>>(emptyList()) }
    val selecting = state.selectedIds.isNotEmpty()

    LaunchedEffect(version) { vm.refreshIfStale(version) }
    LaunchedEffect(vm) {
        vm.notices.collect {
            chrome.snackbar.showSnackbar(
                when (it) {
                    is Notice.Success -> resources.getString(it.text)
                    is Notice.Failure -> it.message
                },
            )
        }
    }
    LaunchedEffect(state.error) { state.error?.takeIf { state.items.isNotEmpty() }?.let { chrome.snackbar.showSnackbar(it) } }
    BackHandler(selecting, vm::clearSelection)

    Scaffold(
        snackbarHost = { SnackbarHost(LocalAppChrome.current.snackbar) },
        topBar = {
            if (selecting) {
                SelectionBar(state.selectedIds.size, vm::clearSelection, vm::selectAll) {
                    val selected = state.selected
                    if (selected.canRestore()) {
                        IconButton(onClick = { vm.restore(selected) }, enabled = !state.busy) {
                            Icon(Icons.Outlined.RestoreFromTrash, stringResource(R.string.restore))
                        }
                    }
                    if (selected.canDeleteForever()) {
                        IconButton(onClick = { deleting = selected }, enabled = !state.busy) {
                            Icon(Icons.Outlined.DeleteForever, stringResource(R.string.delete_forever))
                        }
                    }
                }
            } else {
                TopAppBar(
                    title = { Text(stringResource(R.string.trash)) },
                    navigationIcon = {
                        IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.back)) }
                    },
                    actions = { AppBarActions() },
                )
            }
        },
    ) { padding ->
        Column(Modifier.padding(padding).fillMaxSize()) {
            if (state.busy) LinearProgressIndicator(Modifier.fillMaxWidth())
            if (state.drives.size > 1) {
                LazyRow(contentPadding = PaddingValues(horizontal = 16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    items(state.drives, key = { it.id }) { drive ->
                        FilterChip(
                            selected = drive.id == state.driveId, enabled = !state.busy,
                            onClick = { vm.show(drive.id) }, label = { Text(drive.name) },
                        )
                    }
                }
            }
            PullToRefreshBox(state.refreshing, vm::refresh, Modifier.fillMaxSize()) {
                when {
                    state.loading -> LoadingBox()
                    state.items.isEmpty() && state.error != null -> EmptyState(
                        Icons.Outlined.Delete, state.error.orEmpty(),
                        actionLabel = stringResource(R.string.retry), onAction = vm::retry,
                    )
                    state.items.isEmpty() -> EmptyState(
                        Icons.Outlined.Delete, stringResource(R.string.trash_empty), body = stringResource(R.string.trash_empty_body),
                    )
                    else -> LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 16.dp)) {
                        items(state.items, key = { it.id }) { trashed ->
                            TrashRow(
                                trashed, selecting, trashed.id in state.selectedIds, enabled = !state.busy,
                                onToggle = { vm.toggle(trashed) },
                                onRestore = { vm.restore(listOf(trashed)) },
                                onDelete = { deleting = listOf(trashed) },
                                modifier = Modifier.animateItem(),
                            )
                        }
                    }
                }
            }
        }
    }

    if (deleting.isNotEmpty()) {
        val only = deleting.singleOrNull()
        ConfirmDialog(
            title = only?.let { stringResource(R.string.delete_forever_title, it.item.name) }
                ?: pluralStringResource(R.plurals.delete_forever_title_many, deleting.size, deleting.size),
            body = stringResource(R.string.delete_forever_body),
            confirmLabel = stringResource(R.string.delete_forever),
            onConfirm = { vm.deleteForever(deleting); deleting = emptyList() },
            onDismiss = { deleting = emptyList() },
        )
    }
}

@Composable
private fun TrashRow(
    trashed: TrashedItem,
    selecting: Boolean,
    isSelected: Boolean,
    enabled: Boolean,
    onToggle: () -> Unit,
    onRestore: () -> Unit,
    onDelete: () -> Unit,
    modifier: Modifier = Modifier,
) {
    var menuOpen by remember { mutableStateOf(false) }
    val alone = listOf(trashed)
    ListItem(
        modifier = modifier.combinedClickable(
            enabled = enabled,
            onLongClickLabel = stringResource(R.string.select),
            onLongClick = onToggle,
            // There is nothing to open here, so a tap shows what can be done.
            onClick = { if (selecting) onToggle() else menuOpen = true },
        ).semantics { if (selecting) selected = isSelected },
        colors = ListItemDefaults.colors(containerColor = if (isSelected) MaterialTheme.colorScheme.secondaryContainer else Color.Transparent),
        leadingContent = {
            Icon(
                if (isSelected) Icons.Filled.CheckCircle else iconFor(trashed.item.isFolder, trashed.item.mimeType),
                contentDescription = if (trashed.item.isFolder) stringResource(R.string.kind_folder) else null,
                tint = if (isSelected) MaterialTheme.colorScheme.primary else trashed.item.tint,
            )
        },
        headlineContent = { Text(trashed.item.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
        supportingContent = trashed.daysLeft()?.let { days ->
            {
                Text(
                    if (days == 0) stringResource(R.string.less_than_a_day_left) else pluralStringResource(R.plurals.days_left, days, days),
                    color = MaterialTheme.colorScheme.error,
                )
            }
        },
        trailingContent = {
            if (!selecting) {
                IconButton(onClick = { menuOpen = true }, enabled = enabled) {
                    Icon(Icons.Outlined.MoreVert, stringResource(R.string.more_options_for, trashed.item.name))
                    DropdownMenu(menuOpen, { menuOpen = false }) {
                        if (alone.canRestore()) {
                            DropdownMenuItem(
                                text = { Text(stringResource(R.string.restore)) },
                                leadingIcon = { Icon(Icons.Outlined.RestoreFromTrash, null) },
                                onClick = { menuOpen = false; onRestore() },
                            )
                        }
                        if (alone.canDeleteForever()) {
                            DropdownMenuItem(
                                text = { Text(stringResource(R.string.delete_forever)) },
                                leadingIcon = { Icon(Icons.Outlined.DeleteForever, null) },
                                onClick = { menuOpen = false; onDelete() },
                            )
                        }
                    }
                }
            }
        },
    )
}
