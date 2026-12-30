import SwiftUI

/// The icon and color of a kind of file. They are the same as on the web.
struct FileKind: Sendable {
    let systemImage: String
    let color: Color
    private let extensions: String
    private let mimeTypes: [String]

    private static let other = FileKind(systemImage: "doc.fill", color: .gray, extensions: "", mimeTypes: [])

    /// The first match counts, so a kind comes before others whose types contain its words.
    private static let all = [
        FileKind(systemImage: "photo.fill", color: .purple, extensions: "png jpg jpeg gif webp svg bmp ico heic heif avif tif tiff", mimeTypes: ["image/"]),
        FileKind(systemImage: "play.rectangle.fill", color: .pink, extensions: "mp4 webm mkv mov avi m4v", mimeTypes: ["video/"]),
        FileKind(systemImage: "waveform", color: .orange, extensions: "mp3 wav ogg flac m4a aac", mimeTypes: ["audio/"]),
        FileKind(systemImage: "doc.richtext.fill", color: .red, extensions: "pdf", mimeTypes: ["pdf"]),
        FileKind(systemImage: "tablecells.fill", color: .green, extensions: "xls xlsx ods csv tsv numbers", mimeTypes: ["spreadsheet", "excel", "csv"]),
        FileKind(systemImage: "chart.bar.doc.horizontal.fill", color: .yellow, extensions: "ppt pptx odp key", mimeTypes: ["presentation", "powerpoint"]),
        FileKind(systemImage: "doc.text.fill", color: .blue, extensions: "doc docx odt rtf pages", mimeTypes: ["word", "opendocument.text", "rtf"]),
        FileKind(systemImage: "doc.zipper", color: .orange, extensions: "zip tar gz rar 7z bz2 xz", mimeTypes: ["zip", "x-tar", "compressed", "archive"]),
        FileKind(
            systemImage: "curlybraces", color: .teal,
            extensions: "js ts tsx jsx rs go py c cpp h java rb sh swift kt html css json xml yaml yml toml sql",
            mimeTypes: ["json", "javascript", "typescript", "xml", "html", "css"]
        ),
        FileKind(systemImage: "doc.text.fill", color: .gray, extensions: "txt md log", mimeTypes: ["text/"]),
    ]

    private static let byExtension = Dictionary(
        all.flatMap { kind in kind.extensions.split(separator: " ").map { (String($0), kind) } }, uniquingKeysWith: { first, _ in first }
    )

    /// The extension says more than the type, which comes from the first bytes: a Word document
    /// starts like any other zip file.
    static func of(name: String, mimeType: String?) -> FileKind {
        if let kind = byExtension[(name as NSString).pathExtension.lowercased()] { return kind }
        guard let type = mimeType?.lowercased() else { return other }
        return all.first { $0.mimeTypes.contains { type.contains($0) } } ?? other
    }
}
