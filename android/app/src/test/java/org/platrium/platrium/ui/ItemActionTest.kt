package org.platrium.platrium.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.platrium.platrium.ALL
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.file
import org.platrium.platrium.folder
import org.platrium.platrium.ui.files.ItemAction
import org.platrium.platrium.ui.files.ItemAction.COLOR
import org.platrium.platrium.ui.files.ItemAction.CONFIDENTIALITY
import org.platrium.platrium.ui.files.ItemAction.COPY
import org.platrium.platrium.ui.files.ItemAction.DELETE
import org.platrium.platrium.ui.files.ItemAction.DOWNLOAD
import org.platrium.platrium.ui.files.ItemAction.INFO
import org.platrium.platrium.ui.files.ItemAction.KEEP
import org.platrium.platrium.ui.files.ItemAction.MOVE
import org.platrium.platrium.ui.files.ItemAction.OPEN
import org.platrium.platrium.ui.files.ItemAction.REMOVE_KEPT
import org.platrium.platrium.ui.files.ItemAction.RENAME
import org.platrium.platrium.ui.files.ItemAction.SHARE
import org.platrium.platrium.ui.files.ItemAction.VERSIONS
import org.platrium.platrium.ui.files.actionsFor
import org.platrium.platrium.ui.preview.PreviewKind

class ItemActionTest {
    private fun actions(vararg items: org.platrium.platrium.data.files.DriveItem, kept: Set<String> = emptySet(), canMove: Boolean = true, hasTags: Boolean = true) =
        actionsFor(items.toList(), kept, canMove, hasTags)

    @Test
    fun anOwnFileOffersEverythingButRemoving() {
        assertEquals(ItemAction.entries - REMOVE_KEPT - COLOR, actions(file("a")))
        assertEquals(ItemAction.entries - KEEP - COLOR, actions(file("a"), kept = setOf("a")))
    }

    @Test
    fun aFolderCannotBeCopiedOrKept() {
        assertEquals(listOf(OPEN, SHARE, RENAME, COLOR, CONFIDENTIALITY, DOWNLOAD, MOVE, DELETE, INFO), actions(folder("a")))
    }

    @Test
    fun withoutCapabilitiesThereIsOnlySomethingToRead() {
        assertEquals(listOf(VERSIONS, INFO), actions(file("a", can = emptySet())))
        assertEquals(listOf(OPEN, INFO), actions(folder("a", can = emptySet())))
    }

    @Test
    fun severalItemsOfferWhatAllOfThemAllow() {
        assertEquals(listOf(KEEP, DOWNLOAD, MOVE, COPY, DELETE), actions(file("a"), file("b")))
        assertEquals(listOf(DOWNLOAD, MOVE, DELETE), actions(file("a"), folder("b")))
        val fixed = file("b", can = ALL - Capability.MOVE - Capability.TRASH)
        assertEquals(listOf(KEEP, DOWNLOAD, COPY), actions(file("a"), fixed))
    }

    @Test
    fun drivesAndSharedItemsDoNotMove() {
        val drive = actions(folder("d", parent = null))
        assertFalse(MOVE in drive)
        assertFalse(DELETE in drive)
        assertFalse(MOVE in actions(file("a"), canMove = false))
    }

    @Test
    fun onlyFoldersHaveColorsAndOnlySomeOrganizationsHaveTags() {
        assertEquals(listOf(COLOR, DOWNLOAD, MOVE, DELETE), actions(folder("a"), folder("b")))
        assertFalse(COLOR in actions(folder("d", parent = null)))
        assertFalse(CONFIDENTIALITY in actions(folder("a"), hasTags = false))
    }

    @Test
    fun knowsWhatItCanShow() {
        assertEquals(PreviewKind.IMAGE, PreviewKind.of("a.png", "image/png"))
        assertEquals(PreviewKind.IMAGE, PreviewKind.of("a.HEIC", "application/octet-stream"))
        assertEquals(PreviewKind.PDF, PreviewKind.of("a", "application/pdf"))
        assertEquals(PreviewKind.MEDIA, PreviewKind.of("a.mp4", "video/mp4"))
        assertEquals(PreviewKind.TEXT, PreviewKind.of("a.txt", "text/plain; charset=utf-8"))
        assertNull(PreviewKind.of("a.svg", "image/svg+xml"))
        assertNull(PreviewKind.of("a.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"))
        assertTrue(PreviewKind.of("noextension", null) == null)
    }
}
