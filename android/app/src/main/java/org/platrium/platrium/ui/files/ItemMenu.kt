package org.platrium.platrium.ui.files

import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.ui.common.rememberContainer
import org.platrium.platrium.ui.navigation.LocalAppChrome

/** For a list where nothing is selected: a tap opens, and a long press shows what can be done. */
@Composable
fun itemMenuGestures(accountId: String): ItemGestures {
    val chrome = LocalAppChrome.current
    val kept by rememberContainer().kept.kept.collectAsStateWithLifecycle()
    val keptIds = remember(kept, accountId) { kept[accountId].orEmpty().map { it.itemId }.toSet() }
    var menuFor by remember { mutableStateOf<DriveItem?>(null) }

    menuFor?.let { item ->
        val on = listOf(item)
        ItemActionsSheet(
            on, actionsFor(on, keptIds, canMove = false, hasTags = chrome.hasTags),
            onAction = { menuFor = null; chrome.act(it, on) }, onDismiss = { menuFor = null },
        )
    }
    return ItemGestures(
        selectedIds = emptySet(), keptIds = keptIds,
        onOpen = { chrome.act(if (it.canOpen) ItemAction.OPEN else ItemAction.INFO, listOf(it)) },
        onToggle = { menuFor = it },
        onMore = { menuFor = it },
        canSelect = false,
    )
}
