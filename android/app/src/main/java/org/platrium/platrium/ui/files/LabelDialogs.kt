package org.platrium.platrium.ui.files

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Circle
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Circle
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import org.platrium.platrium.R
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.ConfidentialityTag
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.ItemColor
import org.platrium.platrium.data.files.level
import org.platrium.platrium.data.files.mayChange
import org.platrium.platrium.ui.common.TagBadge
import org.platrium.platrium.ui.common.color
import org.platrium.platrium.ui.common.label

/** Gives folders a color, the same for everyone who sees them. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun FolderColorSheet(folders: List<DriveItem>, onChoose: (ItemColor?) -> Unit, onDismiss: () -> Unit) {
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState()).selectableGroup().padding(bottom = 16.dp)) {
            (ItemColor.entries + null).forEach { color ->
                val selected = folders.all { it.color == color }
                Row(
                    Modifier.fillMaxWidth().selectable(selected, role = Role.RadioButton) { onChoose(color) }
                        .heightIn(min = 48.dp).padding(horizontal = 16.dp),
                    horizontalArrangement = Arrangement.spacedBy(16.dp), verticalAlignment = Alignment.CenterVertically,
                ) {
                    Icon(
                        if (color != null) Icons.Filled.Circle else Icons.Outlined.Circle, null,
                        tint = color?.color ?: MaterialTheme.colorScheme.outline,
                    )
                    Text(stringResource(color?.label ?: R.string.none), Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                    if (selected) Icon(Icons.Outlined.Check, null, tint = MaterialTheme.colorScheme.primary)
                }
            }
        }
    }
}

/** Chooses how confidential a file, folder or drive is. */
@Composable
fun ConfidentialityDialog(item: DriveItem, tags: List<ConfidentialityTag>, onConfirm: (String?) -> Unit, onDismiss: () -> Unit) {
    var chosen by rememberSaveable { mutableStateOf(item.ownTagId) }
    // More than its own tag says, so it comes from a folder above.
    val inherited = item.confidentiality?.takeIf { tags.level(it.id) > tags.level(item.ownTagId) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.confidentiality)) },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), Arrangement.spacedBy(4.dp)) {
                Text(stringResource(if (item.isFolder) R.string.confidentiality_folder else R.string.confidentiality_file))
                if (inherited != null) Text(stringResource(R.string.confidentiality_inherited, inherited.name))
                Column(Modifier.selectableGroup()) {
                    (listOf<ConfidentialityTag?>(null) + tags).forEach { tag ->
                        val allowed = tag?.id == item.ownTagId || tags.mayChange(item, tag?.id)
                        Row(
                            Modifier.fillMaxWidth().alpha(if (allowed) 1f else 0.4f)
                                .selectable(chosen == tag?.id, enabled = allowed, role = Role.RadioButton) { chosen = tag?.id }
                                .heightIn(min = 48.dp),
                            horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically,
                        ) {
                            RadioButton(chosen == tag?.id, onClick = null, enabled = allowed)
                            Column(Modifier.padding(vertical = 8.dp)) {
                                if (tag == null) Text(stringResource(R.string.none)) else TagBadge(tag)
                                if (!tag?.description.isNullOrEmpty()) {
                                    Text(tag.description, style = MaterialTheme.typography.bodySmall)
                                }
                            }
                        }
                    }
                }
                if (item.ownTagId != null && !item.can(Capability.MANAGE)) {
                    Text(stringResource(R.string.confidentiality_lower), style = MaterialTheme.typography.bodySmall)
                }
            }
        },
        confirmButton = {
            TextButton(onClick = { onConfirm(chosen) }, enabled = chosen != item.ownTagId) { Text(stringResource(R.string.save)) }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) } },
    )
}
