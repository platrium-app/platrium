package org.platrium.platrium.ui.files

import androidx.compose.animation.core.animateDpAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.filled.DownloadForOffline
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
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
import androidx.compose.ui.draw.blur
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import org.platrium.platrium.R
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.nameMatches
import org.platrium.platrium.ui.common.ItemPicture
import org.platrium.platrium.ui.common.ProcessingText
import org.platrium.platrium.ui.common.TagBadge
import org.platrium.platrium.ui.common.formatBytes
import org.platrium.platrium.ui.common.formatDate
import org.platrium.platrium.ui.common.icon
import org.platrium.platrium.ui.common.text
import org.platrium.platrium.ui.common.thumbnailOf
import org.platrium.platrium.ui.common.tint

@Composable
private fun DriveItem.subtitle(): String = listOfNotNull(
    if (isFolder) null else size?.let(::formatBytes),
    activity?.text() ?: updatedAt.takeIf { it.isNotEmpty() }?.let(::formatDate),
).joinToString(" · ")

/** Taps and long presses in a list. While something is selected, a tap selects too. */
class ItemGestures(
    val selectedIds: Set<String>,
    val keptIds: Set<String>,
    val onOpen: (DriveItem) -> Unit,
    val onToggle: (DriveItem) -> Unit,
    val onMore: (DriveItem) -> Unit,
    /** Whether a long press selects. Otherwise it does the same as [onMore]. */
    val canSelect: Boolean = true,
) {
    val selecting: Boolean get() = selectedIds.isNotEmpty()
    fun tap(item: DriveItem) = if (selecting) onToggle(item) else onOpen(item)
}

@Composable
fun ItemList(items: List<DriveItem>, gestures: ItemGestures) {
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 88.dp)) {
        items(items, key = { it.id }) { ItemRow(it, gestures, Modifier.animateItem()) }
    }
}

@Composable
fun ItemGrid(items: List<DriveItem>, gestures: ItemGestures) {
    LazyVerticalGrid(
        columns = GridCells.Adaptive(160.dp),
        modifier = Modifier.fillMaxSize(),
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 88.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        items(items, key = { it.id }) { ItemTile(it, gestures, Modifier.animateItem(), inGrid = true) }
    }
}

@Composable
private fun Modifier.itemGestures(item: DriveItem, gestures: ItemGestures): Modifier {
    val isSelected = item.id in gestures.selectedIds
    return combinedClickable(
        onClickLabel = stringResource(if (gestures.selecting) R.string.select else R.string.open),
        onLongClickLabel = stringResource(if (gestures.canSelect) R.string.select else R.string.more_options),
        onLongClick = { gestures.onToggle(item) },
        onClick = { gestures.tap(item) },
    ).semantics { if (gestures.selecting) selected = isSelected }
}

@Composable
fun ItemRow(
    item: DriveItem,
    gestures: ItemGestures,
    modifier: Modifier = Modifier,
    /** What was searched for. Where it is in the name is marked. */
    match: String = "",
    /** The folders it is in, where that isn't clear. */
    location: String? = null,
) {
    val selected = item.id in gestures.selectedIds
    ListItem(
        modifier = modifier.itemGestures(item, gestures),
        colors = ListItemDefaults.colors(
            containerColor = if (selected) MaterialTheme.colorScheme.secondaryContainer else Color.Transparent,
        ),
        leadingContent = { ItemThumbnail(item, selected) },
        headlineContent = { Text(marked(item.name, match), maxLines = 1, overflow = TextOverflow.Ellipsis) },
        supportingContent = { Subtitle(item, item.id in gestures.keptIds, location) },
        trailingContent = { if (!gestures.selecting) MoreButton(item, gestures) },
    )
}

/**
 * A file's thumbnail, or its icon on a tint of its color, with the name on a frosted strip over
 * the bottom. In a grid there are the details and the menu too.
 */
