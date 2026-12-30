package org.platrium.platrium.ui

import org.junit.Assert.assertEquals
import org.junit.Test
import org.platrium.platrium.ui.common.FileKind

class FileKindTest {
    @Test
    fun theExtensionSaysMoreThanTheType() {
        assertEquals(FileKind.DOCUMENT, FileKind.of("Letter.DOCX", "application/zip"))
        assertEquals(FileKind.ARCHIVE, FileKind.of("Letter", "application/zip"))
        assertEquals(FileKind.IMAGE, FileKind.of("drawing.svg", "text/xml"))
    }

    @Test
    fun officeTypesAreNotCode() {
        val office = "application/vnd.openxmlformats-officedocument"
        assertEquals(FileKind.SPREADSHEET, FileKind.of("a", "$office.spreadsheetml.sheet"))
        assertEquals(FileKind.PRESENTATION, FileKind.of("a", "$office.presentationml.presentation"))
        assertEquals(FileKind.DOCUMENT, FileKind.of("a", "$office.wordprocessingml.document"))
    }

    @Test
    fun namesWithoutAnExtension() {
        assertEquals(FileKind.OTHER, FileKind.of("README", null))
        assertEquals(FileKind.OTHER, FileKind.of("dots.", null))
        assertEquals(FileKind.TEXT, FileKind.of("README", "text/plain"))
    }
}
