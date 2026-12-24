import FileProvider
import os
import PlatriumCore

private let logger = Logger(subsystem: "org.platrium.FSExtension", category: "Enumerator")

/// Lists one folder while the user looks at it, the drives at the top of the domain, or
/// the trash.
final class FolderEnumerator: NSObject, NSFileProviderEnumerator {
    private let folder: NSFileProviderItemIdentifier
    private let session: DomainSession
    private let watching: Task<Void, Never>

    init(folder: NSFileProviderItemIdentifier, session: DomainSession, manager: NSFileProviderManager?) {
        self.folder = folder
        self.session = session
        // Not every server sends push notifications, and Apple may delay them. The system
        // keeps this enumerator while the folder is on screen, so until then look for
        // changes ourselves.
        watching = Task {
            while true {
                do { try await Task.sleep(for: .seconds(20)) } catch { return }
                try? await manager?.signalEnumerator(for: .workingSet)
            }
        }
    }

    deinit { watching.cancel() }

    func invalidate() { watching.cancel() }

    func enumerateItems(for observer: NSFileProviderEnumerationObserver, startingAt page: NSFileProviderPage) {
        Task {
            do {
                let (entries, next) = try await entries(at: page)
                observer.didEnumerate(entries.map { FileProviderItem($0) })
                observer.finishEnumerating(upTo: next.map { NSFileProviderPage(Data($0.utf8)) })
            } catch {
                logger.error("Listing \(self.folder.rawValue, privacy: .public) failed: \(String(describing: error), privacy: .public)")
                observer.finishEnumeratingWithError(FileProviderErrors.reading(error, id: folder))
            }
        }
    }

    private func entries(at page: NSFileProviderPage) async throws -> ([DriveEntry], next: String?) {
        switch folder {
        case .rootContainer: return (try await session.sync.drives(), nil)
        case .trashContainer: return (try await session.sync.trash(), nil)
        default:
            // The system's two starting pages mean "from the top"; any other page is a cursor we returned.
            let isFirst = page == NSFileProviderPage.initialPageSortedByName as NSFileProviderPage
                || page == NSFileProviderPage.initialPageSortedByDate as NSFileProviderPage
            let result = try await session.sync.contents(
                of: folder.rawValue, after: isFirst ? nil : String(data: page.rawValue, encoding: .utf8)
            )
            return (result.entries, result.nextCursor)
        }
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
                let folders = try await manager?.materializedItemIds(foldersOnly: true) ?? []
                let entries = try await session.sync.everything(onDisk: Array(folders))
                for start in stride(from: 0, to: entries.count, by: Self.batchSize) {
                    observer.didEnumerate(entries[start..<min(start + Self.batchSize, entries.count)].map { FileProviderItem($0) })
                }
                observer.finishEnumerating(upTo: nil)
            } catch {
                logger.error("Listing the working set failed: \(String(describing: error), privacy: .public)")
                observer.finishEnumeratingWithError(FileProviderErrors.reading(error, id: .workingSet))
            }
        }
    }

    func currentSyncAnchor(completionHandler: @escaping (NSFileProviderSyncAnchor?) -> Void) {
        Task {
            do {
                completionHandler(NSFileProviderSyncAnchor(try await session.sync.currentAnchor()))
            } catch {
                logger.error("No sync anchor: \(String(describing: error), privacy: .public)")
                completionHandler(nil)
            }
        }
    }

    func enumerateChanges(for observer: NSFileProviderChangeObserver, from anchor: NSFileProviderSyncAnchor) {
        Task {
            do {
                guard let changes = try await session.sync.changes(since: anchor.rawValue, limit: Self.batchSize) else {
                    throw NSFileProviderError(.syncAnchorExpired)
                }
                logger.info("\(changes.updated.count) changed, \(changes.deleted.count) deleted")
                observer.didUpdate(changes.updated.map { FileProviderItem($0) })
                observer.didDeleteItems(withIdentifiers: changes.deleted.map { .init($0) })
                observer.finishEnumeratingChanges(upTo: NSFileProviderSyncAnchor(changes.anchor), moreComing: changes.more)
            } catch {
                logger.error("Looking for changes failed: \(String(describing: error), privacy: .public)")
                observer.finishEnumeratingWithError(FileProviderErrors.reading(error, id: .workingSet))
            }
        }
    }
}
