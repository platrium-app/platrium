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
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.SortOrder
import org.platrium.platrium.data.files.allItems
import org.platrium.platrium.data.userMessage

enum class PickerPurpose { MOVE, COPY }

data class FolderPickerState(
    /** The folder being looked into. Null for the list of drives. */
    val folder: DriveItem? = null,
    val parentId: String? = null,
    val folders: List<DriveItem> = emptyList(),
    val loading: Boolean = true,
    val error: String? = null,
    val canGoUp: Boolean = false,
    val canChoose: Boolean = false,
) {
    val canCreate: Boolean get() = folder?.can(Capability.CREATE) == true
}

/** Walks folders to find a place for [items]. */
class FolderPickerViewModel(
    private val files: FilesRepository,
    private val purpose: PickerPurpose,
    private val items: List<DriveItem>,
    startId: String?,
) : ViewModel() {
    private val _state = MutableStateFlow(FolderPickerState())
    val state: StateFlow<FolderPickerState> = _state.asStateFlow()

    private val movingIds = if (purpose == PickerPurpose.MOVE) items.map { it.id }.toSet() else emptySet()
    private var loading: Job? = null

    /** Where to go after a failure. */
    private var wanted = startId

    init {
        open(startId)
    }

    /** A folder can't be moved into itself. */
    fun isMoving(folder: DriveItem) = folder.id in movingIds

    /** Null opens the list of drives. */
    fun open(folderId: String?) {
        wanted = folderId
        loading?.cancel()
        _state.update { it.copy(loading = true, error = null, canChoose = false) }
        loading = viewModelScope.launch {
            attempt { if (folderId == null) showDrives() else showFolder(folderId) }
        }
    }

    fun retry() = open(wanted)

    fun up() {
        if (_state.value.canGoUp) open(_state.value.parentId)
    }

    /** Makes a folder here and looks into it. */
    fun createFolder(name: String) {
        val parent = _state.value.folder ?: return
        _state.update { it.copy(loading = true) }
        loading?.cancel()
        loading = viewModelScope.launch {
            attempt {
                val id = files.createFolder(parent.id, name)
                wanted = id
                showFolder(id)
            }
        }
    }

    private suspend fun showDrives() {
        _state.value = FolderPickerState(folders = files.drives().drives.map { it.item }, loading = false)
    }

    private suspend fun showFolder(id: String) {
        val folder = files.item(id)
        val children = files.allItems(ItemSource.Folder(id)).filter { it.isFolder }
        _state.value = FolderPickerState(
            folder = folder,
            parentId = folder.parentId,
            folders = SortOrder.NAME.sort(children),
            loading = false,
            // Items move only within their drive, but can be copied into any.
            canGoUp = !folder.isDriveRoot || purpose == PickerPurpose.COPY,
            canChoose = folder.can(Capability.CREATE) &&
                (purpose == PickerPurpose.COPY || items.any { it.parentId != folder.id }),
        )
    }

    private suspend fun attempt(block: suspend () -> Unit) = try {
        block()
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        _state.update { it.copy(loading = false, error = userMessage(e)) }
    }
}
