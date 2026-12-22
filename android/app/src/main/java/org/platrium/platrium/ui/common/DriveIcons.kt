package org.platrium.platrium.ui.common

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.PathBuilder
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.unit.dp

// Material's icon library has no storage drive, so these are drawn on its 24 dp grid, with its 2 dp lines.

/** A storage drive. */
val DriveIcon: ImageVector by lazy { drive("Drive") {} }

/** A storage drive with a person on it, for one that belongs to a group. */
val SharedDriveIcon: ImageVector by lazy {
    drive("SharedDrive") {
        // Head and shoulders.
        moveTo(12f, 5.5f)
        arcToRelative(1.75f, 1.75f, 0f, true, true, 0f, 3.5f)
        arcToRelative(1.75f, 1.75f, 0f, true, true, 0f, -3.5f)
        close()
        moveTo(8.5f, 13f)
        verticalLineToRelative(-0.5f)
        curveToRelative(0f, -1.7f, 2.2f, -2.5f, 3.5f, -2.5f)
        reflectiveCurveToRelative(3.5f, 0.8f, 3.5f, 2.5f)
        verticalLineToRelative(0.5f)
        close()
    }
}

private fun drive(name: String, onIt: PathBuilder.() -> Unit): ImageVector =
    ImageVector.Builder(name, 24.dp, 24.dp, 24f, 24f).apply {
        path(stroke = SolidColor(Color.Black), strokeLineWidth = 2f, strokeLineJoin = StrokeJoin.Round) {
            moveTo(6f, 3f)
            horizontalLineToRelative(12f)
            arcToRelative(1f, 1f, 0f, false, true, 1f, 1f)
            verticalLineToRelative(16f)
            arcToRelative(1f, 1f, 0f, false, true, -1f, 1f)
            horizontalLineToRelative(-12f)
            arcToRelative(1f, 1f, 0f, false, true, -1f, -1f)
            verticalLineToRelative(-16f)
            arcToRelative(1f, 1f, 0f, false, true, 1f, -1f)
            close()
            moveTo(5f, 15.5f)
            horizontalLineToRelative(14f)
        }
        path(fill = SolidColor(Color.Black)) {
            // The light.
            moveTo(15.5f, 17.25f)
            arcToRelative(1f, 1f, 0f, true, true, 0f, 2f)
            arcToRelative(1f, 1f, 0f, true, true, 0f, -2f)
            close()
            onIt()
        }
    }.build()
