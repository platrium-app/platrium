package org.platrium.platrium.ui.accounts

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Add
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.MoreVert
import androidx.compose.material.icons.outlined.PersonRemove
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ListItem
import androidx.compose.material3.ListItemDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import org.platrium.platrium.R
import org.platrium.platrium.core.account.Account
import org.platrium.platrium.core.account.AccountStatus
import org.platrium.platrium.core.account.Selection
import org.platrium.platrium.core.account.Server
import org.platrium.platrium.core.account.title
import org.platrium.platrium.ui.common.Avatar
import org.platrium.platrium.ui.files.ConfirmDialog

/** Switch between accounts, grouped by server, or add an account or a server. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AccountSwitcherSheet(
    servers: List<Server>,
    accounts: List<Account>,
    selection: Selection?,
    onSelect: (Account) -> Unit,
    onRemove: (Account) -> Unit,
    onAddAccount: (Server) -> Unit,
    onAddServer: () -> Unit,
    onDismiss: () -> Unit,
) {
    var removing by remember { mutableStateOf<Account?>(null) }

    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState()) {
        LazyColumn(Modifier.navigationBarsPadding()) {
            item {
                Text(
                    stringResource(R.string.accounts),
                    style = MaterialTheme.typography.titleLarge,
                    modifier = Modifier.padding(horizontal = 24.dp, vertical = 8.dp),
                )
            }
            servers.forEach { server ->
                item(key = "server-${server.id}") {
                    Column(Modifier.padding(start = 24.dp, end = 24.dp, top = 16.dp, bottom = 4.dp)) {
                        Text(server.title(accounts), style = MaterialTheme.typography.labelLarge, color = MaterialTheme.colorScheme.primary)
                        Text(server.url, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
                items(accounts.filter { it.serverId == server.id }, key = { it.id }) { account ->
                    val active = selection?.account?.id == account.id
                    ListItem(
                        colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                        modifier = Modifier.clickable { onSelect(account) },
                        leadingContent = { Avatar(account.avatarName, size = 40.dp) },
                        headlineContent = { Text(account.email) },
                        supportingContent = {
                            if (account.status == AccountStatus.NEEDS_REAUTH) Text(stringResource(R.string.sign_in_again))
                        },
                        trailingContent = {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                if (active) Icon(Icons.Outlined.Check, contentDescription = stringResource(R.string.account_active))
                                AccountMenu(account, onRemove = { removing = account })
                            }
                        },
                    )
                }
                item(key = "add-${server.id}") {
                    ListItem(
                        colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                        modifier = Modifier.clickable { onAddAccount(server) },
                        leadingContent = { Icon(Icons.Outlined.Add, contentDescription = null) },
                        headlineContent = { Text(stringResource(R.string.add_account)) },
                    )
                }
            }
            item { HorizontalDivider(Modifier.padding(vertical = 8.dp)) }
            item {
                ListItem(
                    colors = ListItemDefaults.colors(containerColor = Color.Transparent),
                    modifier = Modifier.clickable(onClick = onAddServer),
                    leadingContent = { Icon(Icons.Outlined.Dns, contentDescription = null) },
                    headlineContent = { Text(stringResource(R.string.add_server)) },
                )
            }
        }
    }

    removing?.let { account ->
        ConfirmDialog(
            title = stringResource(R.string.remove_account_title, account.email),
            body = stringResource(R.string.remove_account_body),
            confirmLabel = stringResource(R.string.remove_account),
            onConfirm = { removing = null; onRemove(account) },
            onDismiss = { removing = null },
        )
    }
}

@Composable
private fun AccountMenu(account: Account, onRemove: () -> Unit) {
    var open by remember { mutableStateOf(false) }
    IconButton(onClick = { open = true }) {
        Icon(Icons.Outlined.MoreVert, stringResource(R.string.account_options, account.email))
        DropdownMenu(open, { open = false }) {
            DropdownMenuItem(
                text = { Text(stringResource(R.string.remove_account)) },
                leadingIcon = { Icon(Icons.Outlined.PersonRemove, null) },
                onClick = { open = false; onRemove() },
            )
        }
    }
}
