package org.platrium.platrium.ui.files

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.core.content.FileProvider
import java.io.File
import java.util.UUID
import kotlinx.coroutines.CancellationException
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.core.transfer.DownloadsTarget
import org.platrium.platrium.core.transfer.mimeTypeFor
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.userMessage
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.preview.PreviewKind
import org.platrium.platrium.ui.share.ShareSheet

/** Something asked of the user before an action can go on. */
sealed interface Prompt {
    data class Share(val item: DriveItem) : Prompt
    data class Info(val item: DriveItem) : Prompt
    data class Versions(val file: DriveItem) : Prompt
    data class Rename(val item: DriveItem) : Prompt
    data class Color(val folders: List<DriveItem>) : Prompt
    data class Confidentiality(val item: DriveItem) : Prompt
    data class Delete(val items: List<DriveItem>) : Prompt
    data class Place(val items: List<DriveItem>, val purpose: PickerPurpose, val id: String = UUID.randomUUID().toString()) : Prompt
    data class HandOver(val item: DriveItem, val send: Boolean) : Prompt
}

/**
 * Does what a list or preview asks for, with the dialogs that takes. One of these serves
 * the whole signed-in app; the function it returns takes the action and its items.
 */
@Composable
fun itemActionHost(
    session: AccountSession,
    operations: OperationsViewModel,
    snackbar: SnackbarHostState,
    askForNotifications: () -> Unit,
    onOpenFolder: (String) -> Unit,
    onPreview: (DriveItem) -> Unit,
): (ItemAction, List<DriveItem>) -> Unit {
    val container = rememberContainer()
    val context = LocalContext.current
    val resources = LocalResources.current
    var prompt by operations::prompt

    LaunchedEffect(operations) {
        operations.notices.collect { notice ->
            snackbar.showSnackbar(
                when (notice) {
                    is Notice.Success -> resources.getString(notice.text)
                    is Notice.Failure -> notice.message
                },
            )
        }
    }

    when (val p = prompt) {
        is Prompt.Share -> ShareSheet(session, p.item, onDismiss = {
            prompt = null
            // What the user may do themselves can have changed.
            container.changes.changed(session.account.id)
        })
        is Prompt.Info -> InfoSheet(session, p.item, onDismiss = { prompt = null })
        is Prompt.Versions -> VersionsSheet(session, p.file, onDismiss = { prompt = null })
        is Prompt.Rename -> NameDialog(
            title = stringResource(R.string.rename), initial = p.item.name, confirmLabel = stringResource(R.string.rename),
            onConfirm = { operations.rename(p.item, it); prompt = null }, onDismiss = { prompt = null },
        )
        is Prompt.Color -> FolderColorSheet(
            p.folders, onChoose = { operations.setColor(p.folders, it); prompt = null }, onDismiss = { prompt = null },
        )
        is Prompt.Confidentiality -> ConfidentialityDialog(
            p.item, operations.tags, onConfirm = { operations.setConfidentiality(p.item, it); prompt = null }, onDismiss = { prompt = null },
        )
        is Prompt.Delete -> {
            val only = p.items.singleOrNull()
            ConfirmDialog(
                title = only?.let { stringResource(R.string.delete_title, it.name) }
                    ?: pluralStringResource(R.plurals.delete_title_many, p.items.size, p.items.size),
                body = stringResource(if (only != null) R.string.delete_body else R.string.delete_body_many),
                confirmLabel = stringResource(R.string.delete),
                onConfirm = { operations.moveToTrash(p.items); prompt = null },
                onDismiss = { prompt = null },
            )
        }
        is Prompt.Place -> FolderPicker(
            session, p.purpose, p.items,
            // Where a shared or recent item really lives may be out of the user's reach.
            startId = p.items.first().takeIf { it.sharedRole == null && it.activity == null }?.parentId,
            requestId = p.id,
            onChoose = { folderId ->
                if (p.purpose == PickerPurpose.MOVE) operations.move(p.items, folderId) else operations.copy(p.items, folderId)
                prompt = null
            },
            onDismiss = { prompt = null },
        )
        is Prompt.HandOver -> HandOverDialog(session, p.item, p.send, snackbar, onDone = { prompt = null })
        null -> Unit
    }

    return act@{ action, items ->
        val first = items.firstOrNull() ?: return@act
        if ((action == ItemAction.OPEN || action == ItemAction.OPEN_WITH) && !first.isFolder) operations.noteOpened(first)
        when (action) {
            ItemAction.OPEN -> when {
                first.isFolder -> onOpenFolder(first.id)
                PreviewKind.of(first.name, first.mimeType) != null -> onPreview(first)
                else -> prompt = Prompt.HandOver(first, send = false)
            }
            ItemAction.OPEN_WITH -> prompt = Prompt.HandOver(first, send = false)
            ItemAction.SEND -> prompt = Prompt.HandOver(first, send = true)
            ItemAction.SHARE -> prompt = Prompt.Share(first)
            ItemAction.INFO -> prompt = Prompt.Info(first)
            ItemAction.VERSIONS -> prompt = Prompt.Versions(first)
            ItemAction.RENAME -> prompt = Prompt.Rename(first)
            ItemAction.COLOR -> prompt = Prompt.Color(items)
            ItemAction.CONFIDENTIALITY -> operations.askConfidentiality(first)
            ItemAction.KEEP -> {
                askForNotifications()
                container.transfers.keep(session.transferContext, items, container.kept)
            }
            ItemAction.REMOVE_KEPT -> operations.removeKept(items)
            ItemAction.DOWNLOAD -> {
                askForNotifications()
                container.transfers.save(session.transferContext, items, DownloadsTarget(context.applicationContext))
            }
            ItemAction.MOVE -> prompt = Prompt.Place(items, PickerPurpose.MOVE)
            ItemAction.COPY -> prompt = Prompt.Place(items, PickerPurpose.COPY)
            ItemAction.DELETE -> prompt = Prompt.Delete(items)
        }
    }
}

