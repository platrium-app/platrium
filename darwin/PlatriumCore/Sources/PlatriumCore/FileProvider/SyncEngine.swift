import FileProvider
import Foundation

/// Keeps the system's picture of an account up to date with the server's change feed.
/// `SyncEngine+Changes.swift` has the other direction: what the user changes here.
///
/// It follows the folders that the system has opened. A drive that nobody opened costs
/// nothing but its line in the list of drives.
///
/// Several requests run at once, and of two answers about an item that overlapped nobody
/// can tell which is newer. So the engine notes when it learned something about an item.
/// An answer to a question that was asked before that is thrown away, and the item is
/// looked up again.
public actor SyncEngine {
    public struct Changes: Sendable {
        public var updated: [DriveEntry]
        public var deleted: [String]
        public var anchor: Data
        /// There are more already. Ask again from `anchor`.
        public var more: Bool
    }

    private static let maxConcurrentRequests = 6

    let server: any SyncServer
    nonisolated let store: SyncStore
    /// Whether the system shows the trash.
    let syncsTrash: Bool

    /// Goes up by one whenever something is learned about an item.
    private var clock = 0
    private var learned: [String: Int] = [:]
    /// How much is going on. `learned` is only needed meanwhile.
    private var busy = 0
    private var running: Task<Void, Error>?

    init(server: any SyncServer, store: SyncStore, syncsTrash: Bool) {
        self.server = server
        self.store = store
        self.syncsTrash = syncsTrash
    }

    public init(remote: RemoteSyncServer, store: SyncStore, syncsTrash: Bool) {
        self.init(server: remote, store: store, syncsTrash: syncsTrash)
    }

    // MARK: For the system

    public func currentAnchor() throws -> Data { try store.anchor() }

    /// What changed since an anchor, or nil if the system has to start over.
    public func changes(since anchor: Data, limit: Int = 500) async throws -> Changes? {
        guard try store.changes(since: anchor, limit: 1) != nil else { return nil }
        try await sync()
        return try store.changes(since: anchor, limit: limit).map {
            Changes(updated: $0.updated, deleted: $0.deleted, anchor: $0.anchor, more: $0.more)
        }
    }

    /// Everything the system may have. It names the folders it has, because if it starts
    /// over, our database may be a new one.
    public func everything(onDisk folders: [String]) async throws -> [DriveEntry] {
        begin()
        defer { end() }
        try await sync()
        try await concurrently(folders) { try await self.adopt($0) }
        try store.removeUnreachable()
        return try store.everything()
    }

    private func adopt(_ folder: String) async throws {
        if try store.isListed(folder) { return }
        if try store.entry(folder)?.parentId == SyncStore.trash { return try store.setListed(folder) }
        do { try await list(folder) } catch where FileProviderErrors.isInaccessible(error) {}
    }

    public func drives() async throws -> [DriveEntry] {
        try await sync()
        return try store.children(of: nil).compactMap { try store.entry($0) }
    }

    public func trash() async throws -> [DriveEntry] {
        begin()
        defer { end() }
        try await sync()
        // What was deleted for good is not in the feed.
        for drive in try store.drives().keys { try await readTrash(of: drive) }
        return try store.children(of: SyncStore.trash).compactMap { try store.entry($0) }
    }

    /// One page of a folder's contents, and the cursor of the next.
    public func contents(of folder: String, after cursor: String?) async throws -> DriveEntryPage {
        begin()
        defer { end() }
        // What is in a folder in the trash is out of reach until it is restored.
        if try store.entry(folder)?.parentId == SyncStore.trash {
            try store.setListed(folder)
            return DriveEntryPage(entries: [], nextCursor: nil)
        }
        let drive = try await follow(folder)
        let began = clock
        let page = try await server.children(of: folder, after: cursor)
        for entry in page.entries { try await apply(entry, drive: drive, began: began) }
        // As remembered, since some may have changed meanwhile.
        return DriveEntryPage(
            entries: try page.entries.compactMap { try store.entry($0.id) }.filter { $0.parentId == folder },
            nextCursor: page.nextCursor
        )
    }

    /// An item as the server has it now.
    public func entry(_ id: String) async throws -> DriveEntry {
        guard let entry = try await refresh(id) else { throw SharingError(code: "NOT_FOUND", serverMessage: nil) }
        return entry
    }

    // MARK: Reading the feed

    /// Brings the database up to date. Whoever asks during a run waits for the next one,
    /// because the current one may have gone past what they want to know.
    func sync() async throws {
        while let current = running { _ = try? await current.value }
        let run = Task {
            // Here, so that it is done before anybody who waits goes on.
            defer { running = nil }
            try await readFeed()
        }
        running = run
        try await run.value
    }

    private func readFeed() async throws {
        begin()
        defer { end() }
        let began = clock
        let roots = try await server.roots()
        var gone = Set(try store.children(of: nil))
        let tokens = try store.drives()
        for root in roots {
            let id = root.entry.id
            gone.remove(id)
            try await apply(root.entry, drive: id, began: began)
            if let token = tokens[id] {
                if token != root.token { try await readChanges(of: id, since: token, latest: root.token) }
            } else {
                // Nothing in it was listed yet, so there is nothing to catch up with.
                if syncsTrash { try await readTrash(of: id) }
                try store.setToken(root.token, drive: id)
            }
        }
        // Drives don't move: one that isn't listed any more is gone for this user.
        for id in gone where learned[id, default: 0] <= began { try store.removeDrive(id) }
    }

    private func readChanges(of drive: String, since token: String, latest: String) async throws {
        var changes: [String: (change: SyncChange, began: Int)] = [:]
        var token = token
        var expired = false
        do {
            while true {
                let began = clock
                let page = try await server.changes(in: drive, since: token)
                for change in page.changes { changes[change.id] = (change, began) } // the last one counts
                token = page.next
                if !page.more { break }
            }
        } catch is SyncTokenExpired {
            // Look at everything again. `latest` is from before that.
            changes = [:]
            expired = true
            token = latest
        } catch where FileProviderErrors.isInaccessible(error) {
            // It went away since the drives were listed. The next run removes it.
            return
        }

        // First what is there, then what is gone with everything in it by then, and then the
        // folders to list again. Any other order gets moves wrong.
        for (change, began) in changes.values {
            if let entry = change.entry, try matters(entry) { try await apply(entry, drive: drive, began: began) }
        }
        for (change, began) in changes.values where change.entry == nil {
            // What is in the trash can't be reached either.
            if try store.entry(change.id)?.parentId == SyncStore.trash { continue }
            if learned[change.id, default: 0] > began { try await ask([change.id], drive: drive) } else { try remove([change.id]) }
        }
        let folders = expired ? [drive] : changes.values.filter { $0.change.relist && $0.change.entry?.isFolder == true }.map(\.change.id)
        for folder in folders {
            try await concurrently(try store.listedFolders(in: folder)) { listed in
                do {
                    try await self.list(listed)
                } catch where FileProviderErrors.isInaccessible(error) {
                    try await self.ask([listed], drive: drive)
                }
            }
            try await ask(try store.unlisted(in: folder), drive: drive)
        }
        if syncsTrash, expired || !changes.isEmpty { try await readTrash(of: drive) }
        try store.removeUnreachable()
        // Last. If anything failed, the next run starts from the old token.
        try store.setToken(token, drive: drive)
    }

    /// Whether the system has to know about an item: it does already, or has its folder.
    private func matters(_ entry: DriveEntry) throws -> Bool {
        if try store.entry(entry.id) != nil { return true }
        guard let parent = entry.parentId else { return true }
        return try store.isListed(parent)
    }

    /// Lists a whole folder and compares.
    func list(_ folder: String) async throws {
        let drive = try await follow(folder)
        var missing = Set(try store.children(of: folder))
        var cursor: String?
        repeat {
            let began = clock
            let page = try await server.children(of: folder, after: cursor)
            for entry in page.entries {
                missing.remove(entry.id)
                try await apply(entry, drive: drive, began: began)
            }
            cursor = page.nextCursor
        } while cursor != nil
        // Each was deleted or moved, or came up between two pages.
        try await ask(missing, drive: drive)
    }

    private func readTrash(of drive: String) async throws {
        let began = clock
        var missing = Set(try store.children(of: SyncStore.trash, drive: drive))
        let entries: [DriveEntry]
        do { entries = try await server.trash(of: drive) } catch where FileProviderErrors.isInaccessible(error) { entries = [] }
        for entry in entries {
            missing.remove(entry.id)
            try await apply(Self.trashed(entry), drive: drive, began: began)
        }
        // Each was restored or deleted for good.
        try await ask(missing, drive: drive)
    }

    // MARK: Applying

    /// Starts to follow a folder, before its contents are read. Returns its drive.
    private func follow(_ folder: String) async throws -> String {
        let missing = SharingError(code: "NOT_FOUND", serverMessage: nil)
        if try store.entry(folder) == nil, try await refresh(folder) == nil { throw missing }
        guard let drive = try store.drive(of: folder) else { throw missing }
        // Without a token, changes from now on would be missed.
        if try store.drives()[drive] == nil {
            try await sync()
            if try store.drives()[drive] == nil { throw missing }
        }
        try store.setListed(folder)
        return drive
    }

    /// Remembers what the server said to a question that was asked at `began`.
    private func apply(_ entry: DriveEntry, drive: String?, began: Int) async throws {
        // The folders above it first.
        if let parent = entry.parentId, parent != SyncStore.trash, try store.entry(parent) == nil {
            try await ask([parent], drive: drive)
        }
        if learned[entry.id, default: 0] > began {
            return try await ask([entry.id], drive: drive, inTrash: entry.parentId == SyncStore.trash)
        }

        let old = try store.entry(entry.id)
        guard let parent = entry.parentId else { return try put(entry, drive: entry.id) }
        guard let home = parent == SyncStore.trash ? try store.drive(of: entry.id) ?? drive : try store.drive(of: parent) else {
            return try remove([entry.id])
        }
        try put(entry, drive: home)
        guard entry.isFolder else { return }
        if parent == SyncStore.trash {
            // Its contents are out of reach now.
            try store.empty(entry.id)
        } else if old == nil || old?.parentId == SyncStore.trash, try store.isListed(entry.id) {
            // It is back, and the system won't ask what is in it.
            try await list(entry.id)
        }
    }

    /// Looks each item up by itself. What is in the trash is found by listing the trash,
    /// once for all, so by default an item there counts as gone.
    private func ask(_ ids: some Sequence<String>, drive: String?, inTrash: Bool = false) async throws {
        for id in ids { _ = try await refresh(id, drive: drive, inTrash: inTrash) }
    }

    /// Looks an item up and remembers it. Nil if it is gone.
    func refresh(_ id: String, drive: String? = nil, inTrash: Bool = true) async throws -> DriveEntry? {
        begin()
        defer { end() }
        var inTrash = inTrash
        while true {
            let began = clock
            let entry = try await lookUp(id, inTrash: inTrash)
            if learned[id, default: 0] > began {
                inTrash = true // where this device may just have put it
                continue
            }
            if let entry { try await apply(entry, drive: drive, began: began) } else { try remove([id]) }
            return try store.entry(id)
        }
    }

    /// An item as the server has it now, wherever it is. Nil if it is gone.
    func lookUp(_ id: String, inTrash: Bool = true) async throws -> DriveEntry? {
        do {
            return try await server.entry(id: id)
        } catch where FileProviderErrors.isInaccessible(error) {
            guard inTrash, syncsTrash, let drive = try store.drive(of: id) else { return nil }
            do {
                return try await server.trash(of: drive).first { $0.id == id }.map(Self.trashed)
            } catch where FileProviderErrors.isInaccessible(error) {
                return nil
            }
        }
    }

    private static func trashed(_ entry: DriveEntry) -> DriveEntry {
        var entry = entry
        entry.parentId = SyncStore.trash
        return entry
    }

    private func put(_ entry: DriveEntry, drive: String) throws {
        learn(entry.id)
        try store.put(entry, drive: drive)
    }

    func remove(_ ids: [String]) throws {
        ids.forEach(learn)
        try store.remove(ids)
    }

    private func learn(_ id: String) {
        clock += 1
        learned[id] = clock
    }

    /// Around everything that asks the server and uses the answer.
    func begin() { busy += 1 }
    func end() {
        busy -= 1
        if busy == 0 { learned = [:] }
    }

    private func concurrently(_ ids: [String], _ work: @escaping @Sendable (String) async throws -> Void) async throws {
        try await withThrowingTaskGroup(of: Void.self) { group in
            var waiting = ids.makeIterator()
            for _ in 0..<Self.maxConcurrentRequests {
                guard let id = waiting.next() else { break }
                group.addTask { try await work(id) }
            }
            while try await group.next() != nil {
                if let next = waiting.next() { group.addTask { try await work(next) } }
            }
        }
    }
}
