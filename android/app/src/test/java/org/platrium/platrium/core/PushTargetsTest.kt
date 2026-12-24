package org.platrium.platrium.core

import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Test
import org.platrium.platrium.core.account.Account
import org.platrium.platrium.core.account.AccountStatus
import org.platrium.platrium.core.account.Server
import org.platrium.platrium.core.auth.InMemoryTokenVault
import org.platrium.platrium.core.push.PushTargets

class PushTargetsTest {
    private val sent = mutableListOf<String>()
    private var works = true
    private val server = Server(name = "s", url = "https://s")
    private fun account(id: String, status: AccountStatus = AccountStatus.ACTIVE) =
        Account(id, server.id, "t", "u", "e", tokenId = "token-of-$id", deviceId = id, status = status) to server

    private val vault = InMemoryTokenVault().apply { listOf("a", "b", "c").forEach { setToken(it, "secret-$it") } }
    private val targets = PushTargets(vault) { url, bearer, json -> sent += "$url $bearer $json"; works }
    private fun request(id: String, token: String) =
        """https://s/api/auth/device/push secret-$id {"transport":"FCM","purpose":"APP","token":"$token"}"""

    @Test
    fun everySignedInAccountIsToldOnce() = runTest {
        val accounts = listOf(account("a"), account("b"), account("c", AccountStatus.NEEDS_REAUTH))
        repeat(2) { targets.register("one", accounts) }
        assertEquals(listOf(request("a", "one"), request("b", "one")), sent)
        sent.clear()
        targets.register("two", accounts.take(1))
        assertEquals(listOf(request("a", "two")), sent)
    }

    @Test
    fun aFailureIsTriedAgain() = runTest {
        works = false
        targets.register("one", listOf(account("a")))
        works = true
        targets.register("one", listOf(account("a")))
        targets.register("one", listOf(account("a")))
        assertEquals(2, sent.size)
    }
}
