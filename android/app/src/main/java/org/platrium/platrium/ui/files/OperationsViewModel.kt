package org.platrium.platrium.ui.files

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.launch
import org.platrium.platrium.R
import org.platrium.platrium.core.transfer.KeptFiles
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.copyInto
import org.platrium.platrium.data.userMessage

/** What to tell the user in a snackbar: a text of the app's own, or why something failed. */
sealed interface Notice {
    data class Success(val text: Int) : Notice
    data class Failure(val message: String) : Notice
}

/** Changes files and folders, whichever screen asked. Lists hear of it through [FileChanges]. */
class OperationsViewModel(
    private val files: FilesRepository,
    private val accountId: String,
    private val changes: FileChanges,
    private val kept: KeptFiles,
) : ViewModel() {
    // Kept here so that turning the device doesn't close a dialog or forget what it was about.
    var prompt by mutableStateOf<Prompt?>(null)

    /** Waits for the user to pick a folder on the device. */
    var toSave: List<DriveItem> = emptyList()

    private val _notices = Channel<Notice>(Channel.UNLIMITED)
    val notices: Flow<Notice> = _notices.receiveAsFlow()

    // The new name or folder shows in the list, so these say nothing when they work.
    fun createFolder(parentId: String, name: String) = change { files.createFolder(parentId, name) }
    fun rename(item: DriveItem, name: String) = change { files.rename(item.id, name) }

    fun move(items: List<DriveItem>, parentId: String) = change(R.string.moved) { items.forEach { files.move(it.id, parentId) } }
    fun copy(items: List<DriveItem>, parentId: String) = change(R.string.copied) { files.copyInto(parentId, items) }

    fun moveToTrash(items: List<DriveItem>) = change(R.string.moved_to_trash) {
        val ids = items.map { it.id }
        files.moveToTrash(ids)
        kept.remove(accountId, ids)
    }

    fun removeKept(items: List<DriveItem>) {
        viewModelScope.launch { kept.remove(accountId, items.map { it.id }) }
    }

    private fun change(success: Int? = null, block: suspend () -> Unit) {
        viewModelScope.launch {
            try {
                block()
                success?.let { _notices.send(Notice.Success(it)) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _notices.send(Notice.Failure(userMessage(e)))
            } finally {
                // Even a failure may have changed some of the items.
                changes.changed(accountId)
            }
        }
    }
}
