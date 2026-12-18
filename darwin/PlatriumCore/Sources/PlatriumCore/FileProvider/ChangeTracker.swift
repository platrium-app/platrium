import Foundation

/// Finds out what changed on the server since the system last asked.
///
/// The server has no feed of changes for an account, so this lists the folders the
/// system has on disk again and compares them with the previous listing. Listing is
/// also the only way to notice that something was deleted, moved away or unshared.
///
/// Each listing is a numbered snapshot and the number is the system's sync anchor.
/// The system asks for changes from the last anchor it was given, or from the one
/// before when it could not finish, so the last two snapshots are kept.
public actor ChangeTracker {
    public struct Changes: Sendable {
        public var updated: [DriveEntry]
        public var deleted: [String]
        public var anchor: Data
    }

    /// Where listings come from. A struct of closures so tests need no server.
    public struct Source: Sendable {
        var driveRoots: @Sendable () async throws -> [DriveEntry]
        var children: @Sendable (String) async throws -> [DriveEntry]
        var entry: @Sendable (String) async throws -> DriveEntry

        public init(_ drives: DriveService) {
            driveRoots = { try await drives.driveRoots() }
            children = { try await drives.allEntries(inFolder: $0) }
            entry = { try await drives.entry(id: $0) }
        }

        init(
            driveRoots: @escaping @Sendable () async throws -> [DriveEntry],
            children: @escaping @Sendable (String) async throws -> [DriveEntry],
            entry: @escaping @Sendable (String) async throws -> DriveEntry
        ) {
            self.driveRoots = driveRoots
            self.children = children
            self.entry = entry
        }
    }

    private struct Snapshot: Codable {
        var revision = 0
        /// Folder id, then child id, then the child's fingerprint.
        var folders: [String: [String: String]] = [:]
    }

    private struct State: Codable {
        /// Tells anchors of a lost or replaced state file apart from ours.
        var id = UUID().uuidString
        var current = Snapshot()
        var previous: Snapshot?
    }

    /// The key of the list of drives. No folder has an empty id.
    private static let root = ""
    private static let maxConcurrentRequests = 6

    private let file: URL
    private let source: Source
    private var state: State
    /// Items noted while a listing is running. The listing may have read their folder
    /// before they existed, so they are added to its result.
    private var notedSinceListing: [DriveEntry] = []

    public init(file: URL, source: Source) {
        self.file = file
        self.source = source
        self.state = (try? Data(contentsOf: file)).flatMap { try? JSONDecoder().decode(State.self, from: $0) } ?? State()
    }

    public func currentAnchor() throws -> Data {
        // The id in it must outlive this process, or the anchor means nothing next time.
        if !FileManager.default.fileExists(atPath: file.path) { try save() }
        return anchor(state.current)
    }

    /// Remembers items the system was told about outside of a change listing, so that
    /// their deletion is noticed. They have no fingerprint: the next listing reports them again.
    public func note(_ entries: [DriveEntry]) throws {
        notedSinceListing += entries
        try remember(entries)
    }

    private func remember(_ entries: [DriveEntry]) throws {
        var changed = false
        for entry in entries {
            let parent = entry.parentId ?? Self.root
            if state.current.folders[parent]?[entry.id] == nil {
                state.current.folders[parent, default: [:]][entry.id] = ""
                changed = true
            }
            if state.previous != nil, state.previous?.folders[parent]?[entry.id] == nil {
                state.previous?.folders[parent, default: [:]][entry.id] = ""
                changed = true
            }
        }
        if changed { try save() }
    }

    /// Everything in `folders` and the list of drives, as a new starting point.
    public func everything(in folders: [String]) async throws -> [DriveEntry] {
        let listing = try await list(folders)
        try advance(from: state.current, to: listing, without: [])
        return listing.values.flatMap { $0 }
    }

    /// What changed since `anchor`, or nil when that is too long ago to tell.
    public func changes(since anchor: Data, in folders: [String]) async throws -> Changes? {
        guard let baseline = snapshot(for: anchor) else { return nil }
        let listing = try await list(folders)

        let present = Set(listing.values.joined().map(\.id))
        var updated: [DriveEntry] = []
        var deleted: [String] = []
        var missing = Set<String>()
        for (folder, entries) in listing {
            let before = baseline.folders[folder] ?? [:]
            updated += entries.filter { before[$0.id] != $0.syncFingerprint }
            let gone = Set(before.keys).subtracting(present)
            // Drives don't move: one that is no longer listed is gone for this user.
            if folder == Self.root { deleted += gone } else { missing.formUnion(gone) }
        }

        // An item that left its folder was either deleted or moved somewhere else.
        let source = source
        let found = try await Self.concurrently(Array(missing)) { id -> DriveEntry? in
            do { return try await source.entry(id) } catch where FileProviderErrors.isInaccessible(error) { return nil }
        }
        for (id, entry) in found {
            if let entry { updated.append(entry) } else { deleted.append(id) }
        }

        try advance(from: baseline, to: listing, without: deleted)
        return Changes(updated: updated, deleted: deleted, anchor: self.anchor(state.current))
    }

    // MARK: Listing

    private func list(_ folders: [String]) async throws -> [String: [DriveEntry]] {
        let source = source
        notedSinceListing = []
        return try await Self.concurrently(Array(Set(folders + [Self.root]))) { folder in
            if folder == Self.root { return try await source.driveRoots() }
            // A folder that can't be opened any more counts as empty, so that everything
            // in it is reported as gone along with the folder itself.
            do { return try await source.children(folder) } catch where FileProviderErrors.isInaccessible(error) { return [] }
        }
    }

    private static func concurrently<Value: Sendable>(
        _ ids: [String], _ work: @escaping @Sendable (String) async throws -> Value
    ) async throws -> [String: Value] {
        try await withThrowingTaskGroup(of: (String, Value).self) { group in
            var results: [String: Value] = [:]
            var waiting = ids.makeIterator()
            for _ in 0..<maxConcurrentRequests {
                guard let id = waiting.next() else { break }
                group.addTask { (id, try await work(id)) }
            }
            while let (id, value) = try await group.next() {
                results[id] = value
                if let next = waiting.next() { group.addTask { (next, try await work(next)) } }
            }
            return results
        }
    }

    // MARK: State

    private func advance(from baseline: Snapshot, to listing: [String: [DriveEntry]], without deleted: [String]) throws {
        // Folders that were not listed keep what is known about them: the system may
        // have just opened one and not count it as being on disk yet.
        var folders = baseline.folders
        for id in deleted { folders[id] = nil }
        for (folder, entries) in listing where !deleted.contains(folder) {
            folders[folder] = Dictionary(entries.map { ($0.id, $0.syncFingerprint) }, uniquingKeysWith: { _, last in last })
        }
        guard folders != baseline.folders || baseline.revision != state.current.revision else { return }
        state.previous = baseline
        state.current = Snapshot(revision: state.current.revision + 1, folders: folders)
        try save()
        try remember(notedSinceListing)
    }

    private func anchor(_ snapshot: Snapshot) -> Data { Data("\(state.id):\(snapshot.revision)".utf8) }

    private func snapshot(for anchor: Data) -> Snapshot? {
        if anchor == self.anchor(state.current) { return state.current }
        if let previous = state.previous, anchor == self.anchor(previous) { return previous }
        return nil
    }

    private func save() throws {
        try FileManager.default.createDirectory(at: file.deletingLastPathComponent(), withIntermediateDirectories: true)
        try JSONEncoder().encode(state).write(to: file, options: .atomic)
    }
}
