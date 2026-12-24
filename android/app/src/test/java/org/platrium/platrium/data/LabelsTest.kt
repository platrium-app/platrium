package org.platrium.platrium.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.platrium.platrium.data.files.Capability
import org.platrium.platrium.data.files.ConfidentialityTag
import org.platrium.platrium.data.files.ItemColor
import org.platrium.platrium.data.files.mayChange
import org.platrium.platrium.file

class LabelsTest {
    private val tags = listOf("public", "internal", "secret").map { ConfidentialityTag(it, it) }

    @Test
    fun loweringTakesMoreThanEditing() {
        val item = file("a", can = setOf(Capability.EDIT)).copy(ownTagId = "internal")
        assertTrue(tags.mayChange(item, "secret"))
        assertFalse(tags.mayChange(item, "public"))
        assertFalse(tags.mayChange(item, null))
        assertTrue(tags.mayChange(item.copy(capabilities = setOf(Capability.EDIT, Capability.MANAGE)), null))
        assertFalse(tags.mayChange(file("b", can = emptySet()), "public"))
    }

    @Test
    fun aColorFromANewerServerIsLeftOut() {
        assertEquals(ItemColor.TEAL, ItemColor.of("TEAL"))
        assertNull(ItemColor.of("ULTRAVIOLET"))
    }
}
