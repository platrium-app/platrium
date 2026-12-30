package org.platrium.platrium.ui.common

import android.icu.text.RelativeDateTimeFormatter
import android.icu.text.RelativeDateTimeFormatter.Direction
import android.icu.text.RelativeDateTimeFormatter.RelativeUnit
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.time.Duration
import java.time.Instant
import org.platrium.platrium.R
import org.platrium.platrium.data.files.Activity
import org.platrium.platrium.data.files.ConfidentialityTag
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.ItemColor
import org.platrium.platrium.data.files.instantOf

/** Between light and dark, so that they can be seen on both. */
val ItemColor.color: Color
    get() = when (this) {
        ItemColor.RED -> Color(0xFFE5484D)
        ItemColor.ORANGE -> Color(0xFFEF7A1A)
        ItemColor.YELLOW -> Color(0xFFD9A406)
        ItemColor.GREEN -> Color(0xFF30A46C)
        ItemColor.TEAL -> Color(0xFF12A594)
        ItemColor.BLUE -> Color(0xFF3E7BFA)
        ItemColor.PURPLE -> Color(0xFF8E4EC6)
        ItemColor.PINK -> Color(0xFFE0569B)
        ItemColor.GRAY -> Color(0xFF85888E)
    }

val ItemColor.label: Int
    get() = when (this) {
        ItemColor.RED -> R.string.color_red
        ItemColor.ORANGE -> R.string.color_orange
        ItemColor.YELLOW -> R.string.color_yellow
        ItemColor.GREEN -> R.string.color_green
        ItemColor.TEAL -> R.string.color_teal
        ItemColor.BLUE -> R.string.color_blue
        ItemColor.PURPLE -> R.string.color_purple
        ItemColor.PINK -> R.string.color_pink
        ItemColor.GRAY -> R.string.color_gray
    }

/** The color of an item's icon. */
val DriveItem.tint: Color
    @Composable get() = when {
        isFolder -> color?.color ?: MaterialTheme.colorScheme.primary
        else -> FileKind.of(name, mimeType).color.color
    }

/** How confidential something is, in a few letters. */
@Composable
fun TagBadge(tag: ConfidentialityTag, modifier: Modifier = Modifier) {
    val description = stringResource(R.string.confidentiality_is, tag.name)
    Surface(
        modifier.semantics { contentDescription = description }, shape = CircleShape,
        color = (tag.color ?: ItemColor.GRAY).color.copy(alpha = 0.25f), contentColor = MaterialTheme.colorScheme.onSurface,
    ) {
        Text(
            tag.name, Modifier.widthIn(max = 140.dp).padding(horizontal = 8.dp, vertical = 1.dp),
            style = MaterialTheme.typography.labelSmall, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
    }
}

/** Says that the storage is still taking in a file that was just uploaded. */
@Composable
fun ProcessingText() = Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
    CircularProgressIndicator(Modifier.size(12.dp), strokeWidth = 1.5.dp)
    Text(
        stringResource(R.string.processing), maxLines = 1,
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
}

/** "Edited 5 minutes ago". */
@Composable
fun Activity.text(): String = stringResource(
    when (kind) {
        Activity.Kind.OPENED -> R.string.activity_opened
        Activity.Kind.EDITED -> R.string.activity_edited
    },
    formatAgo(at),
)

/** "5 minutes ago", or the date if that was more than a week ago. */
@Composable
private fun formatAgo(iso: String): String {
    val since = Duration.between(instantOf(iso), Instant.now())
    val (count, unit) = when {
        since.toMinutes() < 1 -> return stringResource(R.string.just_now)
        since.toHours() < 1 -> since.toMinutes() to RelativeUnit.MINUTES
        since.toDays() < 1 -> since.toHours() to RelativeUnit.HOURS
        since.toDays() < 7 -> since.toDays() to RelativeUnit.DAYS
        else -> return formatDate(iso)
    }
    return RelativeDateTimeFormatter.getInstance().format(count.toDouble(), Direction.LAST, unit)
}
