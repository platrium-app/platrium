package org.platrium.platrium.ui.home

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.HomeLists
import org.platrium.platrium.data.files.unlessCancelled
import org.platrium.platrium.data.userMessage

data class HomeState(
    val lists: HomeLists = HomeLists(),
    /** First load, with nothing to show yet. */
    val loading: Boolean = true,
    /** The user pulled to refresh. */
    val refreshing: Boolean = false,
    val error: String? = null,
    /** The server can't be reached, so these are the lists as they were the last time. */
    val offline: Boolean = false,
)

/** What the user worked on last, and what others shared with them. */
class HomeViewModel(private val files: FilesRepository, private val accountId: String, private val changes: FileChanges) : ViewModel() {
    private val _state = MutableStateFlow(HomeState())
    val state: StateFlow<HomeState> = _state.asStateFlow()

    private var loading: Job? = null

    init {
        viewModelScope.launch {
            changes.remote.collect { (account, heard) ->
                val shown = _state.value.lists.let { it.recent + it.shared }.map { it.id }
                if (account == accountId && loading != null && heard.touch(shown, null)) load()
            }
        }
    }

    fun refresh() {
        _state.update { it.copy(refreshing = !it.loading) }
        load()
    }

    /** Called each time the screen appears, since looking at a file changes this. */
    fun load() {
        loading?.cancel()
        loading = viewModelScope.launch {
            if (_state.value.loading) unlessCancelled { read(saved = true) }
            try {
                read(saved = false)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                val offline = (e as? GraphQLException)?.isNetwork == true
                _state.update { it.copy(loading = false, refreshing = false, error = userMessage(e), offline = offline) }
            }
        }
    }

    private suspend fun read(saved: Boolean) {
        val lists = files.home(COUNT, saved)
        _state.value = HomeState(lists, loading = false)
    }

    private companion object {
        /** How many of each to show. */
        const val COUNT = 6
    }
}
