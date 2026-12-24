import FileProvider
import UniformTypeIdentifiers

extension NSFileProviderManager {
    /// The items whose contents are on this device, as the system lists them.
    public func materializedItemIds(foldersOnly: Bool = false) async throws -> Set<String> {
        let items = try await Self.read(enumeratorForMaterializedItems())
        return Set(items.filter { !foldersOnly || $0.contentType?.conforms(to: .directory) == true }.map(\.id))
    }

    /// Changes that are not on the server yet.
    public func pendingItems() async throws -> [PendingItem] {
        try await Self.read(enumeratorForPendingItems())
    }

    private static func read(_ enumerator: any NSFileProviderEnumerator) async throws -> [PendingItem] {
        defer { enumerator.invalidate() }
        var items: [PendingItem] = []
        var page: NSFileProviderPage? = NSFileProviderPage(NSFileProviderPage.initialPageSortedByName as Data)
        while let current = page {
            let (found, next) = try await withCheckedThrowingContinuation { done in
                enumerator.enumerateItems(for: PageReader(done), startingAt: current)
            }
            items += found
            page = next
        }
        return items
    }
}

/// An item as the system lists it.
public struct PendingItem: Identifiable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var contentType: UTType?
    /// Why it didn't work the last time.
    public var error: String?
}

private final class PageReader: NSObject, NSFileProviderEnumerationObserver, @unchecked Sendable {
    typealias Done = CheckedContinuation<([PendingItem], NSFileProviderPage?), Error>
    private let lock = NSLock()
    private var done: Done?
    private var found: [PendingItem] = []

    init(_ done: Done) { self.done = done }

    func didEnumerate(_ updatedItems: [any NSFileProviderItemProtocol]) {
        let containers: [NSFileProviderItemIdentifier] = [.rootContainer, .trashContainer, .workingSet]
        let items = updatedItems.filter { !containers.contains($0.itemIdentifier) }.map {
            PendingItem(
                id: $0.itemIdentifier.rawValue, name: $0.filename, contentType: $0.contentType ?? nil,
                error: ($0.uploadingError ?? nil)?.localizedDescription
            )
        }
        lock.withLock { found += items }
    }

    func finishEnumerating(upTo nextPage: NSFileProviderPage?) {
        let (done, found) = lock.withLock { (take(), self.found) }
        done?.resume(returning: (found, nextPage))
    }

    func finishEnumeratingWithError(_ error: any Error) {
        lock.withLock { take() }?.resume(throwing: error)
    }

    /// A continuation may only be used once.
    private func take() -> Done? {
        defer { done = nil }
        return done
    }
}
