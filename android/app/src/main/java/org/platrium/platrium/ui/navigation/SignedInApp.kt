package org.platrium.platrium.ui.navigation

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Icon
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.adaptive.navigationsuite.NavigationSuiteScaffold
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.navigation.NavGraph.Companion.findStartDestination
import androidx.navigation.NavHostController
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import androidx.navigation.navArgument
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.platform.LocalContext
import androidx.navigation.NavBackStackEntry
import kotlinx.coroutines.launch
import org.platrium.platrium.R
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.ui.common.LocalThumbnails
import org.platrium.platrium.ui.common.appViewModel
import org.platrium.platrium.ui.files.ItemListScreen
import org.platrium.platrium.ui.files.KeptFilesScreen
import org.platrium.platrium.ui.files.OperationsViewModel
import org.platrium.platrium.ui.files.itemActionHost
import org.platrium.platrium.ui.home.HomeScreen
import org.platrium.platrium.ui.preview.PreviewScreen
import org.platrium.platrium.ui.search.SearchOrigin
import org.platrium.platrium.ui.search.SearchScreen
import org.platrium.platrium.ui.settings.ClientsScreen
import org.platrium.platrium.ui.settings.SettingsScreen
import org.platrium.platrium.ui.transfers.TransferNotices
import org.platrium.platrium.ui.transfers.TransfersSheet
import org.platrium.platrium.ui.transfers.notificationRequest
import org.platrium.platrium.ui.transfers.openSaved
import org.platrium.platrium.ui.trash.TrashScreen
import uniffi.platrium_sdk.AuthKind

/** The app once an account is selected and signed in: bottom/side navigation over home, files and settings. */
@Composable
fun SignedInApp(session: AccountSession, openAccounts: () -> Unit) {
    val container = rememberContainer()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val noApp = stringResource(R.string.no_app_to_open)
    val nav = rememberNavController()
    val snackbar = remember { SnackbarHostState() }

    val transfers by container.transfers.transfers.collectAsStateWithLifecycle()
    var showTransfers by rememberSaveable { mutableStateOf(false) }
    val operations = appViewModel(key = "operations-${session.key}") {
        OperationsViewModel(session.files, session.account.id, it.changes, it.kept)
    }
    val askForNotifications = notificationRequest()

    val act = itemActionHost(
        session, operations, snackbar, askForNotifications,
        onOpenFolder = { nav.navigate(Routes.folder(it)) },
        onPreview = { nav.navigate(Routes.preview(it.id)) { launchSingleTop = true } },
    )
    TransferNotices(snackbar, onShowTransfers = { showTransfers = true })

    val chrome = AppChrome(
        avatarName = session.account.avatarName,
        transfers = transfers,
        snackbar = snackbar,
        openAccounts = openAccounts,
        openTransfers = { showTransfers = true },
        openSearch = {
            if (it == null) nav.navigateTopLevel(TopLevel.Search) else nav.navigate(Routes.search(it)) { launchSingleTop = true }
        },
        act = act,
        hasTags = operations.tags.isNotEmpty(),
        createFolder = operations::createFolder,
        askForNotifications = askForNotifications,
    )

    val backStack by nav.currentBackStackEntryAsState()
    val currentRoute = backStack?.destination?.route
    // The one that everything since was opened from.
    var topLevel by rememberSaveable { mutableStateOf(TopLevel.Home) }
    LaunchedEffect(backStack?.id) {
        val isFolderSearch = backStack?.arguments?.getString("folder") != null
        TopLevel.entries.firstOrNull { it.route == currentRoute?.substringBefore('?') && !isFolderSearch }?.let { topLevel = it }
    }
    // On every page that is opened, for its menus.
    LaunchedEffect(backStack?.id) { operations.refreshTags() }

    CompositionLocalProvider(LocalAppChrome provides chrome, LocalThumbnails provides session.thumbnails) {
        NavigationSuiteScaffold(
            navigationSuiteItems = {
                TopLevel.entries.forEach { dest ->
                    val selected = dest == topLevel
                    item(
                        selected = selected,
                        onClick = {
                            // Once more goes back to its start.
                            if (selected) nav.popBackStack(dest.route, inclusive = false) else nav.navigateTopLevel(dest)
                        },
                        icon = { Icon(if (selected) dest.selectedIcon else dest.icon, contentDescription = null) },
                        label = { Text(stringResource(dest.label)) },
                    )
                }
            },
        ) {
            Box(Modifier.fillMaxSize()) {
                val back: () -> Unit = { nav.popBackStack() }
                val openFolder: (String) -> Unit = { nav.navigate(Routes.folder(it)) }
                val openPlace: (Place) -> Unit = { nav.navigate(it.route) }
                NavHost(nav, startDestination = Routes.HOME, modifier = Modifier.fillMaxSize()) {
                    composable(Routes.HOME) { HomeScreen(session, openFolder, openPlace) }
                    composable(Routes.SEARCH, listOf("folder", "top").map { navArgument(it) { nullable = true } }) { entry ->
                        val folder = entry.arguments?.getString("folder")
                        val origin = folder?.let { SearchOrigin(it, entry.arguments?.getString("top") ?: it) }
                        SearchScreen(session, origin, openFolder, openPlace, back)
                    }
                    composable(Routes.RECENT) { ItemListScreen(session, ItemSource.Recent, openFolder, back) }
                    composable(Routes.SHARED) { ItemListScreen(session, ItemSource.SharedWithMe, openFolder, back) }
                    composable(Routes.FOLDER) { ItemListScreen(session, ItemSource.Folder(it.itemId), openFolder, back) }
                    composable(Routes.PREVIEW) { PreviewScreen(session, it.itemId, back) }
                    composable(Routes.TRASH) { TrashScreen(session, back) }
                    composable(Routes.KEPT) { KeptFilesScreen(session, back) }
                    composable(Routes.SETTINGS) {
                        SettingsScreen(
                            session, container.device, onSwitchAccount = openAccounts,
                            onOpenDevices = { nav.navigate(Routes.DEVICES) }, onOpenTokens = { nav.navigate(Routes.TOKENS) },
                        )
                    }
                    composable(Routes.DEVICES) { ClientsScreen(session, AuthKind.DEVICE, back) }
                    composable(Routes.TOKENS) { ClientsScreen(session, AuthKind.APP, back) }
                }
            }
        }

        if (showTransfers) {
            TransfersSheet(
                transfers, container.transfers,
                onOpen = {
                    if (!context.openSaved(it)) scope.launch { snackbar.showSnackbar(noApp) }
                },
                onClose = { showTransfers = false },
            )
        }
    }
}

private val NavBackStackEntry.itemId: String get() = arguments?.getString("id").orEmpty()

private fun NavHostController.navigateTopLevel(to: TopLevel) {
    navigate(to.route) {
        popUpTo(graph.findStartDestination().id) { saveState = true }
        launchSingleTop = true
        restoreState = true
    }
}
