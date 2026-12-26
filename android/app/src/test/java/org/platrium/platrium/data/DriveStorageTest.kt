package org.platrium.platrium.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.platrium.platrium.data.files.DriveStorage
import org.platrium.platrium.data.files.DriveStorage.Level
import uniffi.platrium_sdk.PlatriumException

class DriveStorageTest {
    private fun storage(files: Long, versions: Long = 0, limit: Long? = 100, counts: Boolean = false) = DriveStorage(files, versions, limit, counts)

    @Test
    fun theColorSaysHowFullItIs() {
        assertEquals(
            listOf(Level.LOW, Level.LOW, Level.MEDIUM, Level.MEDIUM, Level.HIGH, Level.HIGH),
            listOf(0L, 50, 51, 75, 76, 120).map { storage(it).level },
        )
        assertEquals(40, storage(40, versions = 40).percent)
        assertEquals(80, storage(40, versions = 40, counts = true).percent)
        assertNull(storage(40, limit = null).percent)
    }

    @Test
    fun aFullDriveIsExplained() {
        val said = "storage full: not enough space left in the drive"
        assertEquals("Not enough space left in the drive.", friendlyMessage("STORAGE_FULL", said))
        assertEquals("Not enough space left in the drive.", userMessage(PlatriumException.StorageFull(said)))
        assertEquals("Not enough space left.", storageFull(null))
    }
}
