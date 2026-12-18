import PlatriumCore
import SwiftUI
import UniformTypeIdentifiers

extension DriveEntry {
    var systemImage: String { isFolder ? "folder.fill" : MimeTypeIcon.systemImageName(for: mimeType) }
    var tint: Color { isFolder ? .blue : MimeTypeIcon.color(for: mimeType) }

    var modifiedText: String { updatedAt?.formatted(date: .abbreviated, time: .omitted) ?? "--" }
    var sizeText: String { size?.formatted(.byteCount(style: .file)) ?? "--" }

    /// "PDF document", as the system names the type.
    var kindText: String {
        if isFolder { return SharingFormat.isDriveRoot(parentId: parentId) ? "Drive" : "Folder" }
        let byMime = mimeType.flatMap { UTType(mimeType: $0) }
        let type = byMime == nil || byMime == .data ? UTType(filenameExtension: (name as NSString).pathExtension) : byMime
        return type?.localizedDescription ?? "File"
    }

    var shareTarget: ShareTarget {
        ShareTarget(id: id, name: name, isFolder: isFolder, parentId: parentId)
    }
}
