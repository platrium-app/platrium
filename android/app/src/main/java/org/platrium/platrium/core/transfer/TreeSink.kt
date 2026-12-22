package org.platrium.platrium.core.transfer

import uniffi.platrium_sdk.DownloadSink

/**
 * Creates what the SDK downloads inside one folder on this device. Where that is, and what
 * identifies a file or folder there ([H]), is up to the subclass. Existing files are never
 * replaced: a subclass gives a new item a name of its own when the one it asks for is taken.
 */
abstract class TreeSink<H : Any> : DownloadSink {
    class OpenedFile<H>(val handle: H, val descriptor: Int)

    /** Makes a new folder. [parent] is null for the folder everything goes into. Null when it can't. */
    protected abstract fun makeFolder(parent: H?, name: String): H?
    protected abstract fun makeFile(parent: H?, name: String, size: Long): OpenedFile<H>?

    /** The file is completely written. */
    protected abstract fun complete(file: H)
    protected abstract fun discard(file: H)

    private val folders = mutableMapOf<String, H>()
    private val unfinished = mutableMapOf<String, H>()
    private val _saved = mutableListOf<H>()
    private var closed = false

    /** The files that were completely written. */
    val saved: List<H> @Synchronized get() = _saved.toList()

    @Synchronized
    override fun createDir(path: String): Boolean = attempt { parts(path)?.let(::folder) } != null

    @Synchronized
    override fun openForWrite(path: String, size: ULong): Int {
        val file = attempt {
            val parts = parts(path) ?: return@attempt null
            val parent = if (parts.size == 1) null else folder(parts.dropLast(1)) ?: return@attempt null
            makeFile(parent, parts.last(), size.toLong())
        } ?: return -1
        unfinished[path] = file.handle
        return file.descriptor
    }

    @Synchronized
    override fun finished(path: String, ok: Boolean) {
        val file = unfinished.remove(path) ?: return
        attempt { if (ok) complete(file).also { _saved += file } else discard(file) }
    }

    /** Removes the partly written files a cancelled or failed download left, and refuses new ones. */
    @Synchronized
    fun close() {
        unfinished.values.forEach { attempt { discard(it) } }
        unfinished.clear()
        closed = true
    }

    private fun folder(parts: List<String>): H? {
        val path = parts.joinToString("/")
        folders[path]?.let { return it }
        val parent = if (parts.size == 1) null else folder(parts.dropLast(1)) ?: return null
        return makeFolder(parent, parts.last())?.also { folders[path] = it }
    }

    /** Names come from the server, so a path must not be able to leave the folder. */
    private fun parts(path: String): List<String>? =
        path.split('/').takeIf { parts -> parts.none { it.isEmpty() || it == "." || it == ".." || '\u0000' in it } }

    /** The SDK calls from its own threads, where an exception would have nowhere to go. */
    private fun <T> attempt(block: () -> T?): T? = if (closed) null else try {
        block()
    } catch (_: Exception) {
        null
    }
}
