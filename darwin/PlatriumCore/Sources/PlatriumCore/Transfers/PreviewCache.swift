import Foundation

/// Files fetched only to be looked at. Kept per version, so a new version is never shown as
/// the old one. It lives in Caches: the system may empty it, and so do we after a while.
public struct PreviewCache: Sendable {
    private let directory: URL

    public init(directory: URL = .cachesDirectory.appending(path: "Previews")) {
        self.directory = directory
    }

    /// The file for this version, if it is here.
    public func file(for entry: DriveEntry) -> URL? {
        guard let url = location(of: entry), FileManager.default.fileExists(atPath: url.path(percentEncoded: false)) else { return nil }
        try? FileManager.default.setAttributes([.modificationDate: Date()], ofItemAtPath: url.deletingLastPathComponent().path(percentEncoded: false))
        return url
    }

    public func download(_ entry: DriveEntry, with transfers: FileTransfers, progress: Progress) async throws -> URL {
        if let url = file(for: entry) { return url }
        guard let target = location(of: entry) else { throw CocoaError(.fileReadInvalidFileName) }
        let folder = target.deletingLastPathComponent()
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let (temporary, _) = try await transfers.download(fileId: entry.id, versionId: entry.versionId, into: folder, progress: progress)
        do {
            try Task.checkCancellation()
            // It gets its real name once complete, because the name is how a viewer knows the type.
            try? FileManager.default.removeItem(at: target)
            try FileManager.default.moveItem(at: temporary, to: target)
        } catch {
            try? FileManager.default.removeItem(at: temporary)
            throw error
        }
        return target
    }

    /// Deletes what nobody looked at for `age` seconds. Zero deletes everything.
    public func prune(olderThan age: TimeInterval) {
        let folders = (try? FileManager.default.contentsOfDirectory(at: directory, includingPropertiesForKeys: [.contentModificationDateKey])) ?? []
        for folder in folders {
            let date = (try? folder.resourceValues(forKeys: [.contentModificationDateKey]))?.contentModificationDate ?? .distantPast
            if -date.timeIntervalSinceNow >= age { try? FileManager.default.removeItem(at: folder) }
        }
    }

    private func location(of entry: DriveEntry) -> URL? {
        guard let version = entry.versionId, Self.isName(version), Self.isName(entry.name) else { return nil }
        return directory.appending(path: version).appending(path: entry.name)
    }

    /// Both come from the server and must not point outside the cache.
    private static func isName(_ name: String) -> Bool {
        !name.isEmpty && name != "." && name != ".." && !name.contains("/") && !name.contains("\0")
    }
}
