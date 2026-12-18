import CryptoKit
import FileProvider
import Foundation
import UniformTypeIdentifiers

/// A file or folder as Finder and Files see it.
public final class FileProviderItem: NSObject, NSFileProviderItem, @unchecked Sendable {
    public let itemIdentifier: NSFileProviderItemIdentifier
    public let parentItemIdentifier: NSFileProviderItemIdentifier
    public let filename: String
    public let contentType: UTType
    public let documentSize: NSNumber?
    public let creationDate: Date?
    public let contentModificationDate: Date?
    public let capabilities: NSFileProviderItemCapabilities
    public let itemVersion: NSFileProviderItemVersion

    /// The top of the domain. It only holds the drives.
    public static let root = FileProviderItem()

    private override init() {
        itemIdentifier = .rootContainer
        parentItemIdentifier = .rootContainer
        filename = "Platrium"
        contentType = .folder
        documentSize = nil
        creationDate = nil
        contentModificationDate = nil
        capabilities = [.allowsReading]
        itemVersion = NSFileProviderItemVersion(contentVersion: Data("root".utf8), metadataVersion: Data("root".utf8))
    }

    public init(_ entry: DriveEntry) {
        itemIdentifier = NSFileProviderItemIdentifier(entry.id)
        parentItemIdentifier = entry.parentId.map { NSFileProviderItemIdentifier($0) } ?? .rootContainer
        filename = entry.name
        contentType = Self.contentType(of: entry)
        // The system does not show a file that has no size, so never leave it out.
        documentSize = entry.isFolder ? nil : NSNumber(value: entry.size ?? 0)
        creationDate = entry.createdAt
        contentModificationDate = entry.isDriveRoot ? nil : entry.updatedAt
        capabilities = entry.systemCapabilities
        itemVersion = NSFileProviderItemVersion(
            contentVersion: Data((entry.versionId ?? "folder").utf8),
            metadataVersion: entry.metadataVersion
        )
    }

    private static func contentType(of entry: DriveEntry) -> UTType {
        if entry.isFolder { return .folder }
        if let mime = entry.mimeType, let type = UTType(mimeType: mime) { return type }
        return UTType(filenameExtension: (entry.name as NSString).pathExtension) ?? .data
    }

}

extension DriveEntry {
    var isDriveRoot: Bool { isFolder && parentId == nil }

    /// Only what the server would let the user do, so Finder and Files don't offer the rest.
    var systemCapabilities: NSFileProviderItemCapabilities {
        var result: NSFileProviderItemCapabilities = []
        if isFolder {
            result.insert(.allowsContentEnumerating)
            if capabilities.can(Capability.create) { result.insert(.allowsAddingSubItems) }
            // A drive is renamed and deleted in the app, not here.
            if isDriveRoot { return result }
        } else {
            if capabilities.can(Capability.download) { result.insert(.allowsReading) }
            if capabilities.can(Capability.edit) { result.insert(.allowsWriting) }
        }
        if capabilities.can(Capability.edit) { result.insert(.allowsRenaming) }
        if capabilities.can(Capability.move) { result.insert(.allowsReparenting) }
        if capabilities.can(Capability.delete) { result.insert(.allowsDeleting) }
        return result
    }

    /// Changes whenever something the system shows about the item does. That includes
    /// the user's capabilities, which can change without touching the item itself.
    var metadataVersion: Data {
        // The server reports a drive's dates differently depending on the query.
        let date = isDriveRoot ? "" : updatedAt.map { String($0.timeIntervalSince1970) } ?? ""
        let parts = [name, parentId ?? "", date, String(systemCapabilities.rawValue)]
        // The system allows 128 bytes; a name can be longer.
        return Data(SHA256.hash(data: Data(parts.joined(separator: "\u{0}").utf8)))
    }

    /// Both versions in one value, to tell whether an item changed.
    var syncFingerprint: String { (versionId ?? "") + "|" + metadataVersion.base64EncodedString() }
}
