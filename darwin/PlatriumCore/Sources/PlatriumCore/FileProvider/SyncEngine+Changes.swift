import FileProvider
import Foundation

/// What the user changes on this device.
///
/// The system repeats a change until it hears how it went, also after the extension was
/// killed in the middle. So every step first looks at what the server has, and does only
/// what is still missing. There are three ends:
///
/// - It worked. The system gets the item as the server has it.
/// - The server can't be reached, or failed. That is thrown, and the system tries again.
/// - The server refused. A new name or place is put back. New contents are never thrown
///   away: they stay on this device. Either way `SyncStore.problems` says why.
extension SyncEngine {
    public struct Result: Sendable {
        /// The item as the server has it. Nil if it has to go from this device too.
        public var entry: DriveEntry?
        /// Somebody saved right after, so the contents here are old already.
        public var isOutdated = false
    }

    /// The server didn't delete it, so it has to come back.
    public struct DeletionRefused: Error {
        public var entry: DriveEntry
    }

    // MARK: Creating

    public struct NewItem: Sendable {
        /// Stays the same when the system repeats the creation.
        public var key: String
        public var parentId: String
        public var name: String
        public var isFolder: Bool
        /// Nil for a folder, or a file whose contents are not on this device.
        public var contents: URL?
        public var modified: Date?
        /// The system lost track of what was uploaded.
        public var mayExist: Bool

        public init(key: String, parentId: String, name: String, isFolder: Bool, contents: URL?, modified: Date?, mayExist: Bool) {
            self.key = key
            self.parentId = parentId
            self.name = name
            self.isFolder = isFolder
            self.contents = contents
            self.modified = modified
            self.mayExist = mayExist
        }
    }

    public func create(_ item: NewItem, progress: Progress) async throws -> Result {
        begin()
        defer { end() }
        do {
            let result = try await make(item, progress: progress)
            try store.setProblem(nil, item: item.key, name: item.name)
            return result
        } catch where FileProviderErrors.isRefused(error) {
            try store.setProblem(FileProviderErrors.explanation(of: error), item: item.key, name: item.name)
            throw error
        }
    }

    private func make(_ item: NewItem, progress: Progress) async throws -> Result {
        let parent = try store.entry(item.parentId)
        if item.parentId == SyncStore.trash || parent?.parentId == SyncStore.trash {
            throw SharingError(code: "BAD_REQUEST", serverMessage: "Items can't be added to the trash.")
        }
        // An item from an earlier try, whose answer never arrived.
        var existing: DriveEntry?
        let earlier = try store.beginCreating(item.key, name: item.name)
        if case .made(let id) = earlier { existing = try await lookUp(id, inTrash: false) }
        if existing == nil, item.mayExist || earlier == .unknown {
            existing = try await find(item, sameSize: !item.mayExist)
        }

        guard item.isFolder else { return try await makeFile(item, existing: existing, progress: progress) }
        let id: String
        if let existing { id = existing.id } else { id = try await server.createFolder(in: item.parentId, named: item.name) }
        try store.setCreated(item.key, item: id)
        guard let entry = try await refresh(id) else { return Result() }
        // The system has this folder now and won't ask what is in it.
        try await list(id)
        return Result(entry: entry)
    }

    private func makeFile(_ item: NewItem, existing: DriveEntry?, progress: Progress) async throws -> Result {
        guard let contents = item.contents else {
            // Its contents are not here, so if it isn't on the server either there is nothing to keep.
            guard let existing else { return Result() }
            return Result(entry: try await refresh(existing.id))
        }
        let saved: SavedVersion
        if let existing {
            let size = Int64(try contents.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0)
            if item.mayExist, size != existing.size, let here = item.modified, let there = existing.updatedAt, here < there {
                return Result(entry: try await refresh(existing.id), isOutdated: true)
            }
            // The server adds no version if these are the contents it has.
            saved = try await server.save(contents, to: existing.id, base: existing.versionId, failOnConflict: false, progress: progress)
        } else {
            saved = try await server.upload(contents, named: item.name, to: item.parentId, progress: progress)
        }
        try store.setCreated(item.key, item: saved.fileId)
        let entry = try await refresh(saved.fileId)
        return Result(entry: entry, isOutdated: entry != nil && entry?.versionId != saved.versionId)
    }

    private func find(_ item: NewItem, sameSize: Bool) async throws -> DriveEntry? {
        let size = try item.contents?.resourceValues(forKeys: [.fileSizeKey]).fileSize.map(Int64.init)
        var cursor: String?
        repeat {
            let page = try await server.children(of: item.parentId, after: cursor)
            if let found = page.entries.first(where: {
                $0.name == item.name && $0.isFolder == item.isFolder && (!sameSize || $0.isFolder || $0.size == size)
            }) { return found }
            cursor = page.nextCursor
        } while cursor != nil
        return nil
    }

    // MARK: Changing

    public struct Change: Sendable {
        public var id: String
        /// Where the system has it, and its name there.
        public var parentId: String
        public var name: String
        public var isMoved: Bool
        public var isRenamed: Bool
        /// Its new contents, and the version they were made from.
        public var contents: URL?
        public var base: String?
        public var failOnConflict: Bool

