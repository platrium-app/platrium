package org.platrium.platrium.ui.common

import androidx.compose.foundation.Image
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import kotlinx.coroutines.CancellationException
import org.platrium.platrium.core.network.Thumbnails
import org.platrium.platrium.data.files.DriveItem

/** Those of the account that is shown. */
val LocalThumbnails = staticCompositionLocalOf<Thumbnails?> { null }

/** The thumbnail of a file: null until it is there, or if there is none. */
@Composable
fun thumbnailOf(item: DriveItem): ImageBitmap? {
    val thumbnails = LocalThumbnails.current
    val bitmap by produceState(thumbnails?.shown(item), thumbnails, item.thumbnailVersion) {
        value = thumbnails?.shown(item)
        if (value != null) return@produceState
        value = try {
            thumbnails?.bitmap(item)
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            null // Without a connection the icon stays.
        }
    }
    return bitmap?.asImageBitmap()
}

/** A thumbnail that fills its place. A document keeps its top, where the title is. */
@Composable
fun ItemPicture(item: DriveItem, picture: ImageBitmap, modifier: Modifier = Modifier) {
    Image(
        picture, contentDescription = null, modifier, contentScale = ContentScale.Crop,
        alignment = if (item.mimeType == "application/pdf") Alignment.TopCenter else Alignment.Center,
    )
}
