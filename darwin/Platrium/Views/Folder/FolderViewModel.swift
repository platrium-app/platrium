import PlatriumCore
import SwiftUI

/// A paged list of files and folders: a folder's contents, or what is shared with the user.
@MainActor
@Observable
final class FolderViewModel {
    private(set) var items: [DriveEntry] = []
    private(set) var isLoading = true
    private(set) var errorMessage: String?
    /// The server can't be reached, so this is the list as it was the last time.
    private(set) var isOffline = false
    private(set) var nextCursor: String?
    /// The folder being shown. Nil in "Shared with me", or until it has loaded.
    private(set) var folder: DriveEntry?
    /// The folders from the drive down to this one, as far up as the user can see.
    private(set) var path: [DriveEntryDetails.Folder] = []

    private var isLoadingMore = false
    /// Bumped by every load, so an answer that arrives late can't replace a newer one.
    private var generation = 0

    func item(id: String) -> DriveEntry? {
        items.first { $0.id == id }
    }

    /// Starts over, showing the loading state.
    func load(_ source: DriveEntrySource, using service: DriveService) async {
        items = []
        nextCursor = nil
        folder = nil
        path = []
        errorMessage = nil
        isOffline = false
        isLoading = true
        generation += 1
        let mine = generation
        // Show the last list while the new one is on its way.
        if let saved = try? await Self.read(source, using: service, atLeast: .max, saved: true), mine == generation {
            show(saved)
            isLoading = false
        }
        guard mine == generation else { return }
        await fetch(source, using: service, atLeast: items.count)
    }

    /// Reads the list again but keeps showing the old one until the new one is here.
    func refresh(_ source: DriveEntrySource, using service: DriveService) async {
        await fetch(source, using: service, atLeast: items.count)
    }

    private func fetch(_ source: DriveEntrySource, using service: DriveService, atLeast count: Int) async {
        generation += 1
        let mine = generation
        isLoadingMore = false
        do {
            let list = try await Self.read(source, using: service, atLeast: count, saved: false)
            guard mine == generation else { return }
            show(list)
            errorMessage = nil
            isOffline = false
        } catch {
            guard mine == generation, !Self.isCancellation(error) else { return }
            errorMessage = error.localizedDescription
            isOffline = error is URLError
            if (error as? SharingError)?.isDenied == true {
                items = []
                nextCursor = nil
                await service.forgetSavedLists()
            }
        }
        isLoading = false
    }

    private typealias List = (items: [DriveEntry], nextCursor: String?, folder: DriveEntryDetails?)

    private static func read(
        _ source: DriveEntrySource, using service: DriveService, atLeast count: Int, saved: Bool
    ) async throws -> List {
        async let folder = Self.folder(of: source, using: service, saved: saved)
        var page = try await service.entries(in: source, saved: saved)
        var loaded = page.entries
        while loaded.count < count, let cursor = page.nextCursor {
            do { page = try await service.entries(in: source, after: cursor, saved: saved) } catch where saved {
                // The rest was never read. Without a cursor nobody asks for it.
                return (loaded, nil, await folder)
            }
            loaded += page.entries
        }
        return (loaded, page.nextCursor, await folder)
    }

    private func show(_ list: List) {
        items = Self.unique(list.items)
        nextCursor = list.nextCursor
        folder = list.folder?.entry
        path = list.folder.map { $0.path + [.init(id: $0.entry.id, name: $0.entry.name)] } ?? []
    }

    func loadMore(_ source: DriveEntrySource, using service: DriveService) async {
        guard let cursor = nextCursor, !isLoadingMore else { return }
        let mine = generation
        isLoadingMore = true
        defer { if mine == generation { isLoadingMore = false } }
        do {
            let page = try await service.entries(in: source, after: cursor)
            guard mine == generation else { return }
            items = Self.unique(items + page.entries)
            nextCursor = page.nextCursor
        } catch {
            guard mine == generation, !Self.isCancellation(error) else { return }
            errorMessage = error.localizedDescription
        }
    }

    /// The contents are still worth showing when the folder's own details fail to load.
    private static func folder(of source: DriveEntrySource, using service: DriveService, saved: Bool) async -> DriveEntryDetails? {
        guard case .folder(let id) = source else { return nil }
        return try? await service.details(id: id, saved: saved)
    }

    private static func isCancellation(_ error: Error) -> Bool {
        error is CancellationError || (error as? URLError)?.code == .cancelled
    }

    private static func unique(_ entries: [DriveEntry]) -> [DriveEntry] {
        var seen = Set<String>()
        return entries.filter { seen.insert($0.id).inserted }
    }
}
