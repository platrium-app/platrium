package org.platrium.platrium.data.files

import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Says that this app changed files, whichever screen or transfer did it. Lists that are
 * open, or are opened again later, compare [version] with the one they were read at.
 */
class FileChanges {
    private val _version = MutableStateFlow(0L)
    val version: StateFlow<Long> = _version.asStateFlow()

    private val _accounts = MutableSharedFlow<String>(extraBufferCapacity = 64)

    /** The account whose files changed, once for each change. */
    val accounts: SharedFlow<String> = _accounts.asSharedFlow()

    fun changed(accountId: String) {
        _version.update { it + 1 }
        _accounts.tryEmit(accountId)
    }
}
