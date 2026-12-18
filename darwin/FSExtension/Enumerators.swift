import FileProvider
import os
import PlatriumCore
import UniformTypeIdentifiers

private let logger = Logger(subsystem: "org.platrium.FSExtension", category: "Enumerator")

/// Lists one folder while the user looks at it, or the drives at the top of the domain.
final class FolderEnumerator: NSObject, NSFileProviderEnumerator {
    private let folder: NSFileProviderItemIdentifier
    private let session: DomainSession

    init(folder: NSFileProviderItemIdentifier, session: DomainSession) {
        self.folder = folder
        self.session = session
    }

    func invalidate() {}

    func enumerateItems(for observer: NSFileProviderEnumerationObserver, startingAt page: NSFileProviderPage) {
        Task {
            do {
                let (entries, next) = try await entries(at: page)
                try? await session.tracker.note(entries)
                observer.didEnumerate(entries.map(FileProviderItem.init))
                observer.finishEnumerating(upTo: next.map { NSFileProviderPage(Data($0.utf8)) })
            } catch {
                logger.error("Listing \(self.folder.rawValue, privacy: .public) failed: \(String(describing: error), privacy: .public)")
                observer.finishEnumeratingWithError(FileProviderErrors.reading(error, id: folder))
            }
        }
    }

    private func entries(at page: NSFileProviderPage) async throws -> ([DriveEntry], next: String?) {
        if folder == .rootContainer { return (try await session.drives.driveRoots(), nil) }
        // The system's two starting pages mean "from the top"; any other page is a cursor we returned.
        let isFirst = page == NSFileProviderPage.initialPageSortedByName as NSFileProviderPage
            || page == NSFileProviderPage.initialPageSortedByDate as NSFileProviderPage
        let result = try await session.drives.entries(
            in: .folder(id: folder.rawValue), after: isFirst ? nil : String(data: page.rawValue, encoding: .utf8)
        )
        return (result.entries, result.nextCursor)
    }

    // Changes reach the system through the working set. Asked about a single folder,
    // the answer is to list it again.
    func currentSyncAnchor(completionHandler: @escaping (NSFileProviderSyncAnchor?) -> Void) {
        completionHandler(nil)
    }

    func enumerateChanges(for observer: NSFileProviderChangeObserver, from anchor: NSFileProviderSyncAnchor) {
        observer.finishEnumeratingWithError(NSFileProviderError(.syncAnchorExpired))
    }
}

/// Everything the system keeps on disk, and what changed in it since it last asked.
final class WorkingSetEnumerator: NSObject, NSFileProviderEnumerator {
    private static let batchSize = 200

    private let session: DomainSession
    private let manager: NSFileProviderManager?

    init(session: DomainSession, manager: NSFileProviderManager?) {
        self.session = session
        self.manager = manager
    }

    func invalidate() {}

    func enumerateItems(for observer: NSFileProviderEnumerationObserver, startingAt page: NSFileProviderPage) {
        Task {
            do {
                let entries = try await session.tracker.everything(in: try await foldersOnDisk())
                Self.inBatches(entries) { observer.didEnumerate($0.map(FileProviderItem.init)) }
                observer.finishEnumerating(upTo: nil)
            } catch {
                logger.error("Listing the working set failed: \(String(describing: error), privacy: .public)")
                observer.finishEnumeratingWithError(FileProviderErrors.reading(error, id: .workingSet))
            }
        }
    }

    func currentSyncAnchor(completionHandler: @escaping (NSFileProviderSyncAnchor?) -> Void) {
        Task { completionHandler((try? await session.tracker.currentAnchor()).map { NSFileProviderSyncAnchor($0) }) }
    }

    func enumerateChanges(for observer: NSFileProviderChangeObserver, from anchor: NSFileProviderSyncAnchor) {
        Task {
            do {
                guard let changes = try await session.tracker.changes(since: anchor.rawValue, in: try await foldersOnDisk()) else {
                    throw NSFileProviderError(.syncAnchorExpired)
                }
                logger.info("\(changes.updated.count) changed, \(changes.deleted.count) deleted")
                Self.inBatches(changes.updated) { observer.didUpdate($0.map(FileProviderItem.init)) }
                Self.inBatches(changes.deleted) { observer.didDeleteItems(withIdentifiers: $0.map { .init($0) }) }
                observer.finishEnumeratingChanges(upTo: NSFileProviderSyncAnchor(changes.anchor), moreComing: false)
            } catch {
                logger.error("Looking for changes failed: \(String(describing: error), privacy: .public)")
                observer.finishEnumeratingWithError(FileProviderErrors.reading(error, id: .workingSet))
            }
        }
    }

    private func foldersOnDisk() async throws -> [String] {
        guard let manager else { return [] }
        return try await withCheckedThrowingContinuation { continuation in
            FolderCollector(manager.enumeratorForMaterializedItems(), continuation).start()
        }
    }

    private static func inBatches<Element>(_ elements: [Element], _ body: (ArraySlice<Element>) -> Void) {
        for start in stride(from: 0, to: elements.count, by: batchSize) {
            body(elements[start..<min(start + batchSize, elements.count)])
        }
    }
}

/// Reads the ids of the folders out of the system's list of what is on disk.
private final class FolderCollector: NSObject, NSFileProviderEnumerationObserver {
    private let enumerator: NSFileProviderEnumerator
    private let continuation: CheckedContinuation<[String], Error>
    private var folders: [String] = []

    init(_ enumerator: NSFileProviderEnumerator, _ continuation: CheckedContinuation<[String], Error>) {
        self.enumerator = enumerator
        self.continuation = continuation
    }

    func start() {
        enumerator.enumerateItems(for: self, startingAt: NSFileProviderPage.initialPageSortedByName as NSFileProviderPage)
    }

    func didEnumerate(_ items: [NSFileProviderItem]) {
        let system: [NSFileProviderItemIdentifier] = [.rootContainer, .trashContainer, .workingSet]
        folders += items
            .filter { $0.contentType?.conforms(to: .directory) == true && !system.contains($0.itemIdentifier) }
            .map(\.itemIdentifier.rawValue)
    }

    func finishEnumerating(upTo nextPage: NSFileProviderPage?) {
        if let nextPage {
            enumerator.enumerateItems(for: self, startingAt: nextPage)
        } else {
            enumerator.invalidate()
            continuation.resume(returning: folders)
        }
    }

    func finishEnumeratingWithError(_ error: Error) {
        enumerator.invalidate()
        continuation.resume(throwing: error)
    }
}
