package org.platrium.platrium.ui

import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.platrium.platrium.ALL
import org.platrium.platrium.FakeFiles
import org.platrium.platrium.MainDispatcherRule
import org.platrium.platrium.R
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.Change
import org.platrium.platrium.data.files.DriveChanges
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.FileChanges
import org.platrium.platrium.data.files.FileVersion
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.ItemSource
import org.platrium.platrium.data.files.TrashedItem
import org.platrium.platrium.file
import org.platrium.platrium.folder
import org.platrium.platrium.ui.files.FolderPickerViewModel
import org.platrium.platrium.ui.files.ItemListViewModel
import org.platrium.platrium.ui.files.Notice
import org.platrium.platrium.ui.files.PickerPurpose
import org.platrium.platrium.ui.files.VersionsViewModel
import org.platrium.platrium.ui.trash.TrashViewModel
import org.platrium.platrium.ui.trash.canDeleteForever
import org.platrium.platrium.ui.trash.canRestore

class ViewModelsTest {
    @get:Rule val main = MainDispatcherRule()
    private val changes = FileChanges()
    private val offline = GraphQLException("", isNetwork = true)

    // ---- Lists ---------------------------------------------------------

    @Test
    fun aListReadsAgainOnlyAfterAChange() = runTest {
        val files = FakeFiles(folder("root", parent = null), file("a"), file("b"), file("c"))
        val vm = ItemListViewModel(files, ItemSource.Folder("root"), "me", changes)
        vm.refreshIfStale(changes.version.value)
        assertEquals(3, vm.state.value.items.size)

        files.items.remove("a")
        vm.refreshIfStale(changes.version.value)
        assertEquals(3, vm.state.value.items.size)
        changes.changed("me")
        vm.refreshIfStale(changes.version.value)
        assertEquals(2, vm.state.value.items.size)
    }

    @Test
    fun aListReadsAgainWhenTheServerTellsOfItsItems() = runTest {
        val files = FakeFiles(folder("root", parent = null), folder("in"), file("a", parent = "in"), file("b", parent = "in"))
        val vm = ItemListViewModel(files, ItemSource.Folder("in"), "me", changes)
        vm.refreshIfStale(0)
        fun hear(vararg heard: Change, account: String = "me") = changes.heard(account, DriveChanges.Items(heard.toList()))
        fun shown() = vm.state.value.items.map { it.id }

        files.items["c"] = file("c", parent = "in")
        hear(Change("x", "elsewhere"))
        hear(Change("c", "in"), account = "other")
        assertEquals("nothing of it changed", listOf("a", "b"), shown())
        hear(Change("c", "in"))
        assertEquals(listOf("a", "b", "c"), shown())
        files.items.remove("a")
        hear(Change("a"))
        assertEquals(listOf("b", "c"), shown())
        files.items["root"] = folder("root", "Renamed", parent = null)
        hear(Change("root"))
        assertEquals("Renamed", vm.state.value.folder?.path?.first()?.name)
        files.items.remove("b")
        changes.heard("me", DriveChanges.Anything)
        assertEquals(listOf("c"), shown())
    }

    @Test
    fun theLastListShowsUntilTheNewOneIsHere() = runTest {
        val files = FakeFiles(folder("root", parent = null), file("a"), file("b"), file("c"))
        fun open(source: ItemSource = ItemSource.Folder("root")) = ItemListViewModel(files, source, "me", changes).also { it.refreshIfStale(0) }
        open()

        files.failure = offline
        var state = open().state.value
        assertEquals(listOf("a", "b", "c"), state.items.map { it.id })
        assertEquals("root", state.folder?.item?.id)
        assertTrue(state.offline && !state.loading)
        assertTrue("nothing was saved", open(ItemSource.SharedWithMe).state.value.run { items.isEmpty() && error != null })

        files.failure = null
        files.items.remove("b")
        state = open().state.value
        assertEquals(listOf("a", "c"), state.items.map { it.id })
        assertFalse(state.offline)

        // Somebody took the folder away: nothing of it may stay.
        files.failure = GraphQLException("", "NOT_FOUND")
        assertTrue(open().state.value.items.isEmpty())
        files.failure = offline
        assertTrue(open().state.value.items.isEmpty())
    }

    @Test
    fun goneItemsLeaveTheSelection() = runTest {
        val files = FakeFiles(folder("root", parent = null), file("a"), file("b"))
        val vm = ItemListViewModel(files, ItemSource.Folder("root"), "me", changes)
        vm.refreshIfStale(0)
        vm.selectAll()
        files.items.remove("a")
        vm.refresh()
        assertEquals(setOf("b"), vm.state.value.selectedIds)
        vm.toggle(file("b"))
        assertEquals(emptySet<String>(), vm.state.value.selectedIds)
    }

    @Test
    fun aListSurvivesBeingOfflineButNotBeingDenied() = runTest {
        val files = FakeFiles(folder("root", parent = null), file("a"))
        val vm = ItemListViewModel(files, ItemSource.Folder("root"), "me", changes)
        vm.refreshIfStale(0)
        files.failure = offline
        vm.refresh()
        assertEquals(1, vm.state.value.items.size)
        assertTrue(vm.state.value.error != null)
        files.failure = GraphQLException("", "FORBIDDEN")
        vm.refresh()
        assertEquals(emptyList<DriveItem>(), vm.state.value.items)
        assertNull(vm.state.value.folder)
    }

    // ---- Choosing a folder ------------------------------------------------

    private val tree = FakeFiles(
        folder("root", parent = null), folder("drive", parent = null), folder("a"), folder("b", parent = "a"),
        file("f", parent = "a"), folder("locked", can = ALL - Capability.CREATE),
    )

