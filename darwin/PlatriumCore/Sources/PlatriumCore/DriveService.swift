import Apollo
import ApolloAPI
import Foundation
import PlatriumGraphQL

/// Lists and changes files, folders and drives. Failures are `SharingError`s,
/// which carry a message a person can act on.
public struct DriveService: Sendable {
    private let apollo: ApolloClient
    public static let pageSize: Int32 = 50

    public init(apollo: ApolloClient) {
        self.apollo = apollo
    }

    // MARK: Reading

    /// With `saved`, what it was the last time. Fails if that isn't known.
    public func entries(
        in source: DriveEntrySource, after cursor: String? = nil, pageSize: Int32 = Self.pageSize, saved: Bool = false
    ) async throws -> DriveEntryPage {
        let after: GraphQLNullable<String> = cursor.map { .some($0) } ?? .none
        switch source {
        case .folder(let id):
            let query = GetFolderContentsQuery(folderId: id, first: .some(pageSize), after: after)
            let page = try await (saved ? apollo.saved(query) : apollo.read(query)).folderContents
            return DriveEntryPage(
                entries: page.edges.map { Self.entry($0.node.fragments.driveEntryFields) },
                nextCursor: page.pageInfo.hasNextPage ? page.pageInfo.endCursor : nil
            )
        case .sharedWithMe:
            let query = GetSharedWithMeQuery(first: .some(pageSize), after: after)
            let page = try await (saved ? apollo.saved(query) : apollo.read(query)).sharedWithMe
            return DriveEntryPage(
                entries: page.edges.map { Self.entry($0.node.item.fragments.driveEntryFields, role: $0.node.role) },
                nextCursor: page.pageInfo.hasNextPage ? page.pageInfo.endCursor : nil
            )
        case .recent:
            let query = GetRecentFilesQuery(first: .some(pageSize), after: after)
            let page = try await (saved ? apollo.saved(query) : apollo.read(query)).recentFiles
            return DriveEntryPage(
                entries: page.edges.map {
                    var entry = Self.entry($0.node.file.fragments.driveEntryFields)
                    let kind: DriveEntry.Activity.Kind = $0.node.edited ? .edited : .opened
                    entry.activity = SharingFormat.parseDate($0.node.at).map { .init(kind, at: $0) }
                    return entry
                },
                nextCursor: page.pageInfo.hasNextPage ? page.pageInfo.endCursor : nil
            )
        }
    }

    /// What was shared with the user last, the latest first.
    public func recentlyShared(count: Int32, saved: Bool = false) async throws -> [DriveEntry] {
        let query = GetRecentlySharedQuery(first: .some(count))
        return try await (saved ? apollo.saved(query) : apollo.read(query)).recentlyShared.map {
            var entry = Self.entry($0.item.fragments.driveEntryFields, role: $0.role)
            entry.activity = SharingFormat.parseDate($0.sharedAt).map { .init(.shared, at: $0) }
            return entry
        }
    }

    /// Finds files and folders by name. `typing` is for a search the user hasn't finished: it looks
    /// for words of one or two letters only where a name starts with them.
    public func search(
        _ text: String, filters: SearchFilters = .init(), currentFolderId: String? = nil, typing: Bool = false,
        after cursor: String? = nil, pageSize: Int32 = 20
    ) async throws -> SearchPage {
        let query = SearchQuery(
            text: text, filter: filters.input(), currentFolderId: currentFolderId.map { .some($0) } ?? .none,
            typing: typing, first: .some(pageSize), after: cursor.map { .some($0) } ?? .none
        )
        let page = try SharingService.data(from: try await apollo.fetch(query: query, cachePolicy: .networkOnly)).search
        let narrowed: SearchPage.Narrowing? = switch page.narrowed?.value {
        case .nameStart: .nameStart
        case .currentDrive: .currentDrive
        case nil: nil
        }
        return SearchPage(
            hits: page.edges.map {
                SearchHit(entry: Self.entry($0.node.item.fragments.driveEntryFields), location: $0.node.location.map(\.name))
            },
            nextCursor: page.pageInfo.hasNextPage ? page.pageInfo.endCursor : nil, narrowed: narrowed
        )
    }

    /// The organization's confidentiality tags, the least confidential first.
    public func confidentialityTags(saved: Bool = false) async throws -> [ConfidentialityTag] {
        let query = GetConfidentialityTagsQuery()
        return try await (saved ? apollo.saved(query) : apollo.read(query)).confidentialityTags.map { Self.tag($0.fragments.tagFields) }
    }

    /// Everything in a folder, however many pages that takes.
    public func allEntries(inFolder id: String) async throws -> [DriveEntry] {
        var page = try await entries(in: .folder(id: id), pageSize: 200)
        var all = page.entries
        while let cursor = page.nextCursor {
            page = try await entries(in: .folder(id: id), after: cursor, pageSize: 200)
            all += page.entries
        }
        return all
    }

