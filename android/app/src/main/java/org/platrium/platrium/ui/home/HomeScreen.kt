package org.platrium.platrium.ui.home

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Home
import androidx.compose.material3.ExperimentalMaterial3Api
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
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.LoadingBox
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.files.ItemAction
import org.platrium.platrium.ui.files.ItemActionsSheet
import org.platrium.platrium.ui.files.ItemGestures
import org.platrium.platrium.ui.files.ItemRow
import org.platrium.platrium.ui.files.OfflineNotice
import org.platrium.platrium.ui.files.actionsFor
import org.platrium.platrium.ui.files.canOpen
import org.platrium.platrium.ui.navigation.AppBarActions
import org.platrium.platrium.ui.navigation.LocalAppChrome

/** Where people start: what they worked on last, and what others shared with them. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun HomeScreen(session: AccountSession, onOpenRecent: () -> Unit, onOpenShared: () -> Unit) {
    val container = rememberContainer()
    val vm = appViewModel(key = "home-${session.key}") { HomeViewModel(session.files, session.account.id, it.changes) }
    val state by vm.state.collectAsStateWithLifecycle()
    val version by container.changes.version.collectAsStateWithLifecycle()
    val kept by container.kept.kept.collectAsStateWithLifecycle()
    val keptIds = remember(kept, session.account.id) { kept[session.account.id].orEmpty().map { it.itemId }.toSet() }
    val chrome = LocalAppChrome.current
    var menuFor by remember { mutableStateOf<DriveItem?>(null) }
    val (recent, shared) = state.lists
    val isEmpty = recent.isEmpty() && shared.isEmpty()

    LifecycleResumeEffect(version) {
        vm.load()
        onPauseOrDispose {}
    }
    LaunchedEffect(state.error) { state.error?.takeIf { !isEmpty && !state.offline }?.let { chrome.snackbar.showSnackbar(it) } }

    val gestures = ItemGestures(
        selectedIds = emptySet(), keptIds = keptIds,
        onOpen = { chrome.act(if (it.canOpen) ItemAction.OPEN else ItemAction.INFO, listOf(it)) },
        // Nothing is selected here, so a long press shows what can be done.
        onToggle = { menuFor = it },
        onMore = { menuFor = it },
        canSelect = false,
    )
    Scaffold(
        snackbarHost = { SnackbarHost(chrome.snackbar) },
        topBar = { TopAppBar(title = { Text(stringResource(R.string.nav_home)) }, actions = { AppBarActions() }) },
    ) { padding ->
        PullToRefreshBox(state.refreshing, vm::refresh, Modifier.padding(padding).fillMaxSize()) {
            when {
                state.loading -> LoadingBox()
                isEmpty && state.error != null ->
                    EmptyState(Icons.Outlined.Home, state.error.orEmpty(), actionLabel = stringResource(R.string.retry), onAction = vm::refresh)
                else -> LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 16.dp)) {
                    if (state.offline) item { OfflineNotice() }
                    section(R.string.recent, R.string.recent_empty, recent, gestures, onOpenRecent)
                    section(R.string.shared_with_me, R.string.shared_empty, shared, gestures, onOpenShared)
                }
            }
        }
    }

    menuFor?.let { item ->
        val on = listOf(item)
        ItemActionsSheet(
            on, actionsFor(on, keptIds, canMove = false, hasTags = chrome.hasTags),
            onAction = { menuFor = null; chrome.act(it, on) }, onDismiss = { menuFor = null },
        )
    }
}

private fun LazyListScope.section(title: Int, empty: Int, items: List<DriveItem>, gestures: ItemGestures, onSeeAll: () -> Unit) {
    item(key = title) {
        Row(
            Modifier.fillMaxWidth().heightIn(min = 48.dp).padding(start = 16.dp, end = 8.dp, top = 8.dp),
            horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(stringResource(title), Modifier.semantics { heading() }, style = MaterialTheme.typography.titleMedium)
            if (items.isNotEmpty()) TextButton(onClick = onSeeAll) { Text(stringResource(R.string.see_all)) }
        }
        if (items.isEmpty()) {
            Text(
                stringResource(empty), Modifier.padding(horizontal = 16.dp),
                style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
    }
    // The same file can be in both.
    items(items, key = { "$title-${it.id}" }) { ItemRow(it, gestures, Modifier.animateItem()) }
}
