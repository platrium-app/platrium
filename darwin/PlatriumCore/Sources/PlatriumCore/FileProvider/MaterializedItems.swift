import FileProvider

extension NSFileProviderManager {
    /// The items whose contents are on this device, as the system lists them.
    public func materializedItemIds() async throws -> Set<String> {
        let enumerator = enumeratorForMaterializedItems()
        defer { enumerator.invalidate() }
        var ids: Set<String> = []
        var page: NSFileProviderPage? = NSFileProviderPage(NSFileProviderPage.initialPageSortedByName as Data)
        while let current = page {
            let (found, next) = try await withCheckedThrowingContinuation { done in
                enumerator.enumerateItems(for: PageReader(done), startingAt: current)
            }
            ids.formUnion(found)
            page = next
        }
        return ids
    }
}

private final class PageReader: NSObject, NSFileProviderEnumerationObserver, @unchecked Sendable {
    typealias Done = CheckedContinuation<(Set<String>, NSFileProviderPage?), Error>
    private let lock = NSLock()
    private var done: Done?
    private var found: Set<String> = []

    init(_ done: Done) { self.done = done }

    func didEnumerate(_ updatedItems: [any NSFileProviderItemProtocol]) {
        lock.withLock { found.formUnion(updatedItems.map(\.itemIdentifier.rawValue)) }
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