    /// Deletes items in the trash, and everything in them, for good.
    public func deleteForever(ids: [String]) async throws {
        try await inBulk(ids) {
            try SharingService.data(from: try await apollo.perform(mutation: DeleteForeverMutation(ids: $0)))
                .deleteForever.first.map { SharingError(code: $0.code, serverMessage: $0.message) }
        }
    }

    /// Everything in a drive's trash that the user may restore, last deleted first.
    public func trash(inDrive id: String) async throws -> [TrashedEntry] {
        var all: [TrashedEntry] = []
        var cursor: String?
        repeat {
            let query = GetTrashQuery(driveId: id, first: .some(200), after: cursor.map { .some($0) } ?? .none)
            let page = try SharingService.data(from: try await apollo.fetch(query: query, cachePolicy: .networkOnly)).trash
            all += page.edges.map {
                TrashedEntry(
                    entry: Self.entry($0.node.item.fragments.driveEntryFields),
                    trashedAt: SharingFormat.parseDate($0.node.trashedAt), purgeAfter: SharingFormat.parseDate($0.node.purgeAfter)
                )
            }
            cursor = page.pageInfo.hasNextPage ? page.pageInfo.endCursor : nil
        } while cursor != nil
        return all.sorted { ($0.trashedAt ?? .distantPast) > ($1.trashedAt ?? .distantPast) }
    }

    /// The roots of the drives the user can open.
    public func driveRoots() async throws -> [DriveEntry] {
        try SharingService.data(from: try await apollo.fetch(query: GetDriveRootsQuery(), cachePolicy: .networkOnly))
            .drives.map { Self.entry($0.fragments.driveEntryFields) }
    }

    public func entry(id: String) async throws -> DriveEntry {
        let response = try await apollo.fetch(query: GetDriveEntryQuery(id: id), cachePolicy: .networkOnly)
        guard let item = try SharingService.data(from: response).item else {
            throw SharingError(code: "NOT_FOUND", serverMessage: nil)
        }
        return Self.entry(item.fragments.driveEntryFields)
    }

    public func details(id: String, saved: Bool = false) async throws -> DriveEntryDetails {
        let query = GetItemDetailsQuery(id: id)
        let data = try await saved ? apollo.saved(query) : apollo.read(query)
        guard let item = data.item else {
            throw SharingError(code: "NOT_FOUND", serverMessage: nil)
        }
        let versions = item.asFile?.versions
        return DriveEntryDetails(
            entry: Self.entry(item.fragments.driveEntryFields),
            path: item.path.filter { $0.id != item.id }.map { .init(id: $0.id, name: $0.name) },
            versionCount: versions?.count,
            versionName: versions?.first(where: \.isCurrent)?.name,
            drive: data.drives.first { $0.id == item.id }?.driveMetadata.map {
                DriveEntryDetails.Drive(isShared: $0.driveType == .shared, storage: DriveStorage($0.fragments.driveStorageFields))
            }
        )
    }

    /// Every saved version of a file, newest first.
    public func versions(ofFile id: String) async throws -> [FileVersion] {
        let response = try await apollo.fetch(query: GetFileVersionsQuery(id: id), cachePolicy: .networkOnly)
        guard let file = try SharingService.data(from: response).item?.asFile else {
            throw SharingError(code: "NOT_FOUND", serverMessage: nil)
        }
        return file.versions.map {
            FileVersion(
                id: $0.id, name: $0.name, size: Swift.Int64($0.size) ?? 0,
                createdAt: SharingFormat.parseDate($0.createdAt), isCurrent: $0.isCurrent, isReplacedUnseen: $0.replacedUnseen
            )
        }
    }

    /// Forgets every saved list, because one had something the user may not see any more.
    public func forgetSavedLists() async {
        try? await apollo.clearCache()
    }

    public func canCreateSharedDrive() async throws -> Bool {
        try SharingService.data(
            from: try await apollo.fetch(query: CanCreateSharedDriveQuery(), cachePolicy: .networkOnly)
        ).canCreateSharedDrive
    }

    // MARK: Changing

    /// Puts a file on the user's list of recent files. Only a convenience, so nothing happens if it fails.
    public func noteOpened(fileId: String) async {
        _ = try? await apollo.perform(mutation: NoteOpenedMutation(fileId: fileId))
    }

    /// Gives a folder a color for everyone, or takes it away.
    public func setColor(_ color: ItemColor?, ofFolder id: String) async throws {
        let color: GraphQLNullable<GraphQLEnum<PlatriumGraphQL.ItemColor>> = color.map { .some(.init(rawValue: $0.rawValue)) } ?? .null
        _ = try SharingService.data(from: try await apollo.perform(mutation: SetFolderColorMutation(id: id, color: color)))
    }

    /// Says how confidential something is, and with it everything inside. Nil takes its tag away.
    public func setConfidentiality(_ tagId: String?, of id: String) async throws {
        let mutation = SetConfidentialityMutation(itemId: id, tagId: tagId.map { .some($0) } ?? .null)
        _ = try SharingService.data(from: try await apollo.perform(mutation: mutation))
    }

