import FileProvider
import Observation
import PlatriumCore

/// Which files are on this device. The app stores no files of its own: the system keeps one
/// copy, the same one Finder and Files show, and our extension fetches it.
@Observable
final class LocalFiles {
    private(set) var downloaded: Set<String> = []
    private var accountId: String?
    private var watching: Task<Void, Never>?

    /// Starts over for another account.
    func follow(accountId: String?) {
        guard accountId != self.accountId else { return }
        self.accountId = accountId
        downloaded = []
        watching?.cancel()
        guard accountId != nil else { return }
        watching = Task { [weak self] in
            await self?.refresh()
            for await _ in NotificationCenter.default.notifications(named: .fileProviderMaterializedSetDidChange).map({ _ in () }) {
                await self?.refresh()
            }
        }
    }

    func refresh() async {
        guard let account = accountId, let manager = await FileProviderDomainManager.manager(forAccount: account) else { return }
        if let ids = try? await manager.materializedItemIds(), account == accountId { downloaded = ids }
    }

    /// Makes sure the file is on this device and returns where. This is what Finder and Files do when
    /// a file is opened: reading it makes the system ask the extension for it.
    func download(id: String, account: String) async throws -> ScopedFiles {
        guard let manager = await FileProviderDomainManager.manager(forAccount: account) else { throw LocalFilesError.unavailable }
        let file = ScopedFiles([try await manager.getUserVisibleURL(for: NSFileProviderItemIdentifier(id))])
        // `cancel` is meant to be called from another thread.
        nonisolated(unsafe) let coordinator = NSFileCoordinator()
        try await withTaskCancellationHandler {
            try Task.checkCancellation()
            try await withCheckedThrowingContinuation { (done: CheckedContinuation<Void, Error>) in
                coordinator.coordinate(with: [.readingIntent(with: file.urls[0])], queue: OperationQueue()) { error in
                    if let error { done.resume(throwing: error) } else { done.resume() }
                }
            }
        } onCancel: {
            coordinator.cancel()
        }
        await refresh()
        return file
    }

    /// Frees the space a file takes up here. It stays on the server.
    func removeDownload(id: String) async throws {
        guard let accountId, let manager = await FileProviderDomainManager.manager(forAccount: accountId) else {
            throw LocalFilesError.unavailable
        }
        try await manager.evictItem(identifier: NSFileProviderItemIdentifier(id))
        await refresh()
    }
}

enum LocalFilesError: LocalizedError {
    case unavailable

    var errorDescription: String? {
        #if os(macOS)
        "Platrium is turned off in Finder. Turn it on in System Settings, under Login Items & Extensions."
        #else
        "Platrium is turned off in the Files app. In Files, tap Browse, then Edit, and turn it on."
        #endif
    }
}
