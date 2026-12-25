package org.platrium.platrium.ui.search

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Search
import androidx.compose.material.icons.outlined.SearchOff
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.LifecycleResumeEffect
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.Narrowing
import org.platrium.platrium.data.files.nameMatches
import org.platrium.platrium.data.sharing.SharingRepository
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.files.ItemRow
import org.platrium.platrium.ui.files.PlaceRow
import org.platrium.platrium.ui.files.SectionHeader
import org.platrium.platrium.ui.files.driveIcon
import org.platrium.platrium.ui.files.itemMenuGestures
import org.platrium.platrium.ui.navigation.LocalAppChrome
import org.platrium.platrium.ui.navigation.Place

/** Where a search was started: a folder, and the topmost folder above it that the user can see. */
data class SearchOrigin(val folderId: String, val topId: String)

/**
 * Finds files and folders in everything the user can open, and the places in the app. Without an
 * [origin], it is one of the top-level destinations.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SearchScreen(session: AccountSession, origin: SearchOrigin?, onOpenFolder: (String) -> Unit, onOpenPlace: (Place) -> Unit, onBack: () -> Unit) {
    val container = rememberContainer()
    val vm = appViewModel(key = "search-${session.key}") { SearchViewModel(session.files, session.account.id, it.changes, origin?.folderId) }
    val state by vm.state.collectAsStateWithLifecycle()
    val version by container.changes.version.collectAsStateWithLifecycle()
    val kept by container.kept.kept.collectAsStateWithLifecycle()
    val sharing = remember(session) { SharingRepository(session.apollo) }
    val gestures = itemMenuGestures(session.account.id)
    val keyboard = LocalFocusManager.current
    val focus = remember { FocusRequester() }
    var focused by rememberSaveable { mutableStateOf(origin == null) }

    LaunchedEffect(Unit) {
        if (!focused) focus.requestFocus()
        focused = true
    }
    LifecycleResumeEffect(version) {
        vm.appeared(version)
        onPauseOrDispose {}
    }

    Scaffold(
        snackbarHost = { SnackbarHost(LocalAppChrome.current.snackbar) },
        topBar = {
            TopAppBar(
                title = {
                    TextField(
                        state.typed, vm::type, Modifier.fillMaxWidth().focusRequester(focus),
                        placeholder = { Text(stringResource(R.string.search_hint)) },
                        textStyle = MaterialTheme.typography.bodyLarge,
                        singleLine = true,
                        keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Search),
                        keyboardActions = KeyboardActions(onSearch = { keyboard.clearFocus(); vm.submit() }),
                        colors = TextFieldDefaults.colors(
                            focusedContainerColor = Color.Transparent, unfocusedContainerColor = Color.Transparent,
                            focusedIndicatorColor = Color.Transparent, unfocusedIndicatorColor = Color.Transparent,
                        ),
                    )
                },
                navigationIcon = {
                    if (origin == null) Icon(Icons.Outlined.Search, null, Modifier.padding(12.dp))
                    else IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.back)) }
                },
                actions = {
                    if (state.typed.isNotEmpty()) {
                        IconButton(onClick = { vm.type(""); focus.requestFocus() }) {
                            Icon(Icons.Outlined.Close, stringResource(R.string.clear_search))
                        }
                    }
                },
            )
        },
    ) { padding ->
        Column(Modifier.padding(padding).fillMaxSize().imePadding()) {
            SearchFilterRow(state.filters, state.drives, session.account.remoteUserId, sharing, vm::filter)
            // Over what is there, so that nothing moves.
            if (state.searching) LinearProgressIndicator(Modifier.fillMaxWidth())

            // The filters are about files.
            val showsPlaces = state.text.isNotEmpty() && state.filters.isEmpty
            fun matches(name: String) = showsPlaces && nameMatches(name, state.text).isNotEmpty()
            val drives = state.drives.filter { matches(it.name) }
            val places = Place.entries
                .filter { it != Place.Kept || kept[session.account.id].orEmpty().isNotEmpty() }
                .map { it to stringResource(it.label) }.filter { matches(it.second) }
            val hasPlaces = drives.isNotEmpty() || places.isNotEmpty()

            // The drive that a search for one or two letters looks in.
            val drive = state.filters.place?.label(state.drives)
                ?: if (origin == null) stringResource(R.string.my_drive)
                else state.drives.firstOrNull { it.id == origin.topId }?.name ?: stringResource(R.string.this_drive)
            val driveNote = if (state.narrowed == Narrowing.CURRENT_DRIVE) stringResource(R.string.search_only_from, drive) else null
            val insideNames = if (state.narrowed == Narrowing.NAME_START) stringResource(R.string.search_inside_names, drive) else null

            when {
                state.idle && state.recent.isEmpty() ->
                    EmptyState(Icons.Outlined.Search, stringResource(R.string.search_title), body = stringResource(R.string.search_body))
                state.idle -> LazyColumn(Modifier.fillMaxSize()) {
                    item { SectionHeader(stringResource(R.string.recent)) }
                    items(state.recent, key = { it.id }) { ItemRow(it, gestures) }
                }
                state.hits.isEmpty() && !hasPlaces -> when {
                    state.error != null -> EmptyState(
                        Icons.Outlined.SearchOff, state.error.orEmpty(), actionLabel = stringResource(R.string.retry), onAction = vm::retry,
                    )
                    // The first search says so above.
                    state.shown.isEmpty -> {}
                    insideNames != null -> EmptyState(
                        Icons.Outlined.SearchOff, stringResource(R.string.search_no_start, state.shown.text),
                        actionLabel = insideNames, onAction = vm::submit,
                    )
                    else -> EmptyState(Icons.Outlined.SearchOff, stringResource(R.string.search_nothing), body = driveNote)
                }
                else -> {
                    val list = rememberLazyListState()
                    // Another search starts at its first result.
                    LaunchedEffect(state.shown) { if (!list.isScrollInProgress && focused) list.scrollToItem(0) }
                    LazyColumn(Modifier.fillMaxSize(), list, contentPadding = PaddingValues(bottom = 16.dp)) {
                        if (hasPlaces) {
                            item { SectionHeader(stringResource(R.string.search_go_to)) }
                            items(drives, key = { "drive-${it.id}" }) { PlaceRow(it.name, driveIcon(it)) { onOpenFolder(it.id) } }
                            items(places, key = { it.first }) { (place, label) -> PlaceRow(label, place.icon) { onOpenPlace(place) } }
                            if (state.hits.isNotEmpty()) item { SectionHeader(stringResource(R.string.search_files)) }
                        }
                        items(state.hits, key = { it.item.id }) { hit ->
                            ItemRow(
                                hit.item, gestures, match = state.shown.text,
                                location = hit.location.joinToString(" / ").ifEmpty { stringResource(R.string.shared_with_me) },
                            )
                        }
                        if (state.nextCursor != null) {
                            item(key = "more") {
                                LaunchedEffect(state.nextCursor) { vm.loadMore() }
                                if (state.error == null) {
                                    CircularProgressIndicator(Modifier.fillMaxWidth().padding(16.dp).wrapContentWidth(Alignment.CenterHorizontally))
                                } else {
                                    TextButton(onClick = vm::loadMore, Modifier.fillMaxWidth()) { Text(stringResource(R.string.search_more_failed)) }
                                }
                            }
                        }
                        if (state.hits.isEmpty() && state.error != null) {
                            item { TextButton(onClick = vm::retry, Modifier.fillMaxWidth()) { Text(stringResource(R.string.search_failed)) } }
                        }
                        if (insideNames != null) item { PlaceRow(insideNames, Icons.Outlined.Search, vm::submit) }
                        if (driveNote != null) {
                            item {
                                Text(
                                    driveNote, Modifier.padding(16.dp),
                                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}