/** Fetches a file and gives it to another app. */
@Composable
private fun HandOverDialog(session: AccountSession, item: DriveItem, send: Boolean, snackbar: SnackbarHostState, onDone: () -> Unit) {
    val container = rememberContainer()
    val context = LocalContext.current
    var fraction by remember { mutableStateOf<Float?>(null) }
    val noApp = stringResource(R.string.no_app_to_open)
    var failure by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(item, send) {
        try {
            val file = container.copies.get(session.account.id, item, session.transfers) { done, total ->
                if (total > 0) fraction = done.toFloat() / total
            }
            context.handOver(file, item.mimeType ?: mimeTypeFor(item.name), send)
            onDone()
        } catch (e: CancellationException) {
            throw e
        } catch (_: ActivityNotFoundException) {
            failure = noApp
        } catch (e: Exception) {
            failure = userMessage(e)
        }
    }
    val message = failure
    if (message != null) {
        LaunchedEffect(message) {
            snackbar.showSnackbar(message)
            onDone()
        }
        return
    }
    AlertDialog(
        onDismissRequest = onDone,
        title = { Text(stringResource(R.string.opening)) },
        text = {
            val known = fraction
            if (known != null) LinearProgressIndicator({ known }, Modifier.fillMaxWidth())
            else LinearProgressIndicator(Modifier.fillMaxWidth())
        },
        confirmButton = { TextButton(onClick = onDone) { Text(stringResource(R.string.cancel)) } },
    )
}

private fun Context.handOver(file: File, mimeType: String, send: Boolean) {
    val uri = FileProvider.getUriForFile(this, "$packageName.files", file)
    val intent = if (send) {
        val sending = Intent(Intent.ACTION_SEND).setType(mimeType).putExtra(Intent.EXTRA_STREAM, uri)
        // The chooser shows a preview, and passes the permission on, from the clip data.
        sending.clipData = android.content.ClipData.newRawUri(file.name, uri)
        Intent.createChooser(sending.addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION), getString(R.string.send_via))
    } else {
        Intent(Intent.ACTION_VIEW).setDataAndType(uri, mimeType).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
    if (this !is Activity) intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    startActivity(intent)
}
