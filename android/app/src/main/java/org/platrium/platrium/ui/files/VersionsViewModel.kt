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
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FileVersion
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.userMessage

data class VersionsState(
    /** Newest first. Null until they were read. */
    val versions: List<FileVersion>? = null,
    /** A version is being changed. */
    val busy: Boolean = false,
    val error: String? = null,
)

/** The saved versions of one file. */
class VersionsViewModel(
    private val files: FilesRepository,
    private val accountId: String,
    private val changes: FileChanges,
    private val fileId: String,
) : ViewModel() {
    private val _state = MutableStateFlow(VersionsState())
    val state: StateFlow<VersionsState> = _state.asStateFlow()

    private var loading: Job? = null

    fun load() {
        loading?.cancel()
        _state.update { it.copy(error = null) }
        loading = viewModelScope.launch { trying { read() } }
    }

    fun restore(version: FileVersion) = change { files.restoreVersion(fileId, version.id) }
    fun rename(version: FileVersion, name: String) = change { files.renameVersion(fileId, version.id, name) }
    fun delete(version: FileVersion) = change { files.deleteVersion(fileId, version.id) }

    private suspend fun read() {
        val versions = files.versions(fileId)
        _state.update { it.copy(versions = versions) }
    }

    private fun change(block: suspend () -> Unit) {
        if (_state.value.busy) return
        _state.update { it.copy(busy = true, error = null) }
        viewModelScope.launch {
            trying {
                block()
                // Restoring changes what the lists show about the file.
                changes.changed(accountId)
                read()
            }
            _state.update { it.copy(busy = false) }
        }
    }

    private suspend fun trying(block: suspend () -> Unit) {
        try {
            block()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            _state.update { it.copy(error = userMessage(e)) }
        }
    }
}
