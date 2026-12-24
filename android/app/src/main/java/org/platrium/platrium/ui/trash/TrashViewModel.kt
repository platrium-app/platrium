package org.platrium.platrium.ui.trash

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.platrium.platrium.R
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.Drive
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.TrashedItem
import org.platrium.platrium.data.userMessage
import org.platrium.platrium.ui.files.Notice

data class TrashState(
    val drives: List<Drive> = emptyList(),
    /** Each drive has a trash of its own. */
    val driveId: String? = null,
    val items: List<TrashedItem> = emptyList(),
    val loading: Boolean = true,
    val refreshing: Boolean = false,
    /** Something is being restored or deleted. */
    val busy: Boolean = false,
    val error: String? = null,
    val selectedIds: Set<String> = emptySet(),
) {
    val selected: List<TrashedItem> get() = items.filter { it.id in selectedIds }
}

fun List<TrashedItem>.canRestore() = isNotEmpty() && all { it.item.can(Capability.TRASH) }
fun List<TrashedItem>.canDeleteForever() = isNotEmpty() && all { it.item.can(Capability.DELETE) }

class TrashViewModel(
    private val files: FilesRepository,
    private val accountId: String,
    private val changes: FileChanges,
) : ViewModel() {
    private val _state = MutableStateFlow(TrashState())
    val state: StateFlow<TrashState> = _state.asStateFlow()

    private val _notices = Channel<Notice>(Channel.UNLIMITED)
    val notices: Flow<Notice> = _notices.receiveAsFlow()

    private var loading: Job? = null
    private var loadedAt = -1L

    init {
        viewModelScope.launch {
            // The feed says that something is gone, not that it is in the trash.
            changes.remote.collect { (account, _) -> if (account == accountId && loading != null && !_state.value.busy) load() }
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

    fun show(driveId: String) {
        if (driveId == _state.value.driveId) return
        _state.update { it.copy(driveId = driveId, items = emptyList(), selectedIds = emptySet(), loading = true, error = null) }
        load()
    }

    private fun load() {
        loadedAt = changes.version.value
        loading?.cancel()
        loading = viewModelScope.launch { read() }
    }

    private suspend fun read() {
        try {
            val drives = files.drives().drives
            val drive = drives.firstOrNull { it.id == _state.value.driveId } ?: drives.firstOrNull { !it.isShared } ?: drives.firstOrNull()
            val items = drive?.let { files.trash(it.id) }.orEmpty()
            val ids = items.map { it.id }.toSet()
            _state.update {
                it.copy(
                    drives = drives, driveId = drive?.id, items = items, loading = false, refreshing = false,
                    error = null, selectedIds = it.selectedIds intersect ids,
                )
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            loadedAt = -1
            _state.update { it.copy(loading = false, refreshing = false, error = userMessage(e)) }
        }
    }

    fun restore(items: List<TrashedItem>) = change(R.string.restored) { files.restore(items.map { it.id }) }
    fun deleteForever(items: List<TrashedItem>) = change(null) { files.deleteForever(items.map { it.id }) }

    private fun change(success: Int?, block: suspend () -> Unit) {
        if (_state.value.busy) return
        _state.update { it.copy(busy = true) }
        viewModelScope.launch {
            try {
                block()
                success?.let { _notices.send(Notice.Success(it)) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _notices.send(Notice.Failure(userMessage(e)))
            } finally {
                _state.update { it.copy(busy = false, selectedIds = emptySet()) }
                // The screen sees this and reads the trash again.
                changes.changed(accountId)
            }
        }
    }

    fun toggle(item: TrashedItem) = _state.update {
        it.copy(selectedIds = if (item.id in it.selectedIds) it.selectedIds - item.id else it.selectedIds + item.id)
    }

    fun selectAll() = _state.update { s -> s.copy(selectedIds = s.items.map { it.id }.toSet()) }
    fun clearSelection() = _state.update { it.copy(selectedIds = emptySet()) }
}
