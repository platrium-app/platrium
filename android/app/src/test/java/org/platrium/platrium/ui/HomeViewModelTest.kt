package org.platrium.platrium.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.platrium.platrium.FakeFiles
import org.platrium.platrium.MainDispatcherRule
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.file
import org.platrium.platrium.folder
import org.platrium.platrium.ui.home.HomeViewModel

class HomeViewModelTest {
    @get:Rule
    val main = MainDispatcherRule()

    @Test
    fun showsTheLastListsWithoutAConnection() {
        val files = FakeFiles(folder("root", parent = null), file("a"), file("b"))
        files.opened += listOf("b", "a")
        files.shared += file("s")
        HomeViewModel(files, "me", FileChanges()).load()

        files.failure = GraphQLException("", isNetwork = true)
        val vm = HomeViewModel(files, "me", FileChanges())
        assertTrue(vm.state.value.loading)
        vm.load()
        val state = vm.state.value
        assertEquals(listOf("b", "a"), state.lists.recent.map { it.id })
        assertEquals(listOf("s"), state.lists.shared.map { it.id })
        assertTrue(state.offline)

        files.failure = null
        files.opened.add(0, files.opened.removeAt(1))
        vm.refresh()
        assertEquals(listOf("a", "b"), vm.state.value.lists.recent.map { it.id })
        assertFalse(vm.state.value.offline || vm.state.value.refreshing)
    }
}