    @discardableResult
    public func createFolder(parentId: String, name: String) async throws -> String {
        try SharingService.data(
            from: try await apollo.perform(mutation: CreateFolderMutation(parentId: parentId, name: name))
        ).createFolder.id
    }

    public func rename(id: String, to name: String) async throws {
        _ = try SharingService.data(from: try await apollo.perform(mutation: RenameItemMutation(id: id, newName: name)))
    }

    public func move(id: String, to parentId: String) async throws {
        _ = try SharingService.data(from: try await apollo.perform(mutation: MoveItemMutation(id: id, newParentId: parentId)))
    }

    /// Makes an old version's contents current again, by adding a new version with them.
    public func restoreVersion(_ versionId: String, ofFile id: String) async throws {
        let mutation = RestoreFileVersionMutation(fileId: id, versionId: versionId)
        _ = try SharingService.data(from: try await apollo.perform(mutation: mutation))
    }

    /// Labels a version. An empty name takes the label away.
    public func renameVersion(_ versionId: String, ofFile id: String, to name: String) async throws {
        let mutation = RenameFileVersionMutation(fileId: id, versionId: versionId, name: .some(name))
        _ = try SharingService.data(from: try await apollo.perform(mutation: mutation))
    }

    /// Deletes a version for good. The current one can't be deleted.
    public func deleteVersion(_ versionId: String, ofFile id: String) async throws {
        let mutation = DeleteFileVersionMutation(fileId: id, versionId: versionId)
        _ = try SharingService.data(from: try await apollo.perform(mutation: mutation))
    }

    /// Copies a file. Folders can't be copied.
    public func copyFile(id: String, to parentId: String, name: String) async throws {
        let mutation = CopyFileMutation(fileId: id, newParentId: parentId, newName: name)
        _ = try SharingService.data(from: try await apollo.perform(mutation: mutation))
    }

    /// Moves something to its drive's trash.
    public func trash(ids: [String]) async throws {
        try await inBulk(ids) {
            try SharingService.data(from: try await apollo.perform(mutation: DeleteItemsMutation(ids: $0)))
                .deleteItems.first.map { SharingError(code: $0.code, serverMessage: $0.message) }
        }
    }

    /// Takes items out of the trash, back to where they were.
    public func restore(ids: [String]) async throws {
        try await inBulk(ids) {
            try SharingService.data(from: try await apollo.perform(mutation: RestoreItemsMutation(ids: $0)))
                .restoreItems.first.map { SharingError(code: $0.code, serverMessage: $0.message) }
        }
    }

    /// The most items the server changes in one call.
    static let maxBulk = 200

    /// Changes all items, as many at a time as the server takes. `send` returns the
    /// first failure. The other items are done even then, and it is thrown at the end.
    private func inBulk(_ ids: [String], send: ([String]) async throws -> SharingError?) async throws {
        var failure: SharingError?
        for start in stride(from: 0, to: ids.count, by: Self.maxBulk) {
            let failed = try await send(Array(ids[start..<min(start + Self.maxBulk, ids.count)]))
            failure = failure ?? failed
        }
        if let failure { throw failure }
    }

    /// Creates a shared drive, with the signed-in user as its Drive Admin, and returns its id.
    @discardableResult
    public func createSharedDrive(name: String) async throws -> String {
        try SharingService.data(
            from: try await apollo.perform(mutation: CreateSharedDriveMutation(name: name))
        ).createSharedDrive.id
    }

    // MARK: Mapping

    private static func entry(_ f: DriveEntryFields, role: String? = nil) -> DriveEntry {
        DriveEntry(
            id: f.id, parentId: f.parentId, name: f.name, isFolder: f.type == .folder,
            mimeType: f.asFile?.mimeType, size: f.asFile.flatMap { Swift.Int64($0.size) },
            createdAt: SharingFormat.parseDate(f.createdAt), updatedAt: SharingFormat.parseDate(f.updatedAt),
            versionId: f.asFile?.versionId, isProcessing: f.asFile?.processing ?? false,
            hasThumbnail: f.asFile?.hasThumbnail ?? false,
            capabilities: f.myCapabilities, sharedRole: role,
            color: f.asFolder?.color.flatMap { ItemColor(rawValue: $0.rawValue) },
            confidentiality: f.confidentiality.map { tag($0.fragments.tagFields) }, ownTagId: f.ownConfidentiality?.id
        )
    }

    private static func tag(_ f: TagFields) -> ConfidentialityTag {
        ConfidentialityTag(id: f.id, name: f.name, details: f.description, color: ItemColor(rawValue: f.color.rawValue))
    }
}

extension DriveStorage {
    public init(_ fields: DriveStorageFields) {
        self.init(
            files: Swift.Int64(fields.storageUsed) ?? 0, versions: Swift.Int64(fields.versionsUsed) ?? 0,
            limit: fields.storageQuota.flatMap { Swift.Int64($0) }, countsVersions: fields.countsVersions
        )
    }
}
