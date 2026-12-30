package org.platrium.platrium.core.network

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.LruCache
import com.apollographql.apollo.api.http.HttpMethod
import com.apollographql.apollo.api.http.HttpRequest
import com.apollographql.apollo.network.http.DefaultHttpEngine
import com.apollographql.apollo.network.http.HttpEngine
import java.io.File
import java.io.IOException
import java.net.URLEncoder
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okio.use
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.Names

/**
 * Loads the small pictures of an account's files. Those of a version never change, so they are
 * kept in [directory], which the system may empty.
 */
class Thumbnails(
    restBaseUrl: String,
    private val directory: File,
    private val http: HttpEngine = DefaultHttpEngine(timeoutMillis = 30_000),
    private val dispatcher: CoroutineDispatcher = Dispatchers.IO,
    private val token: () -> String?,
) {
    private val endpoint = "$restBaseUrl/files/thumbnail"

    /** What lists show right now, so that scrolling back doesn't flicker. */
    private val memory by lazy {
        object : LruCache<String, Bitmap>(MEMORY_BYTES) {
            override fun sizeOf(key: String, value: Bitmap) = value.allocationByteCount
        }
    }

    /** The picture, if it was shown before. */
    fun shown(item: DriveItem): Bitmap? = item.thumbnailVersion?.let(memory::get)

    /** Null if the file has none. */
    suspend fun bitmap(item: DriveItem): Bitmap? = shown(item) ?: file(item)?.let { file ->
        withContext(dispatcher) { BitmapFactory.decodeFile(file.path) }?.also { memory.put(checkNotNull(item.thumbnailVersion), it) }
    }

    /** The JPEG on this device, or null if the file has none. */
    suspend fun file(item: DriveItem): File? = withContext(dispatcher) {
        val version = item.thumbnailVersion ?: return@withContext null
        val target = File(directory, Names.forDevice(version))
        if (target.isFile) return@withContext target
        val url = "$endpoint?file_id=${encoded(item.id)}&version_id=${encoded(version)}"
        val secret = token() ?: throw NoTokenException()
        val response = http.execute(HttpRequest.Builder(HttpMethod.Get, url).addHeader("Authorization", "Bearer $secret").build())
        response.body.use { body ->
            when (response.statusCode) {
                200 -> {
                    directory.mkdirs()
                    // It gets its name once it is complete.
                    val part = File.createTempFile("part", null, directory)
                    try {
                        part.outputStream().use { body!!.inputStream().copyTo(it) }
                        if (!part.renameTo(target)) throw IOException("The thumbnail can't be kept.")
                    } finally {
                        part.delete()
                    }
                    target
                }
                403, 404 -> null
                else -> throw IOException("The server answered ${response.statusCode}.")
            }
        }
    }

    private fun encoded(id: String) = URLEncoder.encode(id, "UTF-8")

    private companion object {
        const val MEMORY_BYTES = 48 shl 20
    }
}
