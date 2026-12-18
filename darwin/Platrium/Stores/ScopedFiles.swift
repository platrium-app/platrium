import Foundation

/// Files outside the app's own folders that the user let it use. Access lasts as long as this does.
final class ScopedFiles: Sendable {
    let urls: [URL]
    private let opened: [URL]
    private let temporary: URL?

    /// `temporary` is a folder made just for these files, deleted along with this.
    init(_ urls: [URL], temporary: URL? = nil) {
        self.urls = urls
        self.temporary = temporary
        // False only means there was nothing to open.
        opened = urls.filter { $0.startAccessingSecurityScopedResource() }
    }

    deinit {
        opened.forEach { $0.stopAccessingSecurityScopedResource() }
        if let temporary { try? FileManager.default.removeItem(at: temporary) }
    }
}
