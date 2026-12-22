package org.platrium.platrium.ui.transfers

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Cancel
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Download
import androidx.compose.material.icons.outlined.DownloadForOffline
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Upload
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import org.platrium.platrium.R
import org.platrium.platrium.core.transfer.Transfer
import org.platrium.platrium.core.transfer.TransferKind
import org.platrium.platrium.core.transfer.TransferManager
import org.platrium.platrium.core.transfer.TransferState
import org.platrium.platrium.ui.common.formatBytes

/** Uploads and downloads: what runs, and how the rest ended. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun TransfersSheet(transfers: List<Transfer>, manager: TransferManager, onOpen: (Transfer) -> Unit, onClose: () -> Unit) {
    ModalBottomSheet(onDismissRequest = onClose) {
        Row(
            Modifier.fillMaxWidth().padding(start = 24.dp, end = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(stringResource(R.string.transfers), style = MaterialTheme.typography.titleLarge)
            if (transfers.any { !it.state.isActive }) {
                TextButton(onClick = manager::clearFinished) { Text(stringResource(R.string.transfer_clear)) }
            }
        }
        if (transfers.isEmpty()) {
            Text(
                stringResource(R.string.transfers_empty),
                modifier = Modifier.padding(24.dp),
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        } else {
            LazyColumn {
                items(transfers, key = { it.id }) { TransferRow(it, manager, onOpen, Modifier.animateItem()) }
            }
        }
    }
}

@Composable
private fun TransferRow(transfer: Transfer, manager: TransferManager, onOpen: (Transfer) -> Unit, modifier: Modifier = Modifier) {
    val state = transfer.state
    ListItem(
        modifier = if (transfer.savedUri != null) modifier.clickable { onOpen(transfer) } else modifier,
        colors = ListItemDefaults.colors(containerColor = Color.Transparent),
        leadingContent = {
            Icon(
                when (transfer.kind) {
                    TransferKind.UPLOAD -> Icons.Outlined.Upload
                    TransferKind.SAVE -> Icons.Outlined.Download
                    TransferKind.KEEP -> Icons.Outlined.DownloadForOffline
                },
                contentDescription = null,
                tint = if (state.isFailure) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant,
            )
        },
        headlineContent = {
            Text(
                transfer.names.singleOrNull() ?: pluralStringResource(R.plurals.items, transfer.names.size, transfer.names.size),
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        },
        supportingContent = {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(status(transfer), color = if (state.isFailure) MaterialTheme.colorScheme.error else Color.Unspecified)
                if (state is TransferState.PartlyFailed) {
                    state.failures.take(MAX_FAILURES).forEach {
                        Text("${it.path}: ${it.message}", style = MaterialTheme.typography.bodySmall)
                    }
                }
                if (state.isActive) {
                    val fraction = transfer.fraction
                    if (fraction != null) LinearProgressIndicator({ fraction }, Modifier.fillMaxWidth())
                    else LinearProgressIndicator(Modifier.fillMaxWidth())
                }
            }
        },
        trailingContent = {
            Row {
                if (transfer.canRetry) {
                    IconButton(onClick = { manager.retry(transfer.id) }) { Icon(Icons.Outlined.Refresh, stringResource(R.string.retry)) }
                }
                if (state.isActive) {
                    IconButton(onClick = { manager.cancel(transfer.id) }) { Icon(Icons.Outlined.Cancel, stringResource(R.string.transfer_cancel)) }
                } else {
                    IconButton(onClick = { manager.dismiss(transfer.id) }) { Icon(Icons.Outlined.Close, stringResource(R.string.transfer_dismiss)) }
                }
            }
        },
    )
}

@Composable
private fun status(transfer: Transfer): String = when (val state = transfer.state) {
    TransferState.Preparing -> stringResource(R.string.transfer_preparing)
    TransferState.Running -> listOfNotNull(
        if (transfer.totalBytes > 0) stringResource(R.string.transfer_progress, formatBytes(transfer.bytes), formatBytes(transfer.totalBytes)) else null,
        if (transfer.filesTotal > 1) stringResource(R.string.transfer_files, transfer.filesDone, transfer.filesTotal) else null,
    ).joinToString(" · ")
    TransferState.Done -> stringResource(
        when (transfer.kind) {
            TransferKind.UPLOAD -> R.string.transfer_uploaded
            TransferKind.SAVE -> R.string.transfer_saved
            TransferKind.KEEP -> R.string.transfer_kept
        },
    )
    TransferState.Cancelled -> stringResource(R.string.transfer_cancelled)
    is TransferState.PartlyFailed -> pluralStringResource(R.plurals.transfer_partly_failed, state.failures.size, state.failures.size)
    is TransferState.Failed -> state.message
}

private const val MAX_FAILURES = 5
