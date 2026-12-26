package org.platrium.platrium.ui.home

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.filter
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.platrium.platrium.data.files.Drive
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.unlessCancelled
import org.platrium.platrium.data.userMessage

data class HomeState(
    val userName: String = "",
    val organization: String = "",
    /** What the user opened or edited last. */
    val recent: List<DriveItem> = emptyList(),
    val drives: List<Drive> = emptyList(),
    val canCreateSharedDrive: Boolean = false,
    val loading: Boolean = true,
    val refreshing: Boolean = false,
    val creating: Boolean = false,
    val error: String? = null,
    /** The server can't be reached, so this is what there was the last time. */
    val offline: Boolean = false,
    /** A drive that was just created, to open. */
    val created: String? = null,
)

/** The recent files and the drives. */
class HomeViewModel(
    private val files: FilesRepository,
    private val accountId: String,
    private val changes: FileChanges,
) : ViewModel() {
    private val _state = MutableStateFlow(HomeState())
    val state: StateFlow<HomeState> = _state.asStateFlow()

    private var loading: Job? = null

    init {
        viewModelScope.launch {
            // Another name, or another drive.
            changes.remote.collect { (account, heard) ->
                val shown = _state.value.run { drives.map { it.id } + recent.map { it.id } }
                if (account == accountId && loading != null && heard.touch(shown)) load()
            }
        }
        viewModelScope.launch {
            // Any change can be one of how full a drive is. A big upload is many changes.
            changes.accounts.filter { it == accountId }.collectLatest {
                delay(1.seconds)
                if (!_state.value.loading) unlessCancelled {
                    val drives = files.drives(saved = false).drives
                    _state.update { it.copy(drives = drives) }
                }
            }
        }
    }

    fun refresh() {
        _state.update { it.copy(refreshing = !it.loading) }
        load()
    }

    fun retry() {
        _state.update { it.copy(loading = true, error = null) }
        load()
    }

    /** Called each time the screen appears, since looking at a file changes the recent ones. */
    fun load() {
        loading?.cancel()
        loading = viewModelScope.launch {
            // Show the last lists while the new ones are on their way.
            if (_state.value.loading) unlessCancelled { read(saved = true) }
            try {
                read(saved = false)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update {
                    it.copy(loading = false, refreshing = false, error = userMessage(e), offline = (e as? GraphQLException)?.isNetwork == true)
                }
            }
        }
    }

    private suspend fun read(saved: Boolean) = coroutineScope {
        val recent = async { files.recentFiles(RECENT, saved) }
        val list = files.drives(saved)
        val opened = recent.await()
        _state.update {
            it.copy(
                userName = list.userName, organization = list.organization, recent = opened, drives = list.drives, canCreateSharedDrive = list.canCreateSharedDrive,
                loading = false, refreshing = false, error = null, offline = false,
            )
        }
    }

    fun createSharedDrive(name: String) {
        if (_state.value.creating) return
        _state.update { it.copy(creating = true, error = null) }
        viewModelScope.launch {
            try {
                val id = files.createSharedDrive(name)
                changes.changed(accountId)
                _state.update { it.copy(creating = false, created = id) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update { it.copy(creating = false, error = userMessage(e)) }
            }
        }
    }

    fun createdOpened() = _state.update { it.copy(created = null) }

    private companion object {
        /** How many recent files to show. */
        const val RECENT = 10
    }
}
