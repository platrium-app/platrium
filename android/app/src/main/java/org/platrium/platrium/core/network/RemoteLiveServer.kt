package org.platrium.platrium.core.network

import com.apollographql.apollo.ApolloClient
import com.apollographql.apollo.api.http.HttpMethod
import com.apollographql.apollo.api.http.HttpRequest
import com.apollographql.apollo.api.json.BufferedSourceJsonReader
import com.apollographql.apollo.api.json.JsonReader
import com.apollographql.apollo.exception.ApolloNetworkException
import com.apollographql.apollo.network.http.DefaultHttpEngine
import com.apollographql.apollo.network.http.HttpEngine
import com.apollographql.apollo.network.websocket.GraphQLWsProtocol
import com.apollographql.apollo.network.websocket.WebSocketNetworkTransport
import java.net.URLEncoder
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.withContext
import okio.use
import org.platrium.platrium.data.files.Change
import org.platrium.platrium.data.files.ChangePage
import org.platrium.platrium.data.files.FeedExpired
import org.platrium.platrium.data.files.GraphQLException
import org.platrium.platrium.data.files.LiveServer
import org.platrium.platrium.graphql.RootsChangedSubscription

/** The connection for subscriptions. The token is asked for every time it opens. */
fun liveTransport(graphqlUrl: String, token: () -> String?) = WebSocketNetworkTransport.Builder()
    .serverUrl(graphqlUrl)
    .wsProtocol(GraphQLWsProtocol { mapOf("Authorization" to "Bearer ${token()}") })
    // Notices a connection that died without a word.
    .pingInterval(30.seconds)
    .build()

/** The change feed, which is part of the REST API, and the subscription that says when to read it. */
class RemoteLiveServer(
    private val apollo: ApolloClient,
    restBaseUrl: String,
    private val token: () -> String?,
    private val onUnauthorized: () -> Unit,
) : LiveServer {
    private val base = "$restBaseUrl/sync/roots"
    private val http: HttpEngine by lazy { DefaultHttpEngine(timeoutMillis = 30_000) }

    override suspend fun roots(): Map<String, String> =
        get(base).objects("roots").associate { root -> root.child("item").text("id") to root.text("token") }

    override suspend fun changes(rootId: String, since: String): ChangePage {
        val page = get("$base/$rootId/changes?since=${URLEncoder.encode(since, "UTF-8")}")
        return ChangePage(
            page.objects("changes").map { Change(it.text("id"), (it["item"] as? Map<*, *>)?.get("parent_id") as? String) },
            page.text("next"), page["more"] == true,
        )
    }

    override fun rootsChanged(rootIds: List<String>): Flow<List<String>> =
        apollo.subscription(RootsChangedSubscription(rootIds)).toFlow().map { answer ->
            answer.exception?.let { throw it }
            answer.data?.rootsChanged ?: throw GraphQLException(answer.errors?.firstOrNull()?.message ?: "The server sent no data.")
        }

    // Android refuses network calls on the main thread, where this is followed from.
    private suspend fun get(url: String): Map<*, *> = withContext(Dispatchers.IO) {
        val secret = token() ?: throw signedOut()
        val request = HttpRequest.Builder(HttpMethod.Get, url).addHeader("Authorization", "Bearer $secret").build()
        val response = try {
            http.execute(request)
        } catch (e: ApolloNetworkException) {
            throw GraphQLException(e.message ?: "network error", isNetwork = true)
        }
        response.body.use { body ->
            when (response.statusCode) {
                200 -> BufferedSourceJsonReader(body!!).value() as Map<*, *>
                401 -> throw signedOut()
                403 -> throw GraphQLException("", "FORBIDDEN")
                404 -> throw GraphQLException("", "NOT_FOUND")
                410 -> throw FeedExpired()
                else -> throw GraphQLException("The server answered ${response.statusCode}.")
            }
        }
    }

    private fun signedOut(): GraphQLException {
        onUnauthorized()
        return GraphQLException("", "UNAUTHENTICATED")
    }
}

/** Objects as maps, lists as lists. */
private fun JsonReader.value(): Any? = when (peek()) {
    JsonReader.Token.BEGIN_OBJECT -> buildMap {
        beginObject()
        while (hasNext()) put(nextName(), value())
        endObject()
    }
    JsonReader.Token.BEGIN_ARRAY -> buildList {
        beginArray()
        while (hasNext()) add(value())
        endArray()
    }
    JsonReader.Token.BOOLEAN -> nextBoolean()
    JsonReader.Token.NULL -> nextNull()
    else -> nextString()
}

private fun Map<*, *>.child(key: String) = this[key] as Map<*, *>
private fun Map<*, *>.text(key: String) = this[key] as String
private fun Map<*, *>.objects(key: String) = (this[key] as? List<*>).orEmpty().map { it as Map<*, *> }
