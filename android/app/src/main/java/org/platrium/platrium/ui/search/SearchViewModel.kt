package org.platrium.platrium.ui.search

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.platrium.platrium.data.files.Drive
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.Narrowing
import org.platrium.platrium.data.files.SearchFilters
import org.platrium.platrium.data.files.SearchHit
import org.platrium.platrium.data.files.SearchQuery
import org.platrium.platrium.data.files.unlessCancelled
import org.platrium.platrium.data.userMessage

data class SearchState(
    val typed: String = "",
    val filters: SearchFilters = SearchFilters.NONE,
    val hits: List<SearchHit> = emptyList(),
    val nextCursor: String? = null,
    val narrowed: Narrowing? = null,
    /** What [hits] are of. They stay on screen until there are new ones. */
    val shown: SearchQuery = SearchQuery(),
    val searching: Boolean = false,
    val error: String? = null,
    /** The files to offer before anything is typed. */
    val recent: List<DriveItem> = emptyList(),
    val drives: List<Drive> = emptyList(),
) {
    val text: String get() = typed.trim()

    /** There is nothing to look for yet. */
    val idle: Boolean get() = text.isEmpty() && filters.isEmpty
}

/** Finds files and folders while the user types. What is in [folderId] comes first. */
class SearchViewModel(
    private val files: FilesRepository,
    private val accountId: String,
    private val changes: FileChanges,
    private val folderId: String? = null,
) : ViewModel() {
    private val _state = MutableStateFlow(SearchState())
    val state: StateFlow<SearchState> = _state.asStateFlow()

    private var searching: Job? = null
    private var loadingMore: Job? = null
    private var version = changes.version.value

    init {
        viewModelScope.launch { unlessCancelled { loadDrives(saved = true) }; unlessCancelled { loadDrives(saved = false) } }
        viewModelScope.launch {
            changes.remote.collect { (account, heard) ->
                if (account == accountId && heard.touch(_state.value.hits.map { it.item.id }, null)) refresh()
            }
        }
    }

    private suspend fun loadDrives(saved: Boolean) {
        val drives = files.drives(saved).drives
        _state.update { it.copy(drives = drives) }
    }

    /** Called each time the screen appears, since looking at a file changes the recent ones. */
    fun appeared(version: Long) {
        viewModelScope.launch {
            unlessCancelled {
                val recent = files.home(RECENT).recent
                _state.update { it.copy(recent = recent) }
            }
        }
        if (version != this.version) refresh()
        this.version = version
    }

    fun type(text: String) {
        val before = _state.value.text
        _state.update { it.copy(typed = text) }
        if (_state.value.text != before) search(typing = true, wait = DEBOUNCE_MS)
    }

    fun filter(filters: SearchFilters) {
        _state.update { it.copy(filters = filters) }
        search(typing = true)
    }

    /** The user is done typing, so short words are looked for inside names too. */
    fun submit() = search(typing = false)

    fun retry() = search(_state.value.shown.typing)

    private fun search(typing: Boolean, wait: Long = 0) {
        searching?.cancel()
        loadingMore?.cancel()
        val query = _state.value.let { SearchQuery(it.text, it.filters, folderId, typing) }
        if (query.isEmpty) {
            _state.update { it.copy(hits = emptyList(), nextCursor = null, narrowed = null, shown = SearchQuery(), searching = false, error = null) }
            return
        }
        _state.update { it.copy(searching = true) }
        searching = viewModelScope.launch {
            delay(wait)
            read(query, atLeast = 1)
        }
    }

    /** Searches again after something changed, and keeps as many results. */
    private fun refresh() {
        val state = _state.value
        // A search that is on its way will see the change.
        if (state.shown.isEmpty || state.searching) return
        loadingMore?.cancel()
        searching = viewModelScope.launch { read(state.shown, atLeast = state.hits.size) }
    }

    private suspend fun read(query: SearchQuery, atLeast: Int) {
        try {
            var page = files.search(query)
            val hits = page.hits.toMutableList()
            while (hits.size < atLeast) {
                page = files.search(query, page.nextCursor ?: break)
                hits += page.hits
            }
            _state.update {
                it.copy(
                    hits = hits.distinctBy { hit -> hit.item.id }, nextCursor = page.nextCursor, narrowed = page.narrowed,
                    shown = query, searching = false, error = null,
                )
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            _state.update {
                it.copy(hits = emptyList(), nextCursor = null, narrowed = null, shown = query, searching = false, error = userMessage(e))
            }
        }
    }

    /** Called when the end of the list is on screen, and to try that again. */
    fun loadMore() {
        val state = _state.value
        val cursor = state.nextCursor ?: return
        if (loadingMore?.isActive == true || state.searching) return
        _state.update { it.copy(error = null) }
        loadingMore = viewModelScope.launch {
            try {
                val page = files.search(state.shown, cursor)
                _state.update { it.copy(hits = (it.hits + page.hits).distinctBy { hit -> hit.item.id }, nextCursor = page.nextCursor) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update { it.copy(error = userMessage(e)) }
            }
        }
    }

    private companion object {
        const val DEBOUNCE_MS = 200L
        const val RECENT = 8
    }
}