    @Test
    fun movingStaysInTheDrive() = runTest {
        val vm = FolderPickerViewModel(tree, PickerPurpose.MOVE, listOf(tree.item("f")), "a")
        assertFalse("it is already there", vm.state.value.canChoose)
        assertEquals(listOf("b"), vm.state.value.folders.map { it.id })
        vm.up()
        assertEquals("root", vm.state.value.folder?.id)
        assertTrue(vm.state.value.canChoose)
        assertFalse(vm.state.value.canGoUp)
        vm.open("locked")
        assertFalse(vm.state.value.canChoose)
        assertFalse(vm.state.value.canCreate)
    }

    @Test
    fun aFolderCannotMoveIntoItself() = runTest {
        val vm = FolderPickerViewModel(tree, PickerPurpose.MOVE, listOf(tree.item("a")), "root")
        assertTrue(vm.isMoving(tree.item("a")))
        assertFalse(vm.isMoving(tree.item("locked")))
    }

    @Test
    fun copyingCanGoToAnyDriveAndToTheSameFolder() = runTest {
        val vm = FolderPickerViewModel(tree, PickerPurpose.COPY, listOf(tree.item("f")), "a")
        assertTrue(vm.state.value.canChoose)
        vm.up()
        vm.up()
        assertNull(vm.state.value.folder)
        assertFalse(vm.state.value.canChoose)
        assertEquals(listOf("root", "drive"), vm.state.value.folders.map { it.id })
    }

    @Test
    fun aNewFolderIsOpenedRightAway() = runTest {
        val vm = FolderPickerViewModel(tree, PickerPurpose.MOVE, listOf(tree.item("f")), "a")
        vm.createFolder("New")
        assertEquals("New", vm.state.value.folder?.name)
        assertTrue(vm.state.value.canChoose)
    }

    @Test
    fun retryOpensTheFolderThatFailed() = runTest {
        val vm = FolderPickerViewModel(tree, PickerPurpose.COPY, listOf(tree.item("f")), "a")
        tree.failure = offline
        vm.open("b")
        assertTrue(vm.state.value.error != null)
        tree.failure = null
        vm.retry()
        assertEquals("b", vm.state.value.folder?.id)
    }

    // ---- Trash ---------------------------------------------------------------

    @Test
    fun restoringTellsTheOtherScreens() = runTest {
        val files = FakeFiles(folder("root", parent = null))
        listOf("a", "b").forEach { files.trash[it] = TrashedItem(file(it), "", "") }
        val vm = TrashViewModel(files, "me", changes)
        vm.refreshIfStale(changes.version.value)
        assertEquals("root", vm.state.value.driveId)
        vm.toggle(vm.state.value.items.first())
        val before = changes.version.value

        vm.restore(vm.state.value.selected)
        assertEquals(before + 1, changes.version.value)
        assertEquals(Notice.Success(R.string.restored), vm.notices.first())
        assertEquals(emptySet<String>(), vm.state.value.selectedIds)
        vm.refreshIfStale(changes.version.value)
        assertEquals(listOf("b"), vm.state.value.items.map { it.id })
    }

    @Test
    fun aFailedDeleteIsExplained() = runTest {
        val files = FakeFiles(folder("root", parent = null))
        files.trash["a"] = TrashedItem(file("a"), "", "")
        val vm = TrashViewModel(files, "me", changes)
        vm.refreshIfStale(0)
        files.failure = GraphQLException("raw", "FORBIDDEN")
        vm.deleteForever(vm.state.value.items)
        assertEquals(Notice.Failure("You don't have permission to do that."), vm.notices.first())
        assertFalse(vm.state.value.busy)
    }

    @Test
    fun trashOffersWhatEveryItemAllows() {
        val own = TrashedItem(file("a"), "", "")
        val fixed = TrashedItem(file("b", can = setOf(Capability.TRASH)), "", "")
        assertTrue(listOf(own, fixed).canRestore())
        assertFalse(listOf(own, fixed).canDeleteForever())
        assertFalse(emptyList<TrashedItem>().canRestore())
    }

    // ---- Versions ------------------------------------------------------

    @Test
    fun changingAVersionShowsTheNewListAndTellsTheOthers() = runTest {
        val files = FakeFiles(file("a"))
        files.versions = listOf(FileVersion("new", size = 2, createdAt = "", isCurrent = true), FileVersion("old", size = 1, createdAt = ""))
        val vm = VersionsViewModel(files, "me", changes, "a")
        vm.load()
        val before = changes.version.value

        vm.restore(files.versions.last())
        assertEquals(listOf(1L, 2L, 1L), vm.state.value.versions?.map { it.size })
        assertEquals(listOf(true, false, false), vm.state.value.versions?.map { it.isCurrent })
        assertEquals(before + 1, changes.version.value)

        vm.rename(files.versions.last(), "First")
        assertEquals("First", vm.state.value.versions?.last()?.name)
        vm.rename(files.versions.last(), "")
        assertNull(vm.state.value.versions?.last()?.name)

        vm.delete(files.versions.last())
        assertEquals(2, vm.state.value.versions?.size)
        assertFalse(vm.state.value.busy)
    }

    @Test
    fun aRefusedVersionChangeKeepsTheListAndSaysWhy() = runTest {
        val files = FakeFiles(file("a"))
        files.versions = listOf(FileVersion("only", size = 1, createdAt = "", isCurrent = true))
        val vm = VersionsViewModel(files, "me", changes, "a")
        vm.load()
        files.failure = offline
        vm.delete(files.versions.single())
        assertEquals(1, vm.state.value.versions?.size)
        assertTrue(vm.state.value.error != null)
        assertFalse(vm.state.value.busy)
        files.failure = null
        vm.load()
        assertNull(vm.state.value.error)
    }
}
