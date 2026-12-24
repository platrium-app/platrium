import Foundation
@testable import PlatriumCore

/// A server in memory with a feed like the real one. A test can change things behind the
/// client's back, lose answers, refuse requests and act in the middle of one.
actor FakeSyncServer: SyncServer {
    struct Version: Equatable { var id: String, contents: Data, isReplacedUnseen = false }
    struct Item { var entry: DriveEntry, changed: Int, versions: [Version] = [], isTrashed = false }

    private(set) var items: [String: Item] = [:]
    /// What was deleted for good, its drive and when it last changed.
    private var purged: [String: (drive: String, changed: Int)] = [:]
    private var generation = 0
    private var ids = 0
    private(set) var requests: [String] = []
    private(set) var log: [String] = []

    // What goes wrong.
    var isOffline = false
    var isExpired = false
    /// Requests that are done, but whose answer gets lost.
    var losesAnswers = Set<String>()
    var refuses = Set<String>()
    /// Runs in the middle of a request, after the server read what it answers.
    private var hooks: [String: @Sendable () async -> Void] = [:]
    /// Lets other tasks go first at every request.
    var isSlow = false

    func set(offline: Bool) { isOffline = offline }
    func set(expired: Bool) { isExpired = expired }
    func set(slow: Bool) { isSlow = slow }
    func lose(_ requests: String...) { losesAnswers.formUnion(requests) }
    func refuse(_ requests: String...) { refuses = Set(requests) }
    func during(_ request: String, _ hook: @escaping @Sendable () async -> Void) { hooks[request] = hook }
    func forgetRequests() { requests = [] }

    // MARK: Behind the client's back

    private func touch(_ id: String) {
        generation += 1
        log.append("\(generation) \(id) \(items[id]?.entry.parentId ?? "")/\(items[id]?.entry.name ?? "") trashed \(items[id]?.isTrashed == true)")
        items[id]?.changed = generation
        items[id]?.entry.updatedAt = Date(timeIntervalSince1970: Double(generation))
    }

    @discardableResult
    func add(_ name: String, in parent: String?, folder: Bool = false, contents: String = "", id: String? = nil) -> String {
        ids += 1
        let id = id ?? "i\(ids)"
        items[id] = Item(entry: DriveEntry(
            id: id, parentId: parent, name: name, isFolder: folder, createdAt: Date(timeIntervalSince1970: 0),
            capabilities: ["LIST", "CREATE", "VIEW", "DOWNLOAD", "EDIT", "MOVE", "TRASH", "DELETE"]
        ), changed: 0)
        if !folder { write(Data(contents.utf8), to: id) }
        touch(id)
        return id
    }

    @discardableResult
    private func write(_ contents: Data, to id: String, over base: String? = nil) -> String {
        let current = items[id]?.versions.last
        if current?.contents == contents { return current!.id }
        if let base, let current, current.id != base { items[id]!.versions[items[id]!.versions.count - 1].isReplacedUnseen = true }
        ids += 1
        items[id]?.versions.append(Version(id: "v\(ids)", contents: contents))
        items[id]?.entry.versionId = "v\(ids)"
        items[id]?.entry.size = Int64(contents.count)
        touch(id)
        return "v\(ids)"
    }

    func edit(_ id: String, _ contents: String) { write(Data(contents.utf8), to: id) }
    func rename(_ id: String, _ name: String) { items[id]?.entry.name = name; touch(id) }
    func move(_ id: String, _ parent: String) {
        guard reachable(id), reachable(parent), !chain(parent).contains(id) else { return }
        items[id]?.entry.parentId = parent
        touch(id)
    }
    func trash(_ id: String) {
        guard reachable(id), items[id]?.entry.parentId != nil else { return }
        items[id]?.isTrashed = true
        touch(id)
    }
    func putBack(_ id: String) {
        guard items[id]?.isTrashed == true, let parent = items[id]?.entry.parentId else { return }
        items[id]?.isTrashed = false
        if !reachable(parent) {
            let drive = chain(id).last
            items[id]?.entry.parentId = drive
        }
        touch(id)
    }
    /// This is no change of its own in the feed, as on the real server.
    func purge(_ id: String) {
        let drive = chain(id).last!
        for other in inside(id) { purged[other] = (drive, items[other]!.changed) }
        for other in inside(id) { items[other] = nil }
    }
    func removeDrive(_ id: String) { items[id] = nil }

    private func chain(_ id: String) -> [String] {
        var chain = [id]
        while let parent = items[chain.last!]?.entry.parentId { chain.append(parent) }
        return chain
    }
    private func reachable(_ id: String) -> Bool {
        chain(id).allSatisfy { items[$0] != nil && items[$0]?.isTrashed == false }
    }
    private func latest(_ drive: String) -> Int {
        (inside(drive).map { items[$0]!.changed } + purged.values.filter { $0.drive == drive }.map(\.changed)).max()!
    }
    private func inside(_ id: String) -> [String] { items.keys.filter { chain($0).contains(id) } }

    // MARK: What a client with everything would have

    /// Path and version of everything that can be reached, and names in the trash.
    func picture(in folders: Set<String>? = nil) -> [String: String] {
        var result: [String: String] = [:]
        for (id, item) in items {
            if item.isTrashed {
                let parent = item.entry.parentId!
                if reachable(parent) || inTrashList(id) { result[id] = "trash/\(item.entry.name)" }
            } else if reachable(id) {
                if let folders, let parent = item.entry.parentId, !folders.contains(parent) { continue }
                result[id] = "\(item.entry.parentId ?? "")/\(item.entry.name)/\(item.entry.versionId ?? "")"
            }
        }
        return result
    }
    private func inTrashList(_ id: String) -> Bool { items[id]?.isTrashed == true && items[chain(id).last!] != nil }

    // MARK: Requests

    private func request<Answer: Sendable>(_ name: String, _ work: () throws -> Answer) async throws -> Answer {
        requests.append(name)
        log.append("  \(name) at \(generation)")
        if isSlow { for _ in 0..<Int.random(in: 0...6) { await Task.yield() } }
        if isOffline { throw URLError(.notConnectedToInternet) }
        if refuses.contains(name) { throw SharingError(code: "FORBIDDEN", serverMessage: nil) }
        let answer = Swift.Result { try work() }
        if let hook = hooks.removeValue(forKey: name) { await hook() }
        if isSlow { for _ in 0..<Int.random(in: 0...6) { await Task.yield() } }
        if losesAnswers.remove(name) != nil { throw URLError(.networkConnectionLost) }
        return try answer.get()
    }

    private var missing: SharingError { SharingError(code: "NOT_FOUND", serverMessage: nil) }

    private func here(_ id: String) throws -> DriveEntry {
        guard reachable(id), let entry = items[id]?.entry else { throw missing }
        return entry
    }

    func roots() async throws -> [SyncRoot] {
        try await request("roots") {
            items.values.filter { $0.entry.parentId == nil }.map { drive in
                SyncRoot(entry: drive.entry, driveId: drive.entry.id, token: String(latest(drive.entry.id)))
            }
        }
    }

    func changes(in rootId: String, since token: String) async throws -> SyncPage {
        try await request("changes") {
            if isExpired {
                isExpired = false
                throw SyncTokenExpired()
            }
            guard items[rootId] != nil else { throw missing }
            // Small pages, so that things happen between them.
            let since = Int(token)!
            let there = inside(rootId).map { (id: $0, changed: items[$0]!.changed) }
            let gone = purged.filter { $0.value.drive == rootId }.map { (id: $0.key, changed: $0.value.changed) }
            let all = (there + gone).filter { $0.changed > since }.sorted { $0.changed < $1.changed }
            let page = all.prefix(3)
            return SyncPage(
                changes: page.map { SyncChange(id: $0.id, entry: reachable($0.id) ? items[$0.id]!.entry : nil, relist: reachable($0.id) && items[$0.id]!.entry.isFolder) },
                next: page.last.map { String($0.changed) } ?? token, more: all.count > 3
            )
        }
    }

    func children(of folderId: String, after cursor: String?) async throws -> DriveEntryPage {
        try await request("children") {
            guard try here(folderId).isFolder else { throw missing }
            let all = items.values.filter { $0.entry.parentId == folderId && !$0.isTrashed && $0.entry.id > cursor ?? "" }
                .map(\.entry).sorted { $0.id < $1.id }
            return DriveEntryPage(entries: Array(all.prefix(3)), nextCursor: all.count > 3 ? all[2].id : nil)
        }
    }

    func entry(id: String) async throws -> DriveEntry { try await request("entry") { try here(id) } }

    func trash(of driveId: String) async throws -> [DriveEntry] {
        try await request("trash") { items.values.filter { $0.isTrashed && chain($0.entry.id).last == driveId }.map(\.entry) }
    }

    func createFolder(in parentId: String, named name: String) async throws -> String {
        try await request("createFolder") {
            _ = try here(parentId)
            return add(name, in: parentId, folder: true)
        }
    }
    func rename(id: String, to name: String) async throws {
        try await request("rename") { _ = try here(id); rename(id, name) }
    }
    func move(id: String, to parentId: String) async throws {
        try await request("move") {
            _ = (try here(id), try here(parentId))
            if chain(parentId).contains(id) || chain(parentId).last != chain(id).last { throw SharingError(code: "BAD_REQUEST", serverMessage: "no") }
            move(id, parentId)
        }
    }
    func moveToTrash(id: String) async throws { try await request("moveToTrash") { _ = try here(id); trash(id) } }
    func restore(id: String) async throws {
        try await request("restore") {
            guard items[id]?.isTrashed == true else { throw missing }
            putBack(id)
        }
    }
    func deleteForever(id: String) async throws {
        try await request("deleteForever") {
            guard items[id]?.isTrashed == true else { throw missing }
            purge(id)
        }
    }
    func upload(_ file: URL, named name: String, to parentId: String, progress: Progress) async throws -> SavedVersion {
        let contents = try String(contentsOf: file, encoding: .utf8)
        return try await request("upload") {
            _ = try here(parentId)
            let id = add(name, in: parentId, contents: contents)
            return SavedVersion(fileId: id, versionId: items[id]!.entry.versionId!)
        }
    }
    func save(_ file: URL, to fileId: String, base: String?, failOnConflict: Bool, progress: Progress) async throws -> SavedVersion {
        let contents = try Data(contentsOf: file)
        return try await request("save") {
            let current = try here(fileId).versionId
            if failOnConflict, current != base { throw PlatriumErrors.conflict }
            return SavedVersion(fileId: fileId, versionId: write(contents, to: fileId, over: base))
        }
    }
}
