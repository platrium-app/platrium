package org.platrium.platrium.ui

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.platrium.platrium.FakeFiles
import org.platrium.platrium.MainDispatcherRule
import org.platrium.platrium.data.files.DriveChanges
import org.platrium.platrium.data.files.DriveStorage
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.file
import org.platrium.platrium.folder
import org.platrium.platrium.ui.home.HomeViewModel

@OptIn(ExperimentalCoroutinesApi::class)
class HomeViewModelTest {
    @get:Rule
    val main = MainDispatcherRule()

    @Test
    fun theDrivesFollowEveryChange() = runTest(main.dispatcher) {
        val files = FakeFiles(folder("root", parent = null))
        val changes = FileChanges()
        val vm = HomeViewModel(files, "me", changes)
        vm.load()
        files.used = 60
        changes.heard("me", DriveChanges.Items(emptyList()))
        assertEquals(0, vm.state.value.drives.single().storage?.percent)
        advanceTimeBy(1_100)
        assertEquals(DriveStorage.Level.MEDIUM, vm.state.value.drives.single().storage?.level)
    }

    @Test
    fun showsTheLastListsWithoutAConnection() {
        val files = FakeFiles(folder("root", parent = null), file("a"), file("b"))
        files.opened += listOf("b", "a")
        HomeViewModel(files, "me", FileChanges()).load()

        files.failure = GraphQLException("", isNetwork = true)
        val vm = HomeViewModel(files, "me", FileChanges())
        assertTrue(vm.state.value.loading)
        vm.load()
        val state = vm.state.value
        assertEquals(listOf("b", "a"), state.recent.map { it.id })
        assertTrue(state.offline)

        files.failure = null
        files.opened.add(0, files.opened.removeAt(1))
        vm.refresh()
        assertEquals(listOf("a", "b"), vm.state.value.recent.map { it.id })
        assertFalse(vm.state.value.offline || vm.state.value.refreshing)
    }
}
