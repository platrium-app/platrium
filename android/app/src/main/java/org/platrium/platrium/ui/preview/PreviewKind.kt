package org.platrium.platrium.ui.preview

/** The files the app shows itself. Any other goes to an app that knows it. */
enum class PreviewKind {
    IMAGE, PDF, TEXT,

    /** Video and audio, played while it downloads. */
    MEDIA;

    companion object {
        fun of(name: String, mimeType: String?): PreviewKind? {
            val mime = mimeType.orEmpty().substringBefore(';').trim().lowercase()
            val extension = name.substringAfterLast('.', "").lowercase()
            return when {
                mime == "image/svg+xml" || extension == "svg" -> null
                mime in IMAGE_TYPES || (mime.isGeneric && extension in IMAGE_EXTENSIONS) -> IMAGE
                mime == "application/pdf" || (mime.isGeneric && extension == "pdf") -> PDF
                mime.startsWith("video/") || mime.startsWith("audio/") || (mime.isGeneric && extension in MEDIA_EXTENSIONS) -> MEDIA
                mime.startsWith("text/") || mime in TEXT_TYPES || (mime.isGeneric && extension in TEXT_EXTENSIONS) -> TEXT
                else -> null
            }
        }

        private val String.isGeneric get() = isEmpty() || this == "application/octet-stream"

        private val IMAGE_TYPES = setOf("image/jpeg", "image/png", "image/gif", "image/webp", "image/bmp", "image/heic", "image/heif", "image/avif")
        private val IMAGE_EXTENSIONS = setOf("jpg", "jpeg", "png", "gif", "webp", "bmp", "heic", "heif", "avif")
        private val MEDIA_EXTENSIONS = setOf("mp4", "m4v", "mov", "mkv", "webm", "3gp", "mp3", "m4a", "aac", "wav", "flac", "ogg", "opus")
        private val TEXT_TYPES = setOf(
            "application/json", "application/xml", "application/javascript", "application/x-sh", "application/yaml",
            "application/x-yaml", "application/toml", "application/sql",
        )
        private val TEXT_EXTENSIONS = setOf(
            "txt", "md", "json", "xml", "yml", "yaml", "toml", "csv", "log", "ini", "conf", "sh", "sql", "html", "css",
            "js", "ts", "kt", "java", "swift", "go", "rs", "py", "rb", "c", "h", "cpp", "gradle",
        )
    }
}
