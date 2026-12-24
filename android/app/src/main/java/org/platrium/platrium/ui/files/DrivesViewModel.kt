package org.platrium.platrium.ui.files

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.platrium.platrium.data.files.Drive
import org.platrium.platrium.data.files.DriveList
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.unlessCancelled
import org.platrium.platrium.data.userMessage

data class DrivesState(
    val drives: List<Drive> = emptyList(),
    val canCreateSharedDrive: Boolean = false,
    val loading: Boolean = true,
    val refreshing: Boolean = false,
    val creating: Boolean = false,
    val error: String? = null,
    /** The server can't be reached, so these are the drives of the last time. */
    val offline: Boolean = false,
    /** A drive that was just created, to open. */
    val created: String? = null,
)

class DrivesViewModel(
    private val files: FilesRepository,
    private val accountId: String,
    private val changes: FileChanges,
) : ViewModel() {
    private val _state = MutableStateFlow(DrivesState())
    val state: StateFlow<DrivesState> = _state.asStateFlow()

    private var loading: Job? = null
    private var loadedAt = -1L

    init {
        viewModelScope.launch {
            // Another name, or another drive.
            changes.remote.collect { (account, heard) ->
                if (account == accountId && loading != null && heard.touch(_state.value.drives.map { it.id })) load()
            }
        }
    }

    fun refreshIfStale(version: Long) {
        if (version != loadedAt) load()
    }

    fun refresh() {
        _state.update { it.copy(refreshing = !it.loading) }
        load()
    }

    fun retry() {
        _state.update { it.copy(loading = true, error = null) }
        load()
    }

    private fun load() {
        loadedAt = changes.version.value
        loading?.cancel()
        loading = viewModelScope.launch {
            // Show the last drives while the new ones are on their way.
            if (_state.value.loading) unlessCancelled { show(files.drives(saved = true)) }
            try {
                show(files.drives())
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                loadedAt = -1
                _state.update {
                    it.copy(loading = false, refreshing = false, error = userMessage(e), offline = (e as? GraphQLException)?.isNetwork == true)
                }
            }
        }
    }

    private fun show(list: DriveList) = _state.update {
        it.copy(
            drives = list.drives, canCreateSharedDrive = list.canCreateSharedDrive,
            loading = false, refreshing = false, error = null, offline = false,
        )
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
}
