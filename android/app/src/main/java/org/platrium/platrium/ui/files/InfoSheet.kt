package org.platrium.platrium.ui.files

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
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
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.ItemDetails
import org.platrium.platrium.data.userMessage
import org.platrium.platrium.ui.common.formatBytes
import org.platrium.platrium.ui.common.DriveIcon
import org.platrium.platrium.ui.common.StorageRing
import org.platrium.platrium.ui.common.formatDateTime
import org.platrium.platrium.ui.common.humanize
import org.platrium.platrium.ui.common.iconFor
import org.platrium.platrium.ui.common.tint

/** What the server knows about one item. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun InfoSheet(session: AccountSession, item: DriveItem, onDismiss: () -> Unit) {
    var details by remember(item.id) { mutableStateOf<ItemDetails?>(null) }
    var error by remember(item.id) { mutableStateOf<String?>(null) }
    var attempt by remember(item.id) { mutableIntStateOf(0) }

    LaunchedEffect(item.id, attempt) {
        error = null
        try {
            details = session.files.details(item.id)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = userMessage(e)
        }
    }

    ModalBottomSheet(onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(bottom = 16.dp)) {
            val shown = details?.item ?: item
            ListItem(
                colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                leadingContent = { Icon(if (shown.isFolder && item.isDriveRoot) DriveIcon else iconFor(shown.isFolder, shown.mimeType), null, tint = shown.tint) },
                headlineContent = { Text(shown.name, style = MaterialTheme.typography.titleLarge) },
            )
            val found = details
            when {
                found != null -> SelectionContainer { Column { Rows(found, item.sharedRole) } }
                error != null -> Column(Modifier.padding(24.dp)) {
                    Text(error.orEmpty(), color = MaterialTheme.colorScheme.error)
                    OutlinedButton(onClick = { attempt++ }, Modifier.padding(top = 12.dp)) { Text(stringResource(R.string.retry)) }
                }
                else -> Box(Modifier.fillMaxWidth().padding(32.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
            }
        }
    }
}

@Composable
private fun Rows(details: ItemDetails, sharedRole: String?) {
    val item = details.item
    val drive = details.drive
    val kind = when {
        drive != null -> stringResource(if (drive.isShared) R.string.info_shared_drive else R.string.info_my_drive)
        item.isFolder -> stringResource(R.string.kind_folder)
        else -> item.mimeType ?: stringResource(R.string.info_file)
    }
    InfoRow(R.string.info_kind, kind)
    item.size?.takeIf { !item.isFolder }?.let { InfoRow(R.string.info_size, formatBytes(it)) }
    if (item.isProcessing) InfoRow(R.string.info_status, stringResource(R.string.processing))
    if (details.path.isNotEmpty()) InfoRow(R.string.info_where, details.path.joinToString(" › ") { it.name })
    item.confidentiality?.let { InfoRow(R.string.confidentiality, it.name) }
    sharedRole?.let { InfoRow(R.string.info_shared_as, humanize(it)) }
    if (drive != null) {
        val storage = drive.storage
        InfoRow(R.string.info_files, formatBytes(storage.files))
        InfoRow(R.string.info_old_versions, formatBytes(storage.versions))
        InfoRow(
            R.string.info_limit,
            storage.limit?.let { stringResource(R.string.info_limit_used, formatBytes(it), storage.percent ?: 0) } ?: stringResource(R.string.info_unlimited),
            note = R.string.info_versions_free.takeIf { storage.limit != null && !storage.countsVersions },
            trailing = storage.limit?.let { { StorageRing(storage) } },
        )
    }
    InfoRow(R.string.info_created, formatDateTime(item.createdAt))
    InfoRow(R.string.info_modified, formatDateTime(item.updatedAt))
    details.versionCount?.let { InfoRow(R.string.info_versions, it.toString()) }
    details.versionName?.let { InfoRow(R.string.info_version_name, it) }
    val can = listOf(
        Capability.DOWNLOAD to R.string.can_download,
        Capability.EDIT to R.string.can_edit,
        Capability.CREATE to R.string.can_create,
        Capability.MOVE to R.string.can_move,
        Capability.SHARE to R.string.can_share,
        Capability.TRASH to R.string.can_trash,
    ).filter { (capability, _) ->
        when (capability) {
            Capability.TRASH -> item.canTrash
            Capability.MOVE -> !item.isDriveRoot && item.can(capability)
            Capability.CREATE -> item.isFolder && item.can(capability)
            else -> item.can(capability)
        }
    }
    InfoRow(R.string.info_you_can, (listOf(R.string.info_only_view) + can.map { it.second }).map { stringResource(it) }.joinToString(", "))
}

@Composable
private fun InfoRow(label: Int, value: String, note: Int? = null, trailing: (@Composable () -> Unit)? = null) {
    ListItem(
        colors = ListItemDefaults.colors(containerColor = Color.Transparent),
        overlineContent = { Text(stringResource(label)) },
        headlineContent = { Text(value) },
        supportingContent = note?.let { { Text(stringResource(it)) } },
        trailingContent = trailing,
    )
}
