package org.platrium.platrium.ui.files

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.Sort
import androidx.compose.material.icons.automirrored.outlined.ViewList
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.FolderOpen
import androidx.compose.material.icons.outlined.FolderShared
import androidx.compose.material.icons.outlined.GridView
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.PersonAdd
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material.icons.outlined.SelectAll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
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
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.SortOrder
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.LoadingBox
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.navigation.AppBarActions
import org.platrium.platrium.ui.navigation.LocalAppChrome
import org.platrium.platrium.ui.search.SearchOrigin

/** The items in a folder, what others shared with the user, or the recent files. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ItemListScreen(session: AccountSession, source: ItemSource, onOpenFolder: (String) -> Unit, onBack: () -> Unit) {
    val container = rememberContainer()
    val vm = appViewModel(key = "items-${session.key}-$source") { ItemListViewModel(session.files, source, session.account.id, it.changes) }
    val state by vm.state.collectAsStateWithLifecycle()
    val version by container.changes.version.collectAsStateWithLifecycle()
    val sort by container.lists.sort.collectAsStateWithLifecycle()
    val grid by container.lists.grid.collectAsStateWithLifecycle()
    val kept by container.kept.kept.collectAsStateWithLifecycle()
    val chrome = LocalAppChrome.current

    // Looking at a file changes the list of recent ones, so that is read each time.
    LifecycleResumeEffect(version) {
        if (source == ItemSource.Recent) vm.reload() else vm.refreshIfStale(version)
        onPauseOrDispose {}
    }
    // An empty list shows the error itself.
    LaunchedEffect(state.error) { state.error?.takeIf { state.items.isNotEmpty() && !state.offline }?.let { chrome.snackbar.showSnackbar(it) } }

    val items = remember(state.items, sort) { if (source == ItemSource.Recent) state.items else sort.sort(state.items) }
    val keptIds = remember(kept, session.account.id) { kept[session.account.id].orEmpty().map { it.itemId }.toSet() }
    val folder = state.folder?.item
    val inFolder = source is ItemSource.Folder
    var menuFor by remember { mutableStateOf<List<DriveItem>>(emptyList()) }
    var adding by rememberSaveable { mutableStateOf(false) }

    fun act(action: ItemAction, on: List<DriveItem>) {
        menuFor = emptyList()
        vm.clearSelection()
        val only = on.singleOrNull()
        if (action == ItemAction.OPEN && only?.isFolder == true) onOpenFolder(only.id) else chrome.act(action, on)
    }

    val gestures = ItemGestures(
        selectedIds = state.selectedIds,
        keptIds = keptIds,
        onOpen = { act(if (it.canOpen) ItemAction.OPEN else ItemAction.INFO, listOf(it)) },
        onToggle = vm::toggle,
        onMore = { menuFor = listOf(it) },
    )
    BackHandler(gestures.selecting, vm::clearSelection)

    val scrollBehavior = TopAppBarDefaults.pinnedScrollBehavior()
    Scaffold(
        snackbarHost = { SnackbarHost(LocalAppChrome.current.snackbar) },
        modifier = Modifier.nestedScroll(scrollBehavior.nestedScrollConnection),
        topBar = {
            if (gestures.selecting) {
                SelectionBar(
                    count = state.selectedIds.size,
                    onClear = vm::clearSelection,
                    onSelectAll = vm::selectAll,
                ) {
                    val selected = state.selected
                    val offered = actionsFor(selected, keptIds, canMove = inFolder, hasTags = chrome.hasTags)
                    listOf(ItemAction.MOVE, ItemAction.DELETE).filter { it in offered }.forEach { action ->
                        IconButton(onClick = { act(action, selected) }) { Icon(action.icon, stringResource(action.label)) }
                    }
                    IconButton(onClick = { menuFor = selected }) {
                        Icon(Icons.Outlined.MoreVert, stringResource(R.string.more_options))
                    }
                }
            } else {
                TopAppBar(
                    title = {
                        Text(
                            if (inFolder) folder?.name.orEmpty() else stringResource(if (source == ItemSource.Recent) R.string.recent else R.string.shared_with_me),
                            maxLines = 1, overflow = TextOverflow.Ellipsis,
                        )
                    },
                    navigationIcon = {
                        IconButton(onClick = onBack) {
                            Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.back))
                        }
                    },
                    actions = {
                        if (folder?.can(Capability.SHARE) == true) {
                            IconButton(onClick = { chrome.act(ItemAction.SHARE, listOf(folder)) }) {
                                Icon(
                                    Icons.Outlined.PersonAdd,
                                    stringResource(if (folder.isDriveRoot) R.string.manage_access else R.string.share),
                                )
                            }
                        }
                        AppBarActions(searchFrom = state.folder?.let { SearchOrigin(it.item.id, topId = (it.path.firstOrNull()?.id ?: it.item.id)) })
                    },
                    scrollBehavior = scrollBehavior,
                )
            }
        },
        floatingActionButton = {
            if (folder?.can(Capability.CREATE) == true && !gestures.selecting) {
                FloatingActionButton(onClick = { adding = true }) { Icon(Icons.Outlined.Add, stringResource(R.string.add)) }
            }
        },
    ) { padding ->
        PullToRefreshBox(state.refreshing, vm::refresh, Modifier.padding(padding).fillMaxSize()) {
            val (icon, empty) = when (source) {
                is ItemSource.Folder -> Icons.Outlined.FolderOpen to R.string.folder_empty
                ItemSource.SharedWithMe -> Icons.Outlined.FolderShared to R.string.shared_empty
                ItemSource.Recent -> Icons.Outlined.Schedule to R.string.recent_empty
            }
            when {
                state.loading -> LoadingBox()
                items.isEmpty() && state.error != null ->
                    EmptyState(icon, state.error.orEmpty(), actionLabel = stringResource(R.string.retry), onAction = vm::retry)
                items.isEmpty() -> EmptyState(icon, stringResource(empty))
                else -> Column {
                    if (state.offline) OfflineNotice()
                    Row(
                        Modifier.fillMaxWidth().padding(start = 8.dp, end = 4.dp),
                        horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically,
                    ) {
                        if (source == ItemSource.Recent) Spacer(Modifier) else SortButton(sort, container.lists::setSort)
                        IconButton(onClick = { container.lists.setGrid(!grid) }) {
                            Icon(
                                if (grid) Icons.AutoMirrored.Outlined.ViewList else Icons.Outlined.GridView,
                                stringResource(if (grid) R.string.view_list else R.string.view_grid),
                            )
                        }
                    }
                    if (grid) ItemGrid(items, gestures) else ItemList(items, gestures)
                }
            }
        }
    }

    if (menuFor.isNotEmpty()) {
        val on = menuFor
        ItemActionsSheet(on, actionsFor(on, keptIds, canMove = inFolder, hasTags = chrome.hasTags), onAction = { act(it, on) }, onDismiss = { menuFor = emptyList() })
    }
    if (folder != null) AddSheet(session, folder, visible = adding, onDismiss = { adding = false })
}

/** The app bar while items are selected. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SelectionBar(count: Int, onClear: () -> Unit, onSelectAll: () -> Unit, actions: @Composable () -> Unit) {
    TopAppBar(
        title = { Text(stringResource(R.string.selected_count, count)) },
        navigationIcon = { IconButton(onClick = onClear) { Icon(Icons.Outlined.Close, stringResource(R.string.clear_selection)) } },
        actions = {
            IconButton(onClick = onSelectAll) { Icon(Icons.Outlined.SelectAll, stringResource(R.string.select_all)) }
            actions()
        },
        colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh),
    )
}

private val SortOrder.label: Int
    get() = when (this) {
        SortOrder.NAME -> R.string.sort_name
        SortOrder.MODIFIED -> R.string.sort_modified
        SortOrder.SIZE -> R.string.sort_size
    }

@Composable
private fun SortButton(current: SortOrder, onSelect: (SortOrder) -> Unit) {
    var open by remember { mutableStateOf(false) }
    TextButton(onClick = { open = true }) {
        Icon(Icons.AutoMirrored.Outlined.Sort, stringResource(R.string.sort_by), Modifier.size(18.dp))
        Text(stringResource(current.label), Modifier.padding(start = 8.dp))
        DropdownMenu(open, { open = false }) {
            SortOrder.entries.forEach { order ->
                DropdownMenuItem(
                    text = { Text(stringResource(order.label)) },
                    trailingIcon = if (order == current) { { Icon(Icons.Outlined.Check, stringResource(R.string.selected_option)) } } else null,
                    onClick = { open = false; onSelect(order) },
                )
            }
        }
    }
}
