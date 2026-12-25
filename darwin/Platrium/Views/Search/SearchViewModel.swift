import PlatriumCore
import SwiftUI

/// Finds files and folders while the user types.
@MainActor
@Observable
final class SearchViewModel {
    /// Everything that decides what is found.
    struct Query: Hashable {
        var text = ""
        var filters = SearchFilters()
        /// The user is done typing, so short words are looked for inside names too.
        var isFinal = false
        var folderId: String?

        var isEmpty: Bool { text.isEmpty && filters.isEmpty }
    }

    private(set) var hits: [SearchHit] = []
    private(set) var nextCursor: String?
    private(set) var narrowed: SearchPage.Narrowing?
    /// What `hits` are of. They stay on screen until there are new ones.
    private(set) var shown = Query()
    private(set) var errorMessage: String?
    private(set) var isSearching = false
    /// The files to offer before anything is typed.
    private(set) var recent: [DriveEntry] = []

    /// Cancel this to stop the search, as a `task(id:)` does with the older one.
    func search(_ query: Query, using service: DriveService) async {
        if query.isEmpty {
            clear()
            return
        }
        // It is here already, when the user comes back from something they opened.
        if query == shown, errorMessage == nil { return }
        isSearching = true
        if query.text != shown.text, !query.isFinal {
            try? await Task.sleep(for: .milliseconds(200))
        }
        await read(query, atLeast: 1, using: service)
    }

    /// Searches again after something changed, and keeps as many results.
    func refresh(using service: DriveService) async {
        if !shown.isEmpty { await read(shown, atLeast: hits.count, using: service) }
    }

    private func read(_ query: Query, atLeast count: Int, using service: DriveService) async {
        guard !Task.isCancelled else { return }
        do {
            var page = try await Self.page(of: query, using: service)
            var found = page.hits
            while found.count < count, let cursor = page.nextCursor {
                page = try await Self.page(of: query, after: cursor, using: service)
                found += page.hits
            }
            guard !Task.isCancelled else { return }
            show(found, page)
            shown = query
        } catch {
            guard !Task.isCancelled else { return }
            show([], nil)
            shown = query
            errorMessage = error.localizedDescription
        }
        isSearching = false
    }

    func loadMore(using service: DriveService) async {
        guard let nextCursor else { return }
        let query = shown
        do {
            let page = try await Self.page(of: query, after: nextCursor, using: service)
            guard query == shown, nextCursor == self.nextCursor else { return }
            show(hits + page.hits, page)
        } catch {
            guard !Task.isCancelled, query == shown else { return }
            errorMessage = error.localizedDescription
        }
    }

    func loadRecent(using service: DriveService) async {
        if let page = try? await service.entries(in: .recent, pageSize: 8) { recent = page.entries }
    }

    /// Another account finds other things.
    func reset() {
        clear()
        recent = []
    }

    private func clear() {
        show([], nil)
        shown = Query()
        isSearching = false
    }

    private func show(_ found: [SearchHit], _ last: SearchPage?) {
        var seen = Set<String>()
        hits = found.filter { seen.insert($0.id).inserted }
        nextCursor = last?.nextCursor
        narrowed = last?.narrowed
        errorMessage = nil
    }

    private static func page(of query: Query, after cursor: String? = nil, using service: DriveService) async throws -> SearchPage {
        try await service.search(
            query.text, filters: query.filters, currentFolderId: query.folderId, typing: !query.isFinal, after: cursor
        )
    }
}