@Composable
fun ItemTile(item: DriveItem, gestures: ItemGestures, modifier: Modifier = Modifier, inGrid: Boolean = false) {
    val selected = item.id in gestures.selectedIds
    val picture = thumbnailOf(item)
    val stripHeight = if (inGrid) 56.dp else 40.dp
    val frame by animateDpAsState(if (selected) 6.dp else 0.dp, label = "frame")
    val colors = MaterialTheme.colorScheme
    Box(
        modifier.fillMaxWidth().aspectRatio(if (inGrid) 1.2f else 1.4f).clip(MaterialTheme.shapes.large)
            // The frame takes its room from the tile, so that the edge of a list can't cut it off.
            .then(if (selected) Modifier.background(colors.primaryContainer).border(2.dp, colors.primary, MaterialTheme.shapes.large) else Modifier)
            .itemGestures(item, gestures).padding(frame),
    ) {
        val shape = if (selected) MaterialTheme.shapes.medium else MaterialTheme.shapes.large
        Box(
            Modifier.fillMaxSize().clip(shape).border(Dp.Hairline, colors.outlineVariant, shape)
                .background(colors.surfaceContainerLow).background(item.tint.copy(alpha = 0.18f)),
        ) {
            if (picture != null) {
                ItemPicture(item, picture, Modifier.fillMaxSize())
                // The same again, blurred, only behind the strip. Android 11 can't blur, and shows it as it is.
                ItemPicture(
                    item, picture,
                    Modifier.fillMaxSize()
                        .drawWithContent { clipRect(top = size.height - stripHeight.toPx()) { this@drawWithContent.drawContent() } }
                        .blur(16.dp),
                )
            } else {
                Box(Modifier.fillMaxSize().padding(bottom = stripHeight), contentAlignment = Alignment.Center) {
                    ItemIcon(item, selected = false, Modifier.size(40.dp))
                }
            }
            Row(
                Modifier.align(Alignment.BottomStart).fillMaxWidth().height(stripHeight)
                    .background(colors.surface.copy(alpha = 0.75f)).padding(start = 12.dp, end = if (inGrid) 0.dp else 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(Modifier.weight(1f)) {
                    Text(item.name, maxLines = 1, overflow = TextOverflow.MiddleEllipsis, style = MaterialTheme.typography.labelLarge)
                    if (inGrid) Subtitle(item, item.id in gestures.keptIds)
                }
                if (inGrid && !gestures.selecting) MoreButton(item, gestures) else if (inGrid) Spacer(Modifier.width(12.dp))
            }
            if (selected) {
                Icon(
                    Icons.Filled.CheckCircle, contentDescription = null, tint = colors.primary,
                    modifier = Modifier.align(Alignment.TopEnd).padding(8.dp).background(colors.surface, CircleShape),
                )
            }
        }
    }
}

@Composable
fun ItemThumbnail(item: DriveItem, selected: Boolean = false) {
    val picture = thumbnailOf(item)
    Box(Modifier.size(36.dp), contentAlignment = Alignment.Center) {
        if (selected || picture == null) {
            ItemIcon(item, selected)
        } else {
            // A white page has an edge too.
            val shape = MaterialTheme.shapes.extraSmall
            ItemPicture(item, picture, Modifier.fillMaxSize().clip(shape).border(Dp.Hairline, MaterialTheme.colorScheme.outlineVariant, shape))
        }
    }
}

@Composable
private fun ItemIcon(item: DriveItem, selected: Boolean, modifier: Modifier = Modifier) {
    Icon(
        if (selected) Icons.Filled.CheckCircle else item.icon,
        // The name says enough for a file; a folder has no other sign of being one.
        contentDescription = if (item.isFolder) stringResource(R.string.kind_folder) else null,
        modifier = modifier,
        tint = if (selected) MaterialTheme.colorScheme.primary else item.tint,
    )
}

@Composable
private fun Subtitle(item: DriveItem, kept: Boolean, location: String? = null) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        if (kept) {
            Icon(
                Icons.Filled.DownloadForOffline, stringResource(R.string.kept_on_device),
                Modifier.size(14.dp), tint = MaterialTheme.colorScheme.primary,
            )
        }
        item.confidentiality?.let { TagBadge(it) }
        if (item.isProcessing) return@Row ProcessingText()
        if (location != null) {
            Text(
                location, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.MiddleEllipsis,
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
        Text(
            if (location == null) item.subtitle() else "· ${formatDate(item.updatedAt)}", maxLines = 1, overflow = TextOverflow.Ellipsis,
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
    }
}

@Composable
private fun MoreButton(item: DriveItem, gestures: ItemGestures) {
    IconButton(onClick = { gestures.onMore(item) }) {
        Icon(Icons.Outlined.MoreVert, contentDescription = stringResource(R.string.more_options_for, item.name))
    }
}

/** A name with the parts marked that a search for [match] found. */
@Composable
private fun marked(name: String, match: String): AnnotatedString {
    val style = SpanStyle(color = MaterialTheme.colorScheme.primary, fontWeight = FontWeight.SemiBold)
    return remember(name, match, style) {
        buildAnnotatedString {
            append(name)
            nameMatches(name, match).forEach { addStyle(style, it.first, it.last + 1) }
        }
    }
}

/** Everything that can be done to [items], in a sheet with room for long labels. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ItemActionsSheet(
    items: List<DriveItem>,
    actions: List<ItemAction>,
    onAction: (ItemAction) -> Unit,
    onDismiss: () -> Unit,
    icon: ImageVector? = items.singleOrNull()?.let { it.icon },
) {
    val only = items.singleOrNull()
    ModalBottomSheet(onDismissRequest = onDismiss) {
        LazyColumn {
            item {
                ListItem(
                    colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                    leadingContent = icon?.let { { Icon(it, null, tint = only?.tint ?: MaterialTheme.colorScheme.primary) } },
                    headlineContent = {
                        Text(
                            only?.name ?: pluralStringResource(R.plurals.items, items.size, items.size),
                            maxLines = 2, overflow = TextOverflow.Ellipsis,
                        )
                    },
                )
                HorizontalDivider()
            }
            items(actions, key = { it.name }) { action ->
                val drive = action == ItemAction.SHARE && only?.isDriveRoot == true
                SheetRow(stringResource(if (drive) R.string.manage_access else action.label), action.icon) { onAction(action) }
            }
        }
    }
}

@Composable
fun SheetRow(label: String, icon: ImageVector, onClick: () -> Unit) {
    // Lower than a list item, so that a file's actions fit on the screen, but still easy to tap.
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).heightIn(min = 48.dp).padding(horizontal = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(16.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(label, style = MaterialTheme.typography.bodyLarge)
    }
}

/** A one-field dialog for naming a new folder or renaming an item. */
@Composable
fun NameDialog(
    title: String, initial: String, confirmLabel: String, onConfirm: (String) -> Unit, onDismiss: () -> Unit,
    /** Whether nothing is an answer too, which takes the name away. */
    isOptional: Boolean = false,
) {
    // Typing replaces the name but keeps the extension.
    val stem = initial.lastIndexOf('.').takeIf { it > 0 && !isOptional } ?: initial.length
    var name by rememberSaveable(stateSaver = TextFieldValue.Saver) { mutableStateOf(TextFieldValue(initial, TextRange(0, stem))) }
    val text = name.text.trim()
    val valid = (isOptional || text.isNotEmpty()) && text != initial
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { focus.requestFocus() }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = {
            OutlinedTextField(
                name, { name = it },
                modifier = Modifier.focusRequester(focus),
                singleLine = true,
                label = { Text(stringResource(R.string.name)) },
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(onDone = { if (valid) onConfirm(text) }),
            )
        },
        confirmButton = { TextButton(onClick = { onConfirm(text) }, enabled = valid) { Text(confirmLabel) } },
        dismissButton = { TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) } },
    )
}

/** Asks before something that takes things away. */
@Composable
fun ConfirmDialog(title: String, body: String, confirmLabel: String, onConfirm: () -> Unit, onDismiss: () -> Unit) {
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(title) },
        text = { Text(body) },
        confirmButton = {
            TextButton(onClick = onConfirm) { Text(confirmLabel, color = MaterialTheme.colorScheme.error) }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) } },
    )
}

/** Says that a list is a saved one. */
@Composable
fun OfflineNotice() {
    Text(
        stringResource(R.string.offline_saved_list), Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
        color = MaterialTheme.colorScheme.onSurfaceVariant, textAlign = TextAlign.Center, style = MaterialTheme.typography.bodySmall,
    )
}
