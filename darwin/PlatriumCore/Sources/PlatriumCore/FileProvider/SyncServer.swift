import Foundation
import PlatriumSDK

/// What the sync of an account asks of its server. A protocol, so that tests can lose
/// answers and change things behind its back.
protocol SyncServer: Sendable {
    /// The drives, each with a token that stands for how it is now.
    func roots() async throws -> [SyncRoot]
    /// What changed in a drive since a token. Throws `SyncTokenExpired`.
    func changes(in rootId: String, since token: String) async throws -> SyncPage
    func children(of folderId: String, after cursor: String?) async throws -> DriveEntryPage
    func entry(id: String) async throws -> DriveEntry
    /// What is in the trash of a drive.
    func trash(of driveId: String) async throws -> [DriveEntry]

    func createFolder(in parentId: String, named name: String) async throws -> String
    func rename(id: String, to name: String) async throws
    func move(id: String, to parentId: String) async throws
    func moveToTrash(id: String) async throws
    func restore(id: String) async throws
    func deleteForever(id: String) async throws
    func upload(_ file: URL, named name: String, to parentId: String, progress: Progress) async throws -> SavedVersion
    /// Saves new contents of a file that were made from version `base`.
    func save(_ file: URL, to fileId: String, base: String?, failOnConflict: Bool, progress: Progress) async throws -> SavedVersion
}

struct SyncRoot: Sendable {
    var entry: DriveEntry
    /// The drive it is in, which is itself for a drive.
    var driveId: String
    var token: String
}

public struct SyncChange: Sendable {
    public var id: String
    /// Nil if the user can't reach it any more.
    public var entry: DriveEntry?
    /// Everything in this folder has to be listed again.
    public var relist = false
}

struct SyncPage: Sendable {
    var changes: [SyncChange]
    var next: String
    var more: Bool
}

struct SyncTokenExpired: Error {}

/// A Platrium server.
public struct RemoteSyncServer: SyncServer {
    let drives: DriveService
    let transfers: @Sendable () throws -> FileTransfers
    let feed: ChangeFeed

    public init(drives: DriveService, feed: ChangeFeed, transfers: @escaping @Sendable () throws -> FileTransfers) {
        self.drives = drives
        self.feed = feed
        self.transfers = transfers
    }

    func roots() async throws -> [SyncRoot] { try await feed.drives() }
    func changes(in rootId: String, since token: String) async throws -> SyncPage { try await feed.changes(in: rootId, since: token) }
    func children(of folderId: String, after cursor: String?) async throws -> DriveEntryPage {
        try await drives.entries(in: .folder(id: folderId), after: cursor, pageSize: 200)
    }
    func entry(id: String) async throws -> DriveEntry { try await drives.entry(id: id) }
    func trash(of driveId: String) async throws -> [DriveEntry] { try await drives.trash(inDrive: driveId).map(\.entry) }

    func createFolder(in parentId: String, named name: String) async throws -> String {
        try await drives.createFolder(parentId: parentId, name: name)
    }
    func rename(id: String, to name: String) async throws { try await drives.rename(id: id, to: name) }
    func move(id: String, to parentId: String) async throws { try await drives.move(id: id, to: parentId) }
    func moveToTrash(id: String) async throws { try await drives.trash(ids: [id]) }
    func restore(id: String) async throws { try await drives.restore(ids: [id]) }
    func deleteForever(id: String) async throws { try await drives.deleteForever(ids: [id]) }
    func upload(_ file: URL, named name: String, to parentId: String, progress: Progress) async throws -> SavedVersion {
        try await transfers().upload(file, named: name, to: parentId, progress: progress)
    }
    func save(_ file: URL, to fileId: String, base: String?, failOnConflict: Bool, progress: Progress) async throws -> SavedVersion {
        try await transfers().save(file, to: fileId, base: base, failOnConflict: failOnConflict, progress: progress)
    }
}

/// Reads the server's change feed, which is part of its REST API.
public struct ChangeFeed: Sendable {
    private let base: String
    private let token: @Sendable () throws -> String
    private let onUnauthorized: @Sendable () -> Void
    private let session = URLSession(configuration: .ephemeral)

    /// `token` is asked every time, so that signing in again is noticed.
    public init(server: Server, token: @escaping @Sendable () throws -> String, onUnauthorized: @escaping @Sendable () -> Void) {
        base = server.restBaseURL + "/sync/roots"
        self.token = token
        self.onUnauthorized = onUnauthorized
    }

    /// The drives. Finder and Files don't show what others shared yet.
    func drives() async throws -> [SyncRoot] {
        try await roots().filter { $0.entry.id == $0.driveId }
    }

    /// The drives, and what is shared with the user.
    func roots() async throws -> [SyncRoot] {
        struct Answer: Decodable {
            struct Root: Decodable { var item: Item, drive_id: String, token: String }
            var roots: [Root]
        }
        return try await get(base, as: Answer.self).roots
            .map { SyncRoot(entry: $0.item.entry, driveId: $0.drive_id, token: $0.token) }
    }

    func changes(in rootId: String, since token: String) async throws -> SyncPage {
        struct Answer: Decodable {
            struct Change: Decodable { var id: String, item: Item?, relist: Bool }
            var changes: [Change], next: String, more: Bool
        }
        let since = token.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? token
        let answer = try await get("\(base)/\(rootId)/changes?since=\(since)", as: Answer.self)
        return SyncPage(
            changes: answer.changes.map { SyncChange(id: $0.id, entry: $0.item?.entry, relist: $0.relist) },
            next: answer.next, more: answer.more
        )
    }

    private struct Item: Decodable {
        var id: String, parent_id: String?, name: String, kind: String
        var size: Int64?, mime_type: String?, version_id: String?
        var created_at: String, updated_at: String, capabilities: [String]

        var entry: DriveEntry {
            DriveEntry(
                id: id, parentId: parent_id, name: name, isFolder: kind == "folder", mimeType: mime_type, size: size,
                createdAt: SharingFormat.parseDate(created_at), updatedAt: SharingFormat.parseDate(updated_at),
                versionId: version_id, capabilities: capabilities
            )
        }
    }

    private func get<Answer: Decodable>(_ address: String, as type: Answer.Type) async throws -> Answer {
        guard let url = URL(string: address) else { throw ClientError.invalidServerURL }
        var request = URLRequest(url: url, timeoutInterval: 30)
        request.setValue("Bearer \(try token())", forHTTPHeaderField: "Authorization")
        let (data, response) = try await session.data(for: request)
        switch (response as? HTTPURLResponse)?.statusCode {
        case 200: return try JSONDecoder().decode(type, from: data)
        case 401:
            onUnauthorized()
            throw SharingError(code: "UNAUTHENTICATED", serverMessage: nil)
        case 403: throw SharingError(code: "FORBIDDEN", serverMessage: nil)
        case 404: throw SharingError(code: "NOT_FOUND", serverMessage: nil)
        case 410: throw SyncTokenExpired()
        default: throw URLError(.badServerResponse)
        }
    }
}
