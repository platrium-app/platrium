import PlatriumCore
import SwiftUI
import UniformTypeIdentifiers

extension DriveEntry {
    var systemImage: String { isFolder ? "folder.fill" : FileKind.of(name: name, mimeType: mimeType).systemImage }
    var tint: Color { isFolder ? (color?.color ?? .blue) : FileKind.of(name: name, mimeType: mimeType).color }

    var modifiedText: String { updatedAt?.formatted(date: .abbreviated, time: .omitted) ?? "--" }
    var sizeText: String { size?.formatted(.byteCount(style: .file)) ?? "--" }

    /// "Edited 5 minutes ago", in the lists of recent items.
    var activityText: String? {
        guard let activity else { return nil }
        let verb = switch activity.kind {
        case .opened: "Opened"
        case .edited: "Edited"
        case .shared: "Shared"
        }
        // The server's clock may be a little ahead.
        return "\(verb) \(min(activity.at, .now).formatted(.relative(presentation: .named)))"
    }

    /// "PDF document", as the system names the type.
    var kindText: String {
        if isFolder { return SharingFormat.isDriveRoot(parentId: parentId) ? "Drive" : "Folder" }
        return contentType?.localizedDescription ?? "File"
    }

    var shareTarget: ShareTarget {
        ShareTarget(id: id, name: name, isFolder: isFolder, parentId: parentId)
    }
}
