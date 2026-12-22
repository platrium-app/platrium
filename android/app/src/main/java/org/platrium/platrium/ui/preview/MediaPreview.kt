package org.platrium.platrium.ui.preview

import android.net.Uri
import androidx.annotation.OptIn
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.compose.LifecycleStartEffect
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.BaseDataSource
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.DefaultDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.ProgressiveMediaSource
import androidx.media3.ui.PlayerView
import org.platrium.platrium.core.transfer.RangeReader

/** Gives the player the parts of a file it asks for, straight from the server. */
@OptIn(UnstableApi::class)
private class RangeDataSource(private val reader: RangeReader) : BaseDataSource(true) {
    private var uri: Uri? = null
    private var position = 0L
    private var left = 0L

    override fun open(dataSpec: DataSpec): Long {
        transferInitializing(dataSpec)
        uri = dataSpec.uri
        position = dataSpec.position
        val available = (reader.size - position).coerceAtLeast(0)
        left = if (dataSpec.length == C.LENGTH_UNSET.toLong()) available else minOf(dataSpec.length, available)
        transferStarted(dataSpec)
        return left
    }

    override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
        if (length == 0) return 0
        if (left <= 0) return C.RESULT_END_OF_INPUT
        val count = reader.read(position, buffer, offset, minOf(length.toLong(), left).toInt())
        if (count == 0) return C.RESULT_END_OF_INPUT
        position += count
        left -= count
        bytesTransferred(count)
        return count
    }

    override fun getUri(): Uri? = uri

    override fun close() {
        if (uri == null) return
        uri = null
        transferEnded()
    }
}

/** Plays video and audio. */
@OptIn(UnstableApi::class)
@Composable
fun MediaPreview(content: PreviewContent, onBroken: () -> Unit) {
    val context = LocalContext.current
    val broken by rememberUpdatedState(onBroken)
    var position by rememberSaveable { mutableLongStateOf(0L) }

    val player = remember(content) {
        val (uri, sources) = when (content) {
            is PreviewContent.Local -> Uri.fromFile(content.file) to DefaultDataSource.Factory(context)
            is PreviewContent.Stream -> Uri.parse("platrium:stream") to DataSource.Factory { RangeDataSource(content.reader) }
        }
        ExoPlayer.Builder(context)
            // Other apps' sound stops, and playing stops when headphones are unplugged.
            .setAudioAttributes(AudioAttributes.DEFAULT, true)
            .setHandleAudioBecomingNoisy(true)
            .build().apply {
                addListener(object : Player.Listener {
                    override fun onPlayerError(error: PlaybackException) = broken()
                })
                setMediaSource(ProgressiveMediaSource.Factory(sources).createMediaSource(MediaItem.fromUri(uri)), position)
                playWhenReady = true
                prepare()
            }
    }
    DisposableEffect(player) {
        onDispose {
            position = player.currentPosition
            player.release()
        }
    }
    LifecycleStartEffect(player) {
        onStopOrDispose {
            position = player.currentPosition
            player.pause()
        }
    }
    AndroidView(
        factory = { PlayerView(it).apply { keepScreenOn = true } },
        update = { it.player = player },
        onRelease = { it.player = null },
        modifier = Modifier.fillMaxSize(),
    )
}
