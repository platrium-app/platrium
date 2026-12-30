package org.platrium.platrium.ui.preview

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.FileKind
import org.platrium.platrium.ui.common.TagBadge
import org.platrium.platrium.ui.common.icon
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.files.ItemAction
import org.platrium.platrium.ui.files.ItemActionsSheet
import org.platrium.platrium.ui.files.actionsFor
import org.platrium.platrium.ui.navigation.LocalAppChrome

/** Looks into one file without leaving the app. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PreviewScreen(session: AccountSession, itemId: String, onBack: () -> Unit) {
    val vm = appViewModel(key = "preview-${session.key}-$itemId") {
        PreviewViewModel(session.files, session.transfers, it.copies, session.account.id, itemId)
    }
    val state by vm.state.collectAsStateWithLifecycle()
    val kept by rememberContainer().kept.kept.collectAsStateWithLifecycle()
    val chrome = LocalAppChrome.current
    var menuOpen by remember { mutableStateOf(false) }
    val item = state.item

    Scaffold(
        snackbarHost = { SnackbarHost(LocalAppChrome.current.snackbar) },
        topBar = {
            TopAppBar(
                title = {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        Text(item?.name.orEmpty(), Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.MiddleEllipsis)
                        item?.confidentiality?.let { TagBadge(it) }
                    }
                },
                navigationIcon = {
                    IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.back)) }
                },
                actions = {
                    if (item != null) {
                        IconButton(onClick = { menuOpen = true }) { Icon(Icons.Outlined.MoreVert, stringResource(R.string.more_options)) }
                    }
                },
            )
        },
    ) { padding ->
        Box(Modifier.padding(padding).fillMaxSize()) {
            val content = state.content
            when {
                state.error != null -> EmptyState(
                    item?.icon ?: FileKind.OTHER.icon, state.error.orEmpty(),
                    actionLabel = stringResource(R.string.retry), onAction = vm::load,
                )
                item == null || content == null -> Loading(state.progress)
                else -> Content(item, state.kind, content, onOpenElsewhere = { chrome.act(ItemAction.OPEN_WITH, listOf(item)) })
            }
        }
    }

    if (menuOpen && item != null) {
        val keptIds = kept[session.account.id].orEmpty().map { it.itemId }.toSet()
        // What would take the file away, or change it, belongs in the list it is in.
        val here = actionsFor(listOf(item), keptIds, canMove = false, hasTags = false) - setOf(ItemAction.OPEN, ItemAction.RENAME, ItemAction.VERSIONS, ItemAction.DELETE)
        ItemActionsSheet(listOf(item), here, onAction = { menuOpen = false; chrome.act(it, listOf(item)) }, onDismiss = { menuOpen = false })
    }
}

@Composable
private fun Loading(progress: Float?) {
    Column(Modifier.fillMaxSize(), Arrangement.Center, Alignment.CenterHorizontally) {
        if (progress == null) CircularProgressIndicator()
        else LinearProgressIndicator({ progress }, Modifier.widthIn(max = 280.dp).padding(horizontal = 32.dp))
    }
}

@Composable
private fun Content(item: DriveItem, kind: PreviewKind?, content: PreviewContent, onOpenElsewhere: () -> Unit) {
    var broken by remember(content) { mutableStateOf(false) }
    if (broken || kind == null) {
        EmptyState(
            item.icon, stringResource(R.string.cannot_preview),
            actionLabel = stringResource(R.string.open_with), onAction = onOpenElsewhere,
        )
        return
    }
    val onBroken = { broken = true }
    when (content) {
        is PreviewContent.Stream -> MediaPreview(content, onBroken)
        is PreviewContent.Local -> when (kind) {
            PreviewKind.IMAGE -> ImagePreview(content.file, item.name, onBroken)
            PreviewKind.PDF -> PdfPreview(content.file, onBroken)
            PreviewKind.TEXT -> TextPreview(content.file, onBroken)
            PreviewKind.MEDIA -> MediaPreview(content, onBroken)
        }
    }
}
