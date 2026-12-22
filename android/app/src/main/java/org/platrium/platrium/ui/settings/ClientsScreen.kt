package org.platrium.platrium.ui.settings

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.outlined.Delete
import androidx.compose.material.icons.outlined.Devices
import androidx.compose.material.icons.outlined.Key
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.common.LoadingBox
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.common.formatDate
import org.platrium.platrium.ui.files.ConfirmDialog
import org.platrium.platrium.ui.navigation.LocalAppChrome
import uniffi.platrium_sdk.AuthKind
import uniffi.platrium_sdk.SignedInClient

/** Devices signed in to the account, or its app tokens, with a way to end each. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ClientsScreen(session: AccountSession, kind: AuthKind, onBack: () -> Unit) {
    val vm = appViewModel(key = "clients-${session.key}-$kind") { container ->
        ClientsViewModel(
            kind,
            list = { session.sdk.auth().listClients() },
            revokeClient = { session.sdk.auth().revokeClient(it) },
            onSignedOut = { container.accounts.signedOut(session.account.id) },
        )
    }
    val state by vm.state.collectAsStateWithLifecycle()
    val tokens = kind == AuthKind.APP
    val icon = if (tokens) Icons.Outlined.Key else Icons.Outlined.Devices
    val browser = LocalUriHandler.current
    var revoking by remember { mutableStateOf<SignedInClient?>(null) }

    Scaffold(
        snackbarHost = { SnackbarHost(LocalAppChrome.current.snackbar) },
        topBar = {
            TopAppBar(
                title = { Text(stringResource(if (tokens) R.string.settings_tokens else R.string.settings_devices)) },
                navigationIcon = {
                    IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Outlined.ArrowBack, stringResource(R.string.back)) }
                },
            )
        },
    ) { padding ->
        PullToRefreshBox(state.refreshing, vm::refresh, Modifier.padding(padding).fillMaxSize()) {
            when {
                state.loading -> LoadingBox()
                state.clients.isEmpty() && state.error != null ->
                    EmptyState(icon, state.error.orEmpty(), actionLabel = stringResource(R.string.retry), onAction = vm::refresh)
                state.clients.isEmpty() && !tokens -> EmptyState(icon, stringResource(R.string.settings_devices_empty))
                else -> LazyColumn(Modifier.fillMaxSize()) {
                    state.error?.let { item { Text(it, Modifier.padding(16.dp), color = MaterialTheme.colorScheme.error) } }
                    if (state.clients.isEmpty()) {
                        item { Text(stringResource(R.string.settings_tokens_empty), Modifier.padding(16.dp)) }
                    }
                    items(state.clients, key = { it.id }) { client ->
                        ClientRow(client, busy = state.revoking == client.id, enabled = state.revoking == null) { revoking = client }
                    }
                    if (tokens) {
                        item {
                            TextButton(onClick = { browser.openUri("${session.server.url}/settings/devices") }, Modifier.padding(8.dp)) {
                                Text(stringResource(R.string.settings_tokens_manage))
                            }
                        }
                    }
                }
            }
        }
    }

    revoking?.let { client ->
        ConfirmDialog(
            title = stringResource(R.string.client_revoke_title, client.name),
            body = stringResource(if (client.current) R.string.client_revoke_this_body else R.string.client_revoke_body),
            confirmLabel = stringResource(R.string.client_revoke),
            onConfirm = { revoking = null; vm.revoke(client) },
            onDismiss = { revoking = null },
        )
    }
}

@Composable
private fun ClientRow(client: SignedInClient, busy: Boolean, enabled: Boolean, onRevoke: () -> Unit) {
    val used = stringResource(R.string.client_last_used, formatDate(client.lastUsedAt.toString()))
    val expires = client.expiresAt?.let { stringResource(R.string.client_expires, formatDate(it.toString())) }
    ListItem(
        headlineContent = {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Text(client.name, Modifier.weight(1f, fill = false), maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (client.current) {
                    Text(
                        stringResource(R.string.settings_device),
                        style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.primary,
                    )
                }
            }
        },
        supportingContent = {
            Text(listOfNotNull(client.platform?.let(::platformName), client.appVersion, used, expires).joinToString(" · "))
        },
        trailingContent = {
            if (busy) CircularProgressIndicator(Modifier.size(24.dp), strokeWidth = 2.dp)
            else IconButton(onClick = onRevoke, enabled = enabled) {
                Icon(
                    Icons.Outlined.Delete, stringResource(R.string.client_revoke_name, client.name),
                    tint = if (enabled) MaterialTheme.colorScheme.error else LocalContentColor.current,
                )
            }
        },
    )
}
