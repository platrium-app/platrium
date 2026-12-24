import Foundation
import PlatriumSDK

/// What an upload made.
public struct SavedVersion: Equatable, Sendable {
    public var fileId: String
    public var versionId: String
}

/// Moves file contents for one account, reporting into a `Progress`.
public struct FileTransfers: Sendable {
    let client: PlatriumClient

    public init(client: PlatriumClient) {
        self.client = client
    }

    /// Downloads a version, or the part of it in `range`, into a new file in `directory`.
    /// A part is written at its own offset. Returns the file and the last byte it holds.
    public func download(
        fileId: String, versionId: String?, range: ClosedRange<UInt64>? = nil, into directory: URL, progress: Progress
    ) async throws -> (url: URL, lastByte: UInt64) {
        let files = client.files()
        let session = try await files.createDownloadSession(fileId: fileId, versionId: versionId)
        let size = session.fileSize()
        let lastByte = min(range?.upperBound ?? .max, size > 0 ? size - 1 : 0)

        if progress.totalUnitCount <= 0 { progress.totalUnitCount = Int64(size) }
        let listener = ProgressListener(progress: progress) {
            if case .fileDownloadEvent(fileId) = $0 { true } else { false }
        }
        let listening = files.onTransferEvent(listener: listener)
        defer { listening.cancel() }

        let url = directory.appending(path: UUID().uuidString)
        try Data().write(to: url)
        do {
            let handle = try FileHandle(forWritingTo: url)
            defer { try? handle.close() }
            let destination = DownloadDestination(fd: try Self.descriptorForSDK(handle))
            if size > 0 {
                // Cancelling a Swift task doesn't reach into the SDK.
                try await withTaskCancellationHandler {
                    try Task.checkCancellation()
                    try await session.streamRangeTo(
                        destination: destination, rangeStartByte: range?.lowerBound ?? 0, rangeEndByte: lastByte
                    )
                } onCancel: {
                    if let id = listener.transferId { Task { await cancel(id: id) } }
                }
            }
        } catch {
            try? FileManager.default.removeItem(at: url)
            throw error
        }
        return (url, lastByte)
    }

    /// Uploads a new file.
    public func upload(_ url: URL, named name: String, to parentId: String, progress: Progress) async throws -> SavedVersion {
        try await send(url, named: name, progress: progress) {
            if case .fileUploadEvent(parentId, name) = $0 { true } else { false }
        } with: { files, source in
            try await files.upload(parentId: parentId, source: source, versionName: nil)
        }
    }

    /// Saves new contents of a file. `base` is the version they were made from.
    ///
    /// They become the current version, whatever was current before. If that wasn't `base`,
    /// it stays in the file's history, marked, so two people saving at once lose nothing.
    /// With `failOnConflict` the server refuses instead.
    public func save(
        _ url: URL, to fileId: String, base: String?, failOnConflict: Bool = false, progress: Progress
    ) async throws -> SavedVersion {
        try await send(url, named: url.lastPathComponent, progress: progress) {
            if case .fileVersionUploadEvent(fileId, _) = $0 { true } else { false }
        } with: { files, source in
            if failOnConflict, let base {
                return try await files.uploadVersion(fileId: fileId, baseVersionId: base, source: source, versionName: nil)
            }
            return try await files.overwrite(fileId: fileId, source: source, versionName: nil, baseVersionId: base)
        }
    }

    private func send(
        _ url: URL, named name: String, progress: Progress, isMine: @escaping @Sendable (TransferMetadata) -> Bool,
        with request: @Sendable (Api, UploadSource) async throws -> UploadResult
    ) async throws -> SavedVersion {
        let files = client.files()
        let handle = try open(url, progress: progress)
        defer { try? handle.close() }
        let listener = ProgressListener(progress: progress, isMine: isMine)
        let listening = files.onTransferEvent(listener: listener)
        defer { listening.cancel() }
        let source = UploadSource(fileName: name, fd: try Self.descriptorForSDK(handle))
        // Cancelling a Swift task doesn't reach into the SDK.
        let result = try await withTaskCancellationHandler {
            try await request(files, source)
        } onCancel: {
            if let id = listener.transferId { Task { await cancel(id: id) } }
        }
        return SavedVersion(fileId: result.fileId, versionId: result.versionId)
    }

    private func open(_ url: URL, progress: Progress) throws -> FileHandle {
        if progress.totalUnitCount <= 0 {
            progress.totalUnitCount = Int64(try url.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0)
        }
        return try FileHandle(forReadingFrom: url)
    }

    /// The SDK closes the descriptor it is given and `FileHandle` closes its own,
    /// so the SDK gets a duplicate.
    static func descriptorForSDK(_ handle: FileHandle) throws -> Int32 {
        let fd = dup(handle.fileDescriptor)
        guard fd >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EBADF) }
        return fd
    }
}

private final class ProgressListener: TransferEventListener, @unchecked Sendable {
    private let progress: Progress
    private let isMine: @Sendable (TransferMetadata) -> Bool

    init(progress: Progress, isMine: @escaping @Sendable (TransferMetadata) -> Bool) {
        self.progress = progress
        self.isMine = isMine
    }

    private let lock = NSLock()
    private var seenId: String?
    /// Known once the transfer has started.
    var transferId: String? { lock.withLock { seenId } }

    func onEvent(event: NetTransferEvent) {
        guard isMine(event.metadata) else { return }
        lock.withLock { seenId = event.transferId }
        progress.completedUnitCount = Int64(event.bytesTransferred)
    }
}
