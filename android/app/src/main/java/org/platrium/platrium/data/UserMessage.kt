package org.platrium.platrium.data

import com.apollographql.apollo.exception.ApolloNetworkException
import org.platrium.platrium.data.files.GraphQLException
import uniffi.platrium_sdk.PlatriumException

private const val SOMETHING_WRONG = "Something went wrong. Try again."
private const val UNREACHABLE = "Couldn't reach the server. Check your connection and try again."

/** A message a person can act on, from the server's error code. */
fun friendlyMessage(code: String?, message: String?): String = when (code) {
    "FORBIDDEN" ->
        if (message?.contains("public sharing") == true) "Your organization does not allow public sharing."
        else "You don't have permission to do that."
    "NOT_FOUND" -> "That item or person no longer exists."
    "UNAUTHENTICATED" -> "Your session has ended. Sign in again."
    "CONFLICT" -> "That already exists."
    "STORAGE_FULL" -> storageFull(message)
    else -> message?.takeIf { it.isNotBlank() } ?: SOMETHING_WRONG
}

/** The server's "storage full: not enough space left in the drive", as a sentence. */
fun storageFull(message: String?): String {
    val text = message.orEmpty().removePrefix("storage full:").trim()
    return if (text.isEmpty()) "Not enough space left." else text.replaceFirstChar(Char::uppercase) + "."
}

/** What to tell the user about a failure, wherever it came from. */
fun userMessage(error: Throwable): String = when (error) {
    is GraphQLException -> if (error.isNetwork) UNREACHABLE else friendlyMessage(error.code, error.message)
    is ApolloNetworkException -> UNREACHABLE
    is PlatriumException.Unauthorized -> "Your session has ended. Sign in again."
    is PlatriumException.Forbidden -> "You don't have permission to do that."
    is PlatriumException.NotFound -> "It no longer exists, or you can't open it anymore."
    is PlatriumException.BadRequest -> error.v1
    is PlatriumException.Conflict -> error.v1
    is PlatriumException.StorageFull -> storageFull(error.v1)
    is PlatriumException.Processing -> "The file was just uploaded and is still being processed. Try again in a moment."
    is PlatriumException.ApiException -> error.v1
    is PlatriumException.InternalException -> error.v1
    else -> error.message?.takeIf { it.isNotBlank() } ?: SOMETHING_WRONG
}
