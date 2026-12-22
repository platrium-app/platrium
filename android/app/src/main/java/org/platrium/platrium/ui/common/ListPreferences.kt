package org.platrium.platrium.ui.common

import android.content.Context
import androidx.core.content.edit
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import org.platrium.platrium.data.files.SortOrder

/** How the user likes lists of files to look, in every folder and after a restart. */
class ListPreferences(context: Context) {
    private val prefs = context.getSharedPreferences("platrium_lists", Context.MODE_PRIVATE)

    private val _grid = MutableStateFlow(prefs.getBoolean(GRID, false))
    val grid: StateFlow<Boolean> = _grid.asStateFlow()

    private val _sort = MutableStateFlow(SortOrder.entries.firstOrNull { it.name == prefs.getString(SORT, null) } ?: SortOrder.NAME)
    val sort: StateFlow<SortOrder> = _sort.asStateFlow()

    fun setGrid(grid: Boolean) {
        _grid.value = grid
        prefs.edit { putBoolean(GRID, grid) }
    }

    fun setSort(sort: SortOrder) {
        _sort.value = sort
        prefs.edit { putString(SORT, sort.name) }
    }

    private companion object {
        const val GRID = "grid"
        const val SORT = "sort"
    }
}
