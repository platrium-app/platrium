package org.platrium.platrium.ui.preview

import android.graphics.Bitmap
import android.graphics.ImageDecoder
import android.graphics.drawable.AnimatedImageDrawable
import android.graphics.drawable.Drawable
import android.graphics.pdf.PdfRenderer
import android.os.ParcelFileDescriptor
import android.widget.ImageView
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.rememberTransformableState
import androidx.compose.foundation.gestures.transformable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import org.platrium.platrium.R
import org.platrium.platrium.ui.common.LoadingBox

/** Larger pictures are decoded smaller: no screen shows more, and the graphics chip may refuse them. */
private const val MAX_IMAGE_SIDE = 4096
private const val MAX_ZOOM = 8f

@Composable
fun ImagePreview(file: File, name: String, onBroken: () -> Unit) {
    var drawable by remember(file) { mutableStateOf<Drawable?>(null) }
    LaunchedEffect(file) {
        try {
            drawable = withContext(Dispatchers.IO) {
                ImageDecoder.decodeDrawable(ImageDecoder.createSource(file)) { decoder, info, _ ->
                    val side = maxOf(info.size.width, info.size.height)
                    if (side > MAX_IMAGE_SIDE) decoder.setTargetSampleSize((side + MAX_IMAGE_SIDE - 1) / MAX_IMAGE_SIDE)
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            onBroken()
        }
    }
    val shown = drawable ?: return LoadingBox()

    var scale by remember { mutableFloatStateOf(1f) }
    var offset by remember { mutableStateOf(Offset.Zero) }
    var size by remember { mutableStateOf(IntSize.Zero) }
    fun zoom(to: Float, move: Offset = Offset.Zero) {
        scale = to.coerceIn(1f, MAX_ZOOM)
        // Never drag the picture off the screen.
        val x = size.width * (scale - 1) / 2
        val y = size.height * (scale - 1) / 2
        offset = Offset((offset.x + move.x).coerceIn(-x, x), (offset.y + move.y).coerceIn(-y, y))
    }
    val gestures = rememberTransformableState { zoomChange, panChange, _ -> zoom(scale * zoomChange, panChange) }
    Box(
        Modifier.fillMaxSize().clipToBounds().onSizeChanged { size = it }
            .pointerInput(Unit) { detectTapGestures(onDoubleTap = { zoom(if (scale > 1f) 1f else 3f) }) }
            .transformable(gestures),
    ) {
        AndroidView(
            factory = { ImageView(it).apply { scaleType = ImageView.ScaleType.FIT_CENTER } },
            update = {
                it.contentDescription = name
                it.setImageDrawable(shown)
                (shown as? AnimatedImageDrawable)?.start()
            },
            modifier = Modifier.fillMaxSize().graphicsLayer {
                scaleX = scale
                scaleY = scale
                translationX = offset.x
                translationY = offset.y
            },
        )
    }
}

/** An open document. The renderer draws one page at a time and must not be closed meanwhile. */
private class PdfPages(file: File) {
    private val renderer = PdfRenderer(ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY))
    private val lock = Mutex()

    /** Width divided by height, for each page. */
    val shapes: List<Float> = List(renderer.pageCount) { i -> renderer.openPage(i).use { it.width.toFloat() / it.height } }

    suspend fun draw(index: Int, width: Int): Bitmap = withContext(Dispatchers.IO) {
        lock.withLock {
            renderer.openPage(index).use { page ->
                val height = (width / shapes[index]).toInt().coerceAtLeast(1)
                Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888).also {
                    it.eraseColor(android.graphics.Color.WHITE)
                    page.render(it, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                }
            }
        }
    }

    fun close() {
        CoroutineScope(SupervisorJob() + Dispatchers.IO).launch { lock.withLock { renderer.close() } }
    }
}

@Composable
fun PdfPreview(file: File, onBroken: () -> Unit) {
    var pages by remember(file) { mutableStateOf<PdfPages?>(null) }
    LaunchedEffect(file) {
        try {
            pages = withContext(Dispatchers.IO) { PdfPages(file) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // Damaged, or protected with a password.
            onBroken()
        }
    }
    val open = pages ?: return LoadingBox()
    DisposableEffect(open) { onDispose { open.close() } }

    var scale by remember { mutableFloatStateOf(1f) }
    val pinch = rememberTransformableState { zoomChange, _, _ -> scale = (scale * zoomChange).coerceIn(1f, 4f) }
    BoxWithConstraints(Modifier.fillMaxSize().transformable(pinch, canPan = { false })) {
        val width = maxWidth * scale
        val pixels = with(LocalDensity.current) { maxWidth.roundToPx() } * if (scale > 1.5f) 2 else 1
        Box(Modifier.fillMaxSize().horizontalScroll(rememberScrollState())) {
            LazyColumn(Modifier.width(width).fillMaxHeight(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                itemsIndexed(open.shapes) { index, shape ->
                    val bitmap by produceState<Bitmap?>(null, open, index, pixels) {
                        value = try {
                            open.draw(index, pixels)
                        } catch (e: CancellationException) {
                            throw e
                        } catch (_: Exception) {
                            null
                        }
                    }
                    val label = stringResource(R.string.page_of, index + 1, open.shapes.size)
                    val page = Modifier.fillMaxWidth().aspectRatio(shape).background(Color.White)
                    bitmap?.let { Image(it.asImageBitmap(), label, page) } ?: Box(page)
                }
            }
        }
    }
}

private const val MAX_TEXT_BYTES = 1024 * 1024

@Composable
fun TextPreview(file: File, onBroken: () -> Unit) {
    var lines by remember(file) { mutableStateOf<List<String>?>(null) }
    val cut = remember(file) { file.length() > MAX_TEXT_BYTES }
    LaunchedEffect(file) {
        try {
            lines = withContext(Dispatchers.IO) {
                file.inputStream().use { input ->
                    val buffer = ByteArray(minOf(file.length(), MAX_TEXT_BYTES.toLong()).toInt())
                    var read = 0
                    while (read < buffer.size) {
                        val count = input.read(buffer, read, buffer.size - read)
                        if (count < 0) break
                        read += count
                    }
                    String(buffer, 0, read).lines()
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            onBroken()
        }
    }
    val shown = lines ?: return LoadingBox()
    SelectionContainer {
        LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(16.dp)) {
            items(shown) { Text(it, style = MaterialTheme.typography.bodyMedium, fontFamily = FontFamily.Monospace) }
            if (cut) {
                item {
                    Text(stringResource(R.string.text_cut), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            }
        }
    }
}
