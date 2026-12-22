package org.platrium.platrium.ui.preview

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.platrium.platrium.core.transfer.FileTransfers
import org.platrium.platrium.core.transfer.LocalCopies
import org.platrium.platrium.core.transfer.RangeReader
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.FilesRepository
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.userMessage

sealed interface PreviewContent {
    data class Local(val file: File) : PreviewContent
    class Stream(val reader: RangeReader) : PreviewContent
}

data class PreviewState(
    val item: DriveItem? = null,
    val content: PreviewContent? = null,
    /** How much of the file is here, 0f..1f, once that is known. */
    val progress: Float? = null,
    val error: String? = null,
) {
    val kind: PreviewKind? get() = item?.let { PreviewKind.of(it.name, it.mimeType) }
}

class PreviewViewModel(
    private val files: FilesRepository,
    private val transfers: FileTransfers,
    private val copies: LocalCopies,
    private val accountId: String,
    private val itemId: String,
) : ViewModel() {
    private val _state = MutableStateFlow(PreviewState())
    val state: StateFlow<PreviewState> = _state.asStateFlow()

    private var loading: Job? = null

    init {
        load()
    }

    fun load() {
        loading?.cancel()
        _state.value = PreviewState()
        loading = viewModelScope.launch {
            try {
                val item = current()
                _state.update { it.copy(item = item) }
                _state.update { it.copy(content = open(item)) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                _state.update { it.copy(error = userMessage(e)) }
            }
        }
    }

    /** What the server says the file is now. Without a connection, what is kept on this device. */
    private suspend fun current(): DriveItem = try {
        files.item(itemId)
    } catch (e: GraphQLException) {
        val kept = copies.kept.kept.value[accountId].orEmpty().firstOrNull { it.itemId == itemId }
        if (!e.isNetwork || kept == null) throw e
        kept.asItem()
    }

    private suspend fun open(item: DriveItem): PreviewContent {
        copies.kept.file(accountId, item)?.let { return PreviewContent.Local(it) }
        if (PreviewKind.of(item.name, item.mimeType) == PreviewKind.MEDIA) {
            return PreviewContent.Stream(transfers.openRanges(item.id, item.versionId))
        }
        val file = copies.get(accountId, item, transfers) { done, total ->
            if (total > 0) _state.update { it.copy(progress = done.toFloat() / total) }
        }
        return PreviewContent.Local(file)
    }
}
