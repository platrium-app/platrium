package org.platrium.platrium.ui.files

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.DownloadForOffline
import androidx.compose.material.icons.outlined.RemoveCircleOutline
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.formatBytes
import org.platrium.platrium.ui.common.iconFor
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.navigation.AppBarActions
import org.platrium.platrium.ui.navigation.LocalAppChrome

/** The files kept on this device. This needs no connection. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun KeptFilesScreen(session: AccountSession, onBack: () -> Unit) {
    val kept by rememberContainer().kept.kept.collectAsStateWithLifecycle()
    val files = kept[session.account.id].orEmpty()
    val chrome = LocalAppChrome.current
    Scaffold(
        snackbarHost = { SnackbarHost(LocalAppChrome.current.snackbar) },
        topBar = {
            TopAppBar(
                title = { Text(stringResource(R.string.on_this_device)) },
                navigationIcon = {
                    IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.back)) }
                },
                actions = { AppBarActions() },
            )
        },
    ) { padding ->
        if (files.isEmpty()) {
            EmptyState(Icons.Outlined.DownloadForOffline, stringResource(R.string.on_this_device_empty), Modifier.padding(padding))
            return@Scaffold
        }
        LazyColumn(Modifier.padding(padding).fillMaxSize()) {
            items(files, key = { it.itemId }) { file ->
                val item = file.asItem()
                ListItem(
                    modifier = Modifier.animateItem().clickable { chrome.act(ItemAction.OPEN, listOf(item)) },
                    leadingContent = { Icon(iconFor(false, item.mimeType), null, tint = MaterialTheme.colorScheme.primary) },
                    headlineContent = { Text(item.name, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                    supportingContent = { Text(formatBytes(item.size ?: 0)) },
                    trailingContent = {
                        IconButton(onClick = { chrome.act(ItemAction.REMOVE_KEPT, listOf(item)) }) {
                            Icon(Icons.Outlined.RemoveCircleOutline, stringResource(R.string.keep_remove))
                        }
                    },
                )
            }
        }
    }
}
