package org.platrium.platrium.ui.home

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Home
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.ui.common.EmptyState
import org.platrium.platrium.ui.navigation.AppBarActions
import org.platrium.platrium.ui.navigation.LocalAppChrome

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun HomeScreen(session: AccountSession) {
    Scaffold(
        snackbarHost = { SnackbarHost(LocalAppChrome.current.snackbar) },
        topBar = { TopAppBar(title = { Text(stringResource(R.string.nav_home)) }, actions = { AppBarActions() }) },
    ) { padding ->
        Box(Modifier.padding(padding).fillMaxSize()) {
            EmptyState(
                Icons.Outlined.Home, stringResource(R.string.nav_home),
                body = stringResource(R.string.home_body, session.account.email, session.server.name),
            )
        }
    }
}
