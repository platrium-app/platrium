package org.platrium.platrium.ui.search

import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.ArrowDropDown
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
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
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import org.platrium.platrium.R
import org.platrium.platrium.data.files.Drive
import org.platrium.platrium.data.files.SearchFilters
import org.platrium.platrium.data.files.SearchFilters.Kind
import org.platrium.platrium.data.files.SearchFilters.Modified
import org.platrium.platrium.data.files.SearchFilters.Owner
import org.platrium.platrium.data.files.SearchFilters.Place
import org.platrium.platrium.data.sharing.SharingRepository
import org.platrium.platrium.data.sharing.Subject
import org.platrium.platrium.data.userMessage

private val Kind.label: Int
    get() = when (this) {
        Kind.FOLDER -> R.string.type_folders
        Kind.DOCUMENT -> R.string.type_documents
        Kind.SPREADSHEET -> R.string.type_spreadsheets
        Kind.PRESENTATION -> R.string.type_presentations
        Kind.PDF -> R.string.type_pdfs
        Kind.IMAGE -> R.string.type_images
        Kind.VIDEO -> R.string.type_videos
        Kind.AUDIO -> R.string.type_audio
    }

private val Modified.label: Int
    get() = when (this) {
        Modified.TODAY -> R.string.modified_today
        Modified.WEEK -> R.string.modified_week
        Modified.MONTH -> R.string.modified_month
        Modified.YEAR -> R.string.modified_year
        Modified.LAST_YEAR -> R.string.modified_last_year
    }

@Composable
internal fun Place.label(drives: List<Drive>): String = when (this) {
    Place.MyDrive -> stringResource(R.string.my_drive)
    Place.SharedWithMe -> stringResource(R.string.shared_with_me)
    is Place.Drive -> drives.firstOrNull { it.id == id }?.name.orEmpty()
}

/** The menus that limit a search. They scroll sideways where they don't fit. */
@Composable
fun SearchFilterRow(filters: SearchFilters, drives: List<Drive>, userId: String, sharing: SharingRepository, onChange: (SearchFilters) -> Unit) {
    var pickingOwner by rememberSaveable { mutableStateOf(false) }
    val me = Owner(userId, stringResource(R.string.owner_me))
    Row(
        Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically,
    ) {
        FilterMenu(
            R.string.filter_type, R.string.any_type, Kind.entries, filters.kind, { stringResource(it.label) },
            onSelect = { onChange(filters.copy(kind = it)) },
        )
        FilterMenu(
            R.string.filter_modified, R.string.any_time, Modified.entries, filters.modified, { stringResource(it.label) },
            onSelect = { onChange(filters.copy(modified = it)) },
        )
        FilterMenu(
            R.string.filter_where, R.string.everywhere,
            listOf(Place.MyDrive, Place.SharedWithMe) + drives.filter { it.isShared }.map { Place.Drive(it.id) },
            filters.place, { it.label(drives) }, onSelect = { onChange(filters.copy(place = it)) },
        )
        FilterMenu(
            R.string.filter_owner, R.string.anyone, listOfNotNull(me, filters.owner?.takeIf { it != me }), filters.owner, { it.name },
            onSelect = { onChange(filters.copy(owner = it)) }, onOther = { pickingOwner = true },
        )
        if (!filters.isEmpty) TextButton(onClick = { onChange(SearchFilters.NONE) }) { Text(stringResource(R.string.clear)) }
    }
    if (pickingOwner) {
        OwnerDialog(
            sharing, onPick = { pickingOwner = false; onChange(filters.copy(owner = Owner(it.id, it.name))) },
            onDismiss = { pickingOwner = false },
        )
    }
}

/** A chip that says what was chosen, and opens a menu. */
@Composable
private fun <T : Any> FilterMenu(
    name: Int, any: Int, options: List<T>, selected: T?, label: @Composable (T) -> String, onSelect: (T?) -> Unit, onOther: (() -> Unit)? = null,
) {
    var open by remember { mutableStateOf(false) }
    val title = stringResource(name)
    val chosen = selected?.let { label(it) }
    Box {
        FilterChip(
            selected = selected != null,
            onClick = { open = true },
            label = {
                Text(
                    chosen ?: title,
                    Modifier.widthIn(max = 180.dp).semantics { if (chosen != null) contentDescription = "$title: $chosen" },
                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
            },
            trailingIcon = { Icon(Icons.Outlined.ArrowDropDown, null) },
        )
        DropdownMenu(open, { open = false }) {
            (listOf(null) + options).forEach { option ->
                DropdownMenuItem(
                    text = { Text(option?.let { label(it) } ?: stringResource(any)) },
                    trailingIcon = if (option == selected) { { Icon(Icons.Outlined.Check, stringResource(R.string.selected_option)) } } else null,
                    onClick = { open = false; onSelect(option) },
                )
            }
            if (onOther != null) DropdownMenuItem(text = { Text(stringResource(R.string.owner_other)) }, onClick = { open = false; onOther() })
        }
    }
}

/** Finds the person whose files to look for. */
@Composable
private fun OwnerDialog(sharing: SharingRepository, onPick: (Subject) -> Unit, onDismiss: () -> Unit) {
    var query by rememberSaveable { mutableStateOf("") }
    var people by remember { mutableStateOf<List<Subject>?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    val focus = remember { FocusRequester() }
    val text = query.trim()

    LaunchedEffect(Unit) { focus.requestFocus() }
    LaunchedEffect(text) {
        error = null
        // One letter matches too many people to be of use.
        if (text.length < 2) {
            people = null
            return@LaunchedEffect
        }
        delay(200)
        try {
            // Groups own nothing.
            people = sharing.searchDirectory(text).filter { it.type == "USER" }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = userMessage(e)
        }
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.filter_owner)) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(
                    query, { query = it }, Modifier.fillMaxWidth().focusRequester(focus),
                    placeholder = { Text(stringResource(R.string.owner_hint)) }, singleLine = true,
                )
                val found = people
                when {
                    error != null -> Text(error.orEmpty(), color = MaterialTheme.colorScheme.error)
                    found?.isEmpty() == true -> Text(stringResource(R.string.share_no_one_found))
                    found != null -> LazyColumn(Modifier.heightIn(max = 280.dp)) {
                        items(found, key = { it.id }) { person ->
                            ListItem(
                                headlineContent = { Text(person.name) }, supportingContent = person.email?.let { { Text(it) } },
                                modifier = Modifier.clickable { onPick(person) },
                                colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                            )
                        }
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) } },
    )
}
