package org.platrium.platrium.core.account

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch
import org.platrium.platrium.core.auth.CustomTabAuthenticator
import org.platrium.platrium.core.auth.SignInResult
import org.platrium.platrium.core.auth.SignInService
import org.platrium.platrium.core.auth.TokenVault
import org.platrium.platrium.core.network.AccountSession
import org.platrium.platrium.core.network.ClientFactory
import org.platrium.platrium.core.network.NoTokenException
import org.platrium.platrium.core.network.ServerDetails
import org.platrium.platrium.core.network.ServerProbe
import uniffi.platrium_sdk.PlatriumClient
import uniffi.platrium_sdk.PlatriumException

/**
 * What the UI observes: the servers and accounts, which one is selected, and
 * the authenticated clients for the selected account. The single owner of
 * "who am I signed in as".
 */
class AccountStore(
    private val repository: AccountRepository,
    private val clients: ClientFactory,
    private val signIn: SignInService,
    private val authenticator: CustomTabAuthenticator,
    private val vault: TokenVault,
    private val scope: CoroutineScope,
    /** Deletes what the app holds of an account's files. */
    private val onRemoved: suspend (accountId: String) -> Unit,
) {
    /** Null until the database has been read the first time. */
    val servers: StateFlow<List<Server>?> =
        repository.servers.stateIn(scope, SharingStarted.Eagerly, null)

    val accounts: StateFlow<List<Account>> =
        repository.accounts.stateIn(scope, SharingStarted.Eagerly, emptyList())

    val selection: StateFlow<Selection?> =
        repository.selection.stateIn(scope, SharingStarted.Eagerly, null)

    /** Clients for the selected account; null when there is none or it needs signing in. */
    val session: StateFlow<AccountSession?> =
        repository.selection
            .map { selection ->
                val account = selection.account
                val server = selection.server
                if (account == null || server == null || account.status != AccountStatus.ACTIVE) {
                    null
                } else {
                    try {
                        clients.session(account, server)
                    } catch (_: NoTokenException) {
                        repository.setStatus(account.id, AccountStatus.NEEDS_REAUTH)
                        null
                    }
                }
            }
            .distinctUntilChanged()
            .flowOn(Dispatchers.Default)
            .stateIn(scope, SharingStarted.Eagerly, null)

    /** Checks that [address] is a Platrium server and remembers it. */
    suspend fun addServer(address: String): Pair<Server, ServerDetails> {
        val url = ServerUrl.normalize(address)
        val details = ServerProbe.fetch(url)
        val server = repository.addServer(url)
        repository.setActiveServer(server.id)
        return server to details
    }

    /** Keeps the names of an account's user and organization, to show them before the server answers. */
    suspend fun setNames(accountId: String, displayName: String, organization: String) =
        repository.setNames(accountId, displayName, organization)

    suspend fun signIn(server: Server): SignInResult {
        val result = signIn.signIn(server, authenticator::authenticate)
        repository.setActive(result.account.id)
        return result
    }

    /**
     * Signs an account out and forgets it on this device. Being offline doesn't stop
     * that: ending the credential on the server is best effort, in the background.
     */
    suspend fun remove(account: Account) {
        val server = repository.server(account.serverId)
        val token = vault.token(account.id)
        repository.removeAccount(account.id)
        vault.deleteToken(account.id)
        clients.forget(account.id)
        onRemoved(account.id)
        if (server == null || token == null) return
        scope.launch {
            try {
                PlatriumClient.withToken(server.restBaseUrl, token).use { it.auth().revokeClient(account.tokenId) }
            } catch (_: PlatriumException) {
                // Offline, or the server had already ended it.
            }
        }
    }

    /** The account's credential has ended, so it has to sign in again. */
    suspend fun signedOut(accountId: String) = repository.setStatus(accountId, AccountStatus.NEEDS_REAUTH)

    /** Every account with its server, read from the database, so right even just after a start. */
    suspend fun all(): List<Pair<Account, Server>> {
        val servers = repository.servers.first().associateBy { it.id }
        return repository.accounts.first().mapNotNull { account -> servers[account.serverId]?.let { account to it } }
    }

    /** The clients for any signed-in account, selected or not. Null when it can't be used. */
    suspend fun sessionFor(accountId: String): AccountSession? {
        val account = repository.account(accountId)?.takeIf { it.status == AccountStatus.ACTIVE } ?: return null
        val server = repository.server(account.serverId) ?: return null
        return try {
            clients.session(account, server)
        } catch (_: NoTokenException) {
            repository.setStatus(account.id, AccountStatus.NEEDS_REAUTH)
            null
        }
    }

    suspend fun select(accountId: String) = repository.setActive(accountId)

    fun accountsOf(serverId: String): List<Account> = accounts.value.filter { it.serverId == serverId }
}
