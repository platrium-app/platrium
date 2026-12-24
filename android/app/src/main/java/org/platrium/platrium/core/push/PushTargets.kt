package org.platrium.platrium.core.push

import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.platrium.platrium.core.account.Account
import org.platrium.platrium.core.account.AccountStatus
import org.platrium.platrium.core.account.Server
import org.platrium.platrium.core.auth.TokenVault

/**
 * Tells the servers of the signed-in accounts how push notifications reach this app. What
 * fails is tried again with the next token or change to the accounts, at the latest when
 * the app starts.
 */
class PushTargets(
    private val vault: TokenVault,
    /** Sends JSON with a bearer token, and says whether the server took it. */
    private val put: suspend (url: String, bearer: String, json: String) -> Boolean = ::putJson,
) {
    /** The token each sign-in has already. Somebody who signs in again is a new device to the server. */
    private val registered = ConcurrentHashMap<String, String>()

    suspend fun register(pushToken: String, accounts: List<Pair<Account, Server>>) {
        for ((account, server) in accounts) {
            if (account.status != AccountStatus.ACTIVE || registered[account.tokenId] == pushToken) continue
            val bearer = vault.token(account.id) ?: continue
            // Google's tokens have no character that JSON would escape.
            val json = """{"transport":"FCM","purpose":"APP","token":"$pushToken"}"""
            if (put("${server.restBaseUrl}/auth/device/push", bearer, json)) registered[account.tokenId] = pushToken
        }
    }
}

private suspend fun putJson(url: String, bearer: String, json: String): Boolean = withContext(Dispatchers.IO) {
    val connection = URL(url).openConnection() as HttpURLConnection
    try {
        connection.requestMethod = "PUT"
        connection.connectTimeout = TIMEOUT_MILLIS
        connection.readTimeout = TIMEOUT_MILLIS
        connection.doOutput = true
        connection.setRequestProperty("Authorization", "Bearer $bearer")
        connection.setRequestProperty("Content-Type", "application/json")
        connection.outputStream.use { it.write(json.toByteArray()) }
        connection.responseCode == HttpURLConnection.HTTP_NO_CONTENT
    } catch (_: IOException) {
        false
    } finally {
        connection.disconnect()
    }
}

private const val TIMEOUT_MILLIS = 30_000