        public init(
            id: String, parentId: String, name: String, isMoved: Bool, isRenamed: Bool, contents: URL?, base: String?, failOnConflict: Bool
        ) {
            self.id = id
            self.parentId = parentId
            self.name = name
            self.isMoved = isMoved
            self.isRenamed = isRenamed
            self.contents = contents
            self.base = base
            self.failOnConflict = failOnConflict
        }
    }

    public func change(_ change: Change, progress: Progress) async throws -> Result {
        begin()
        defer { end() }
        guard var current = try await lookUp(change.id) else {
            guard change.contents != nil else {
                try remove([change.id])
                throw SharingError(code: "NOT_FOUND", serverMessage: nil)
            }
            return try await saveAsNew(change, progress: progress)
        }

        var saved: SavedVersion?
        var isMoved = change.isMoved
        if let contents = change.contents {
            // Somebody deleted it while it was being edited. The edit wins.
            if current.parentId == SyncStore.trash {
                do { try await server.restore(id: change.id) } catch where Self.isFinal(error) {
                    return try await saveAsNew(change, progress: progress)
                }
                if change.parentId == SyncStore.trash { isMoved = true }
                current = try await lookUp(change.id) ?? current
            }
            do {
                saved = try await server.save(
                    contents, to: change.id, base: change.base, failOnConflict: change.failOnConflict, progress: progress
                )
            } catch where FileProviderErrors.isRefused(error) {
                if !(change.failOnConflict && FileProviderErrors.isConflict(error)) {
                    try store.setProblem(FileProviderErrors.explanation(of: error), item: change.id, name: change.name)
                }
                throw error
            }
        }

        var problem: String?
        do {
            if change.isRenamed, current.name != change.name { try await server.rename(id: change.id, to: change.name) }
            if isMoved { try await place(current, in: change.parentId) }
        } catch where FileProviderErrors.isRefused(error) {
            // The answer has the old name and place, and the system puts them back.
            problem = FileProviderErrors.explanation(of: error)
        }
        guard let entry = try await refresh(change.id) else { return Result() }
        try store.setProblem(problem, item: change.id, name: change.name)
        return Result(entry: entry, isOutdated: saved != nil && entry.versionId != saved?.versionId)
    }

    private func place(_ item: DriveEntry, in parentId: String) async throws {
        var item = item
        if parentId == SyncStore.trash {
            if item.parentId == SyncStore.trash { return }
            // Gone already is as good.
            do { try await server.moveToTrash(id: item.id) } catch where FileProviderErrors.isMissing(error) {}
            return
        }
        if parentId == NSFileProviderItemIdentifier.rootContainer.rawValue {
            throw SharingError(code: "BAD_REQUEST", serverMessage: "Only drives can be here.")
        }
        if item.parentId == SyncStore.trash {
            try await server.restore(id: item.id)
            // It goes back to where it was, which may not be where the user wants it.
            item = try await lookUp(item.id, inTrash: false) ?? item
        }
        if item.parentId == parentId { return }
        do { try await server.move(id: item.id, to: parentId) } catch where FileProviderErrors.isMissing(error) {
            // Which of the two is missing? The system creates a missing folder again.
            if try await lookUp(parentId, inTrash: false) == nil {
                throw NSError.fileProviderErrorForNonExistentItem(withIdentifier: NSFileProviderItemIdentifier(parentId))
            }
            throw error
        }
    }

    /// Keeps contents whose file is gone for good: they become a new file in its place.
    private func saveAsNew(_ change: Change, progress: Progress) async throws -> Result {
        let result = try await create(NewItem(
            key: change.id, parentId: change.parentId, name: change.name, isFolder: false,
            contents: change.contents, modified: nil, mayExist: false
        ), progress: progress)
        try remove([change.id])
        return result
    }

    private static func isFinal(_ error: Error) -> Bool { FileProviderErrors.isRefused(error) || FileProviderErrors.isMissing(error) }

    // MARK: Deleting

    /// Moves an item to the trash, or deletes one that is there for good.
    public func delete(_ id: String, recursive: Bool) async throws {
        begin()
        defer { end() }
        guard let current = try await lookUp(id) else { return try remove([id]) }
        do {
            if current.parentId == SyncStore.trash {
                try await server.deleteForever(id: id)
            } else {
                if current.isFolder, !recursive, try await !server.children(of: id, after: nil).entries.isEmpty {
                    throw NSFileProviderError(.directoryNotEmpty)
                }
                try await server.moveToTrash(id: id)
            }
        } catch where FileProviderErrors.isMissing(error) {
            // Somebody was faster.
        } catch where FileProviderErrors.isRefused(error) {
            guard let entry = try await refresh(id) else { return }
            try store.setProblem(FileProviderErrors.explanation(of: error), item: id, name: entry.name)
            throw DeletionRefused(entry: entry)
        }
        _ = try await refresh(id)
        try store.setProblem(nil, item: id, name: current.name)
    }
}
