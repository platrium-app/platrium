package org.platrium.platrium.core

import com.apollographql.apollo.api.http.HttpRequest
import com.apollographql.apollo.api.http.HttpResponse
import com.apollographql.apollo.network.http.HttpEngine
import kotlinx.coroutines.test.runTest
import okio.Buffer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.platrium.platrium.core.network.Thumbnails
import org.platrium.platrium.file

class ThumbnailsTest {
    @get:Rule
    val folder = TemporaryFolder()

    private class FakeServer(var status: Int = 200) : HttpEngine {
        val requests = mutableListOf<HttpRequest>()
        override suspend fun execute(request: HttpRequest): HttpResponse {
            requests += request
            return HttpResponse.Builder(status).body(Buffer().writeUtf8("picture")).build()
        }
    }

    private fun thumbnails(server: FakeServer) = Thumbnails("https://files.example/api", folder.root, server) { "secret" }
    private val photo = file("a b").copy(hasThumbnail = true)

    @Test
    fun asksOnceForAVersion() = runTest {
        val server = FakeServer()
        assertEquals("picture", thumbnails(server).file(photo)?.readText())
        // Another run of the app has it from the disk.
        assertEquals("picture", thumbnails(server).file(photo)?.readText())
        val request = server.requests.single()
        assertEquals("https://files.example/api/files/thumbnail?file_id=a+b&version_id=v-a+b", request.url)
        assertEquals("Bearer secret", request.headers.single { it.name == "Authorization" }.value)

        thumbnails(server).file(photo.copy(versionId = "v2"))
        assertEquals(2, server.requests.size)
    }

    @Test
    fun filesWithoutOne() = runTest {
        val server = FakeServer(status = 404)
        assertNull(thumbnails(server).file(file("a")))
        assertTrue(server.requests.isEmpty())
        assertNull(thumbnails(server).file(photo))
        assertTrue(folder.root.listFiles().orEmpty().isEmpty())
    }
}
