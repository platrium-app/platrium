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
import org.platrium.platrium.data.files.DriveChanges
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.ItemDetails
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.allItems
import org.platrium.platrium.data.files.unlessCancelled
import org.platrium.platrium.data.userMessage

data class ItemListState(
    val items: List<DriveItem> = emptyList(),
    /** The folder itself. Null in "Shared with me", and until it was read. */
    val folder: ItemDetails? = null,
    /** First load, with nothing to show yet. */
    val loading: Boolean = true,
    /** The user pulled to refresh. */
    val refreshing: Boolean = false,
    val error: String? = null,
    /** The server can't be reached, so this is the list as it was the last time. */
    val offline: Boolean = false,
    val selectedIds: Set<String> = emptySet(),
) {
    val selected: List<DriveItem> get() = items.filter { it.id in selectedIds }
}

/** One list of items: a folder's, what was shared with the user, or the recent files. */
class ItemListViewModel(
    private val files: FilesRepository,
    private val source: ItemSource,
    private val accountId: String,
    private val changes: FileChanges,
) : ViewModel() {
    private val _state = MutableStateFlow(ItemListState())
    val state: StateFlow<ItemListState> = _state.asStateFlow()

    private var loading: Job? = null
    private var loadedAt = -1L

    init {
        viewModelScope.launch {
            changes.remote.collect { (account, heard) -> if (account == accountId && isShowing(heard)) load() }
        }
    }

    private fun isShowing(heard: DriveChanges): Boolean {
        // Not opened yet, so it will be read anyway.
        if (loading == null) return false
        val above = _state.value.folder?.path.orEmpty().map { it.id }
        return heard.touch(_state.value.items.map { it.id } + above, (source as? ItemSource.Folder)?.id)
    }

    /** Called whenever the list is on screen: reads it the first time, and again after files changed. */
    fun refreshIfStale(version: Long) {
        if (version != loadedAt) load()
    }

    /** Reads the list again, whatever changed. */
    fun reload() = load()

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
            // Show the last list while the new one is on its way.
            if (_state.value.loading) unlessCancelled { read(saved = true) }
            try {
                read(saved = false)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                loadedAt = -1
                // What was already there stays readable without a connection, but not when it is gone.
                val gone = (e as? GraphQLException)?.isDenied == true
                if (gone) files.forgetSavedLists()
                _state.update {
                    it.copy(
                        items = if (gone) emptyList() else it.items, folder = it.folder.takeIf { !gone },
                        loading = false, refreshing = false, error = userMessage(e),
                        offline = (e as? GraphQLException)?.isNetwork == true,
                    )
                }
            }
        }
    }

    private suspend fun read(saved: Boolean) {
        val folder = (source as? ItemSource.Folder)?.let { files.details(it.id, saved) }
        val items = files.allItems(source, saved)
        val ids = items.map { it.id }.toSet()
        _state.update { ItemListState(items, folder, loading = false, selectedIds = it.selectedIds intersect ids) }
    }

    fun toggle(item: DriveItem) = _state.update {
        it.copy(selectedIds = if (item.id in it.selectedIds) it.selectedIds - item.id else it.selectedIds + item.id)
    }

    fun selectAll() = _state.update { s -> s.copy(selectedIds = s.items.map { it.id }.toSet()) }
    fun clearSelection() = _state.update { it.copy(selectedIds = emptySet()) }
}
