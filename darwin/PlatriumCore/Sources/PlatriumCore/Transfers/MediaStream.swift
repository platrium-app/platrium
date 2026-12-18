import AVFoundation
import PlatriumSDK
import UniformTypeIdentifiers

/// A video or sound that plays straight from the server. The player asks for the bytes it
/// needs next and gets exactly those, so it starts right away, can seek, and nothing is saved.
public final class MediaStream: Sendable {
    nonisolated(unsafe) public let asset: AVURLAsset
    // The asset doesn't keep its delegate alive.
    private let loader: MediaLoader

    /// Whether the system's player understands this kind of file. It doesn't play MKV or WebM, say.
    public static func canPlay(_ entry: DriveEntry) -> Bool {
        guard !entry.isFolder, let type = entry.contentType, type.conforms(to: .audiovisualContent) else { return false }
        return AVURLAsset.audiovisualTypes().contains { UTType($0.rawValue).map(type.conforms(to:)) ?? false }
    }

    public static func open(_ entry: DriveEntry, client: PlatriumClient) async throws -> MediaStream {
        let session = try await client.files().createDownloadSession(fileId: entry.id, versionId: entry.versionId)
        return MediaStream(session: session, type: entry.contentType ?? .data)
    }

    private init(session: DownloadSession, type: UTType) {
        loader = MediaLoader(session: session, type: type)
        // A scheme the system can't load itself makes it ask the delegate.
        asset = AVURLAsset(url: URL(string: "platrium-media:///file")!)
        asset.resourceLoader.setDelegate(loader, queue: loader.queue)
    }
}

extension DriveEntry {
    /// What kind of file it is: as the server says, or else going by the name.
    public var contentType: UTType? {
        if isFolder { return .folder }
        if let type = mimeType.flatMap({ UTType(mimeType: $0) }), type != .data { return type }
        return UTType(filenameExtension: (name as NSString).pathExtension)
    }
}

private final class MediaLoader: NSObject, AVAssetResourceLoaderDelegate, @unchecked Sendable {
    let queue = DispatchQueue(label: "org.platrium.media")
    private let session: DownloadSession
    private let type: UTType
    /// Only touched on `queue`.
    private var reads: [ObjectIdentifier: Task<Void, Never>] = [:]

    init(session: DownloadSession, type: UTType) {
        self.session = session
        self.type = type
    }

    deinit { reads.values.forEach { $0.cancel() } }

    func resourceLoader(
        _ resourceLoader: AVAssetResourceLoader, shouldWaitForLoadingOfRequestedResource request: AVAssetResourceLoadingRequest
    ) -> Bool {
        let size = session.fileSize()
        if let info = request.contentInformationRequest {
            info.contentType = type.identifier
            info.contentLength = Int64(size)
            info.isByteRangeAccessSupported = true
        }
        guard let data = request.dataRequest else {
            request.finishLoading()
            return true
        }
        let start = UInt64(max(0, data.currentOffset))
        let wanted = data.requestsAllDataToEndOfResource ? size : UInt64(max(0, data.requestedOffset)) + UInt64(data.requestedLength)
        let end = min(wanted, size)
        let pending = Pending(request: request)
        let key = ObjectIdentifier(request)
        let (session, queue) = (session, queue)
        reads[key] = Task { [weak self] in
            var failure: Error?
            var at = start
            // Small pieces, so playback starts with the first one, and a seek wastes little.
            while at < end, !Task.isCancelled {
                do {
                    let piece = try await session.readRange(start: at, end: min(at + 512 * 1024, end) - 1)
                    guard !piece.isEmpty else { throw URLError(.networkConnectionLost) }
                    queue.sync { if !pending.request.isCancelled { pending.request.dataRequest?.respond(with: piece) } }
                    at += UInt64(piece.count)
                } catch {
                    failure = error
                    break
                }
            }
            queue.async { [failure] in
                self?.reads[key] = nil
                guard !pending.request.isCancelled, !pending.request.isFinished else { return }
                if let failure { pending.request.finishLoading(with: failure) } else { pending.request.finishLoading() }
            }
        }
        return true
    }

    func resourceLoader(_ resourceLoader: AVAssetResourceLoader, didCancel request: AVAssetResourceLoadingRequest) {
        reads.removeValue(forKey: ObjectIdentifier(request))?.cancel()
    }

    /// Loading requests are only used on `queue`.
    private struct Pending: @unchecked Sendable { let request: AVAssetResourceLoadingRequest }
}
