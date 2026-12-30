import Foundation

/// A file or folder as the lists show it, whichever query it came from.
public struct DriveEntry: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    /// Nil for a drive's root.
    public var parentId: String?
    public var name: String
    public var isFolder: Bool
    public var mimeType: String?
    /// Nil for folders.
    public var size: Int64?
    public var createdAt: Date?
    public var updatedAt: Date?
    /// The file's current version. Nil for folders.
    public var versionId: String?
    /// Whether the storage is still taking in a file that was just uploaded, so that opening it has to wait.
    public var isProcessing: Bool
    /// Whether the current version has a thumbnail.
    public var hasThumbnail: Bool
    /// What the signed-in user may do with it (see `Capability`).
    public var capabilities: [String]
    /// The role it was shared with, in "Shared with me".
    public var sharedRole: String?
    /// A folder's color, the same for everyone.
    public var color: ItemColor?
    /// How confidential it is, whether because of its own tag or of a folder above.
    public var confidentiality: ConfidentialityTag?
    /// The tag set on the item itself.
    public var ownTagId: String?
    /// Why it is in a list of recent items.
    public var activity: Activity?

    public struct Activity: Hashable, Codable, Sendable {
        public enum Kind: String, Codable, Sendable { case opened, edited, shared }

        public var kind: Kind
        public var at: Date

        public init(_ kind: Kind, at: Date) {
            self.kind = kind
            self.at = at
        }
    }

    public init(
        id: String, parentId: String?, name: String, isFolder: Bool, mimeType: String? = nil, size: Int64? = nil,
        createdAt: Date? = nil, updatedAt: Date? = nil, versionId: String? = nil, isProcessing: Bool = false, hasThumbnail: Bool = false, capabilities: [String] = [], sharedRole: String? = nil,
        color: ItemColor? = nil, confidentiality: ConfidentialityTag? = nil, ownTagId: String? = nil, activity: Activity? = nil
    ) {
        self.id = id
        self.parentId = parentId
        self.name = name
        self.isFolder = isFolder
        self.mimeType = mimeType
        self.size = size
        self.createdAt = createdAt
        self.updatedAt = updatedAt
        self.versionId = versionId
        self.isProcessing = isProcessing
        self.hasThumbnail = hasThumbnail
        self.capabilities = capabilities
        self.sharedRole = sharedRole
        self.color = color
        self.confidentiality = confidentiality
        self.ownTagId = ownTagId
        self.activity = activity
    }

    /// The version whose thumbnail to show, if there is one.
    public var thumbnailVersion: String? { hasThumbnail ? versionId : nil }
    /// Whether it can get a color. A drive never can.
    public var canColor: Bool { isFolder && parentId != nil && capabilities.can(Capability.edit) }
    /// Whether it can go to the trash. A drive never can.
    public var canTrash: Bool { parentId != nil && capabilities.can(Capability.trash) }

    // Tables sort by non-optional values.
    public var sortableSize: Int64 { size ?? 0 }
    public var sortableDate: Date { updatedAt ?? .distantPast }
}

public struct DriveEntryPage: Sendable {
    public var entries: [DriveEntry]
    /// Nil on the last page.
    public var nextCursor: String?
}

/// Something in a drive's trash. Its `entry` only allows restoring it, and deleting it for good.
public struct TrashedEntry: Identifiable, Hashable, Sendable {
    public var entry: DriveEntry
    public var trashedAt: Date?
    /// When the server deletes it for good.
    public var purgeAfter: Date?

    public var id: String { entry.id }

    public init(entry: DriveEntry, trashedAt: Date? = nil, purgeAfter: Date? = nil) {
        self.entry = entry
        self.trashedAt = trashedAt
        self.purgeAfter = purgeAfter
    }

    /// How long it can still be restored, such as "12 days left".
    public func timeLeft(now: Date = Date()) -> String? {
        guard let purgeAfter else { return nil }
        let days = purgeAfter.timeIntervalSince(now) / 86_400
        if days < 1 { return "Less than a day left" }
        // Rounded up, so that something just deleted has all of its days.
        return days == 1 ? "1 day left" : "\(Int(days.rounded(.up))) days left"
    }
}

/// One saved upload of a file. Its contents never change.
public struct FileVersion: Identifiable, Hashable, Sendable {
    public var id: String
    /// A label somebody gave it.
    public var name: String?
    public var size: Int64
    public var createdAt: Date?
    /// Whether it is what the file shows now.
    public var isCurrent: Bool
    /// Whether the save after it was made without knowing about it.
    public var isReplacedUnseen: Bool

    public init(id: String, name: String? = nil, size: Int64, createdAt: Date? = nil, isCurrent: Bool = false, isReplacedUnseen: Bool = false) {
        self.id = id
        self.name = name
        self.size = size
        self.createdAt = createdAt
        self.isCurrent = isCurrent
        self.isReplacedUnseen = isReplacedUnseen
    }
}

/// Where a list of entries comes from.
public enum DriveEntrySource: Hashable, Sendable {
    case folder(id: String)
    case sharedWithMe
    /// The files the user opened or edited, the latest first.
    case recent
}

/// Everything the info sheet shows about an item.
public struct DriveEntryDetails: Sendable {
    public struct Drive: Sendable {
        public var isShared: Bool
        public var storage: DriveStorage
    }

    public struct Folder: Hashable, Sendable {
        public var id: String
        public var name: String

        public init(id: String, name: String) {
            self.id = id
            self.name = name
        }
    }

    public var entry: DriveEntry
    /// The folders above the item, outermost first, as the server lets the user see them.
    public var path: [Folder]
    /// Nil for folders.
    public var versionCount: Int?
    /// The label of the current version, if it has one.
    public var versionName: String?
    /// Set for a drive's root.
    public var drive: Drive?
}

public enum DriveName {
    /// The name to send, or nil when there is nothing to save.
    public static func normalized(_ input: String, replacing current: String = "") -> String? {
        let name = input.trimmingCharacters(in: .whitespacesAndNewlines)
        return name.isEmpty || name == current ? nil : name
    }

    /// "Report copy.pdf", then "Report copy 2.pdf": a name nothing in `taken` has.
    public static func copy(of name: String, avoiding taken: Set<String>) -> String {
        unused(name, taken: taken, first: " copy") { " copy \($0)" }
    }

    /// The name itself if it is free, then "Report 2.pdf".
    public static func unique(_ name: String, avoiding taken: Set<String>) -> String {
        taken.contains(name) ? unused(name, taken: taken, first: " 2") { " \($0 + 1)" } : name
    }

    private static func unused(_ name: String, taken: Set<String>, first: String, next: (Int) -> String) -> String {
        let ext = (name as NSString).pathExtension
        // ".gitignore" has no extension, and "v1.2 notes" isn't one.
        let hasExtension = !ext.isEmpty && !ext.contains(" ") && name.count > ext.count + 1
        let base = hasExtension ? (name as NSString).deletingPathExtension : name
        func build(_ suffix: String) -> String { base + suffix + (hasExtension ? "." + ext : "") }
        var candidate = build(first)
        var n = 2
        while taken.contains(candidate) {
            candidate = build(next(n))
            n += 1
        }
        return candidate
    }
}
