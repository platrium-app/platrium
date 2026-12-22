package org.platrium.platrium.ui.settings

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.platrium.platrium.data.userMessage
import uniffi.platrium_sdk.AuthKind
import uniffi.platrium_sdk.SignedInClient

data class ClientsState(
    val clients: List<SignedInClient> = emptyList(),
    val loading: Boolean = true,
    val refreshing: Boolean = false,
    val revoking: String? = null,
    val error: String? = null,
)

/** This device first, then the ones used most recently. */
internal fun clientsOf(kind: AuthKind, all: List<SignedInClient>): List<SignedInClient> =
    all.filter { it.kind == kind }
        .sortedWith(compareByDescending<SignedInClient> { it.current }.thenByDescending { it.lastUsedAt })

/** The devices signed in to the account, or its app tokens. */
class ClientsViewModel(
    private val kind: AuthKind,
    private val list: suspend () -> List<SignedInClient>,
    private val revokeClient: suspend (id: String) -> Unit,
    /** The credential this app itself uses has ended. */
    private val onSignedOut: suspend () -> Unit,
) : ViewModel() {
    private val _state = MutableStateFlow(ClientsState())
    val state: StateFlow<ClientsState> = _state.asStateFlow()

    init {
        load()
    }

    fun refresh() {
        _state.update { it.copy(refreshing = true) }
        load()
    }

    private fun load() {
        viewModelScope.launch { attempt { read() } }
    }

    private suspend fun read() {
        val clients = clientsOf(kind, list())
        _state.update { it.copy(clients = clients, loading = false, refreshing = false, error = null) }
    }

    fun revoke(client: SignedInClient) {
        if (_state.value.revoking != null) return
        _state.update { it.copy(revoking = client.id, error = null) }
        viewModelScope.launch {
            attempt {
                revokeClient(client.id)
                if (client.current) onSignedOut() else read()
            }
            _state.update { it.copy(revoking = null) }
        }
    }

    private suspend fun attempt(block: suspend () -> Unit) = try {
        block()
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        _state.update { it.copy(loading = false, refreshing = false, error = userMessage(e)) }
    }
}

/** The server names platforms in capitals. One this app doesn't know is shown as it is. */
fun platformName(platform: String): String = when (platform) {
    "ANDROID" -> "Android"
    "IOS" -> "iOS"
    "MACOS" -> "macOS"
    else -> platform
}
