package org.platrium.platrium.core.transfer

import android.net.Uri

enum class TransferKind {
    UPLOAD,

    /** Files and folders written into a folder the user can see. */
    SAVE,

    /** Files kept inside the app, to open without downloading them again. */
    KEEP,
}

/** An item of a transfer that didn't make it. The others did. */
data class TransferFailure(val path: String, val message: String)

sealed interface TransferState {
    data object Preparing : TransferState
    data object Running : TransferState
    data object Done : TransferState

    /** Some items didn't make it; the others did. */
    data class PartlyFailed(val failures: List<TransferFailure>) : TransferState
    data class Failed(val message: String) : TransferState
    data object Cancelled : TransferState

    val isActive: Boolean get() = this is Preparing || this is Running
    val isFailure: Boolean get() = this is PartlyFailed || this is Failed
}

data class Transfer(
    val id: String,
    val kind: TransferKind,
    /** The names of what the user picked. Shown as the name itself, or as "3 items". */
    val names: List<String>,
    val state: TransferState = TransferState.Preparing,
    val bytes: Long = 0,
    val totalBytes: Long = 0,
    val filesDone: Int = 0,
    val filesTotal: Int = 0,
    val canRetry: Boolean = false,
    /** Where a single saved file is, so it can be opened. */
    val savedUri: Uri? = null,
    /** Saved into the device's Downloads folder, not one the user picked. */
    val inDownloads: Boolean = false,
) {
    /** 0f..1f, or null while it isn't known how much there is to do. */
    val fraction: Float? get() = if (totalBytes > 0) (bytes.toFloat() / totalBytes).coerceIn(0f, 1f) else null
}
