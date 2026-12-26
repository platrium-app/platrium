package org.platrium.platrium.ui.common

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.dp
import org.platrium.platrium.R
import org.platrium.platrium.data.files.DriveStorage

/**
 * How full a drive is: its files, and lighter its old versions. Nothing for a drive without a
 * limit. The numbers are always written next to it, so screen readers skip it.
 */
@Composable
fun StorageRing(storage: DriveStorage?, modifier: Modifier = Modifier) {
    val limit = storage?.limit ?: return
    val files by animateFloatAsState(share(storage.files, limit), label = "files")
    val all by animateFloatAsState(share(storage.files + storage.versions, limit), label = "all")
    val color = when (storage.level) {
        DriveStorage.Level.LOW -> Color(0xFF22A34A)
        DriveStorage.Level.MEDIUM -> Color(0xFFEAB308)
        DriveStorage.Level.HIGH -> Color(0xFFDC2626)
    }
    val track = MaterialTheme.colorScheme.outlineVariant
    Canvas(modifier.size(20.dp).clearAndSetSemantics {}) {
        val width = size.minDimension / 6
        fun arc(color: Color, share: Float) {
            // A round end would make a dot of nothing.
            if (share <= 0f) return
            drawArc(
                color, startAngle = -90f, sweepAngle = 360 * share, useCenter = false, topLeft = Offset(width / 2, width / 2),
                size = Size(size.width - width, size.height - width), style = Stroke(width, cap = StrokeCap.Round),
            )
        }
        arc(track, 1f)
        arc(color.copy(alpha = 0.45f), all)
        arc(color, files)
    }
}

private fun share(bytes: Long, limit: Long): Float = if (limit > 0) (bytes.toFloat() / limit).coerceIn(0f, 1f) else 1f

/** "6.0 GB of 10 GB used (60%)", or only what is used without a limit. */
@Composable
fun DriveStorage.text(): String {
    val limit = limit ?: return stringResource(R.string.storage_used, formatBytes(counted))
    return stringResource(R.string.storage_used_of, formatBytes(counted), formatBytes(limit), percent ?: 0)
}
