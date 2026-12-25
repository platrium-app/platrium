package org.platrium.platrium.ui

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.platrium.platrium.FakeFiles
import org.platrium.platrium.MainDispatcherRule
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.SearchFilters
import org.platrium.platrium.data.files.SearchQuery
import org.platrium.platrium.file
import org.platrium.platrium.folder
import org.platrium.platrium.ui.search.SearchViewModel

@OptIn(ExperimentalCoroutinesApi::class)
class SearchViewModelTest {
    @get:Rule
    val main = MainDispatcherRule()

    private val files = FakeFiles(folder("root", parent = null), file("report 1"), file("report 2"), file("report 3"), file("other"))
    private val changes = FileChanges()

    @Test
    fun onlyTheLastTextIsSearchedFor() = runTest(main.dispatcher) {
        val vm = SearchViewModel(files, "me", changes, folderId = "root")
        vm.type("re")
        vm.type("report")
        vm.type("report ") // the same search
        advanceUntilIdle()
        assertEquals(listOf(SearchQuery("report", folderId = "root", typing = true)), files.searches)
        assertEquals(2, vm.state.value.hits.size)

        vm.loadMore()
        advanceUntilIdle()
        assertEquals(3, vm.state.value.hits.size)
        assertNull(vm.state.value.nextCursor)

        // After a change there are as many as before.
        vm.appeared(changes.version.value + 1)
        advanceUntilIdle()
        assertEquals(3, vm.state.value.hits.size)

        vm.submit()
        advanceUntilIdle()
        assertEquals(false, files.searches.last().typing)

        vm.type("")
        assertTrue(vm.state.value.idle && vm.state.value.hits.isEmpty())
    }

    @Test
    fun aFailedSearchCanBeTriedAgain() = runTest(main.dispatcher) {
        val vm = SearchViewModel(files, "me", changes)
        files.failure = GraphQLException("", isNetwork = true)
        vm.filter(SearchFilters(kind = SearchFilters.Kind.FOLDER))
        advanceUntilIdle()
        assertTrue(vm.state.value.error != null && !vm.state.value.searching)

        files.failure = null
        vm.retry()
        advanceUntilIdle()
        assertNull(vm.state.value.error)
        assertEquals(2, vm.state.value.hits.size)
    }
}
