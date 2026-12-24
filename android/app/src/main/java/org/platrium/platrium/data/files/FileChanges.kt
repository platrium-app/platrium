package org.platrium.platrium.data.files

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Says that files changed. If this app did it, whichever screen or transfer, lists that are
 * open, or are opened again later, compare [version] with the one they were read at. What
 * the server tells comes through [remote], for the lists that show it.
 */
class FileChanges {
    private val _version = MutableStateFlow(0L)
    val version: StateFlow<Long> = _version.asStateFlow()

    private val _accounts = MutableSharedFlow<String>(extraBufferCapacity = 64)

    /** The account whose files changed, once for each change. */
    val accounts: SharedFlow<String> = _accounts.asSharedFlow()

    private val _remote = MutableSharedFlow<Pair<String, DriveChanges>>(extraBufferCapacity = 64)

    /** What changed on the server, with the account that heard of it. */
    val remote: SharedFlow<Pair<String, DriveChanges>> = _remote.asSharedFlow()

    /** The server told of changes, which may also be this app's own. */
    fun heard(accountId: String, changes: DriveChanges) {
        _remote.tryEmit(accountId to changes)
        _accounts.tryEmit(accountId)
    }

    fun changed(accountId: String) {
        _version.update { it + 1 }
        _accounts.tryEmit(accountId)
    }
}
