package org.platrium.platrium.ui

import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Test
import org.platrium.platrium.ui.settings.clientsOf
import org.platrium.platrium.ui.settings.platformName
import uniffi.platrium_sdk.AuthKind
import uniffi.platrium_sdk.SignedInClient

class ClientsTest {
    @Test
    fun thisDeviceComesFirstThenTheLastUsed() {
        fun client(id: String, kind: AuthKind, used: String, current: Boolean = false) =
            SignedInClient(id, kind, id, null, null, Instant.EPOCH, Instant.parse(used), null, current)
        val all = listOf(
            client("old", AuthKind.DEVICE, "2026-01-01T00:00:00Z"),
            client("this", AuthKind.DEVICE, "2025-01-01T00:00:00Z", current = true),
            client("token", AuthKind.APP, "2026-03-01T00:00:00Z"),
            client("new", AuthKind.DEVICE, "2026-02-01T00:00:00Z"),
        )
        assertEquals(listOf("this", "new", "old"), clientsOf(AuthKind.DEVICE, all).map { it.id })
        assertEquals(listOf("token"), clientsOf(AuthKind.APP, all).map { it.id })
    }

    @Test
    fun platformsAreWrittenTheWayTheirMakersDo() {
        assertEquals(listOf("Android", "iOS", "macOS", "TOASTER"), listOf("ANDROID", "IOS", "MACOS", "TOASTER").map(::platformName))
    }
}
