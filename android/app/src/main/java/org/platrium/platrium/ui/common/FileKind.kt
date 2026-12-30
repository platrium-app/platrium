package org.platrium.platrium.ui.common

import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.Article
import androidx.compose.material.icons.automirrored.outlined.InsertDriveFile
import androidx.compose.material.icons.outlined.AudioFile
import androidx.compose.material.icons.outlined.Code
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.FolderZip
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.PictureAsPdf
import androidx.compose.material.icons.outlined.Slideshow
import androidx.compose.material.icons.outlined.TableChart
import androidx.compose.material.icons.outlined.VideoFile
import androidx.compose.ui.graphics.vector.ImageVector
import org.platrium.platrium.data.files.DriveItem
import org.platrium.platrium.data.files.ItemColor

/**
 * The icon and color of a kind of file. They are the same as on the web. The first match counts,
 * so a kind comes before others whose types contain its words.
 */
enum class FileKind(val icon: ImageVector, val color: ItemColor, extensions: String, private vararg val mimeTypes: String) {
    IMAGE(Icons.Outlined.Image, ItemColor.PURPLE, "png jpg jpeg gif webp svg bmp ico heic heif avif tif tiff", "image/"),
    VIDEO(Icons.Outlined.VideoFile, ItemColor.PINK, "mp4 webm mkv mov avi m4v", "video/"),
    AUDIO(Icons.Outlined.AudioFile, ItemColor.ORANGE, "mp3 wav ogg flac m4a aac", "audio/"),
    PDF(Icons.Outlined.PictureAsPdf, ItemColor.RED, "pdf", "pdf"),
    SPREADSHEET(Icons.Outlined.TableChart, ItemColor.GREEN, "xls xlsx ods csv tsv numbers", "spreadsheet", "excel", "csv"),
    PRESENTATION(Icons.Outlined.Slideshow, ItemColor.YELLOW, "ppt pptx odp key", "presentation", "powerpoint"),
    DOCUMENT(Icons.Outlined.Description, ItemColor.BLUE, "doc docx odt rtf pages", "word", "opendocument.text", "rtf"),
    ARCHIVE(Icons.Outlined.FolderZip, ItemColor.ORANGE, "zip tar gz rar 7z bz2 xz", "zip", "x-tar", "compressed", "archive"),
    CODE(
        Icons.Outlined.Code, ItemColor.TEAL,
        "js ts tsx jsx rs go py c cpp h java rb sh swift kt html css json xml yaml yml toml sql",
        "json", "javascript", "typescript", "xml", "html", "css",
    ),
    TEXT(Icons.AutoMirrored.Outlined.Article, ItemColor.GRAY, "txt md log", "text/"),
    OTHER(Icons.AutoMirrored.Outlined.InsertDriveFile, ItemColor.GRAY, "");

    private val extensions = extensions.split(' ').toSet()

    companion object {
        /**
         * The extension says more than the type, which comes from the first bytes: a Word
         * document starts like any other zip file.
         */
        fun of(name: String, mimeType: String?): FileKind {
            val extension = name.substringAfterLast('.', "").lowercase()
            val type = mimeType.orEmpty().lowercase()
            return entries.firstOrNull { extension.isNotEmpty() && extension in it.extensions }
                ?: entries.firstOrNull { kind -> kind.mimeTypes.any { it in type } }
                ?: OTHER
        }
    }
}

val DriveItem.icon: ImageVector get() = if (isFolder) Icons.Outlined.Folder else FileKind.of(name, mimeType).icon
