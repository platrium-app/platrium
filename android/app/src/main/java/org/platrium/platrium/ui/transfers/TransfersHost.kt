package org.platrium.platrium.ui.transfers

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.RequestPermission
import androidx.compose.material3.SnackbarDuration
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.SnackbarResult
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalResources
import org.platrium.platrium.R
import org.platrium.platrium.core.transfer.Transfer
import org.platrium.platrium.core.transfer.TransferKind
import org.platrium.platrium.core.transfer.TransferState
import org.platrium.platrium.core.transfer.mimeTypeFor
import org.platrium.platrium.ui.common.rememberContainer

/** Opens what a transfer saved. False if no app can. */
fun Context.openSaved(transfer: Transfer): Boolean {
    val uri = transfer.savedUri ?: return false
    val type = contentResolver.getType(uri) ?: mimeTypeFor(transfer.names.first())
    return try {
        startActivity(Intent(Intent.ACTION_VIEW).setDataAndType(uri, type).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
        true
    } catch (_: ActivityNotFoundException) {
        false
    }
}

/** Says how transfers ended, wherever in the app the user is by then. */
@Composable
fun TransferNotices(snackbar: SnackbarHostState, onShowTransfers: () -> Unit) {
    val context = LocalContext.current
    val resources = LocalResources.current
    val transfers = rememberContainer().transfers
    val show by rememberUpdatedState(onShowTransfers)

    LaunchedEffect(transfers) {
        transfers.completed.collect { transfer ->
            if (transfer.state.isFailure) {
                val name = transfer.names.singleOrNull() ?: resources.getQuantityString(R.plurals.items, transfer.names.size, transfer.names.size)
                val message = when (val state = transfer.state) {
                    is TransferState.Failed -> resources.getString(R.string.transfer_failed_named, name, state.message)
                    is TransferState.PartlyFailed ->
                        // One reason for all of them, such as a full drive, says more than how many.
                        state.failures.map { it.message }.distinct().singleOrNull()
                            ?.let { resources.getString(R.string.transfer_failed_named, state.failures.singleOrNull()?.path ?: name, it) }
                            ?: resources.getQuantityString(R.plurals.transfer_partly_failed, state.failures.size, state.failures.size)
                    else -> return@collect
                }
                val result = snackbar.showSnackbar(message, resources.getString(R.string.show), duration = SnackbarDuration.Long)
                if (result == SnackbarResult.ActionPerformed) show()
            } else if (transfer.kind == TransferKind.SAVE) {
                // The other kinds show in the list itself when they are done.
                val result = snackbar.showSnackbar(
                    resources.getString(R.string.saved_to_downloads),
                    resources.getString(R.string.open).takeIf { transfer.savedUri != null },
                    duration = SnackbarDuration.Long,
                )
                if (result == SnackbarResult.ActionPerformed && !context.openSaved(transfer)) {
                    snackbar.showSnackbar(resources.getString(R.string.no_app_to_open))
                }
            }
        }
    }
}

/** Asks once for the permission the progress notification needs. Transfers run without it too. */
@Composable
fun notificationRequest(): () -> Unit {
    val context = LocalContext.current
    var asked by rememberSaveable { mutableStateOf(false) }
    val request = rememberLauncherForActivityResult(RequestPermission()) {}
    return {
        if (!asked && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            asked = true
            request.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
    }
}
