package org.platrium.platrium.documents

import android.provider.DocumentsContract.Document
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.file
import org.platrium.platrium.folder

class DocumentTest {
    @Test
    fun idsReadBackAsWritten() {
        val item = DocumentId("account", "item")
        assertEquals(item, DocumentId.parse(item.toString()))
        assertTrue(checkNotNull(DocumentId.parse("account")).isRoot)
        for (bad in listOf("", "/", "a/", "/b", "a/b/c")) assertNull(bad, DocumentId.parse(bad))
    }

    @Test
    fun flagsFollowTheCapabilities() {
        assertEquals(0, documentFlags(file("a", can = emptySet())))
        assertEquals(Document.FLAG_SUPPORTS_COPY, documentFlags(file("a", can = setOf(Capability.DOWNLOAD))))
        assertEquals(Document.FLAG_DIR_SUPPORTS_CREATE, documentFlags(folder("a", can = setOf(Capability.CREATE))))
        assertEquals("a drive stays where it is", Document.FLAG_DIR_SUPPORTS_CREATE, documentFlags(folder("d", parent = null)))
        assertTrue(documentFlags(file("a")) and Document.FLAG_SUPPORTS_DELETE != 0)
    }
}
