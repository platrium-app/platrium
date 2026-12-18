import Foundation
import PlatriumSDK

/// Moves file contents for one account, reporting into a `Progress`.
public struct FileTransfers: Sendable {
    private let client: PlatriumClient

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
        files.onTransferEvent(listener: ProgressListener(progress: progress) {
            if case .fileDownloadEvent(fileId) = $0 { true } else { false }
        })

        let url = directory.appending(path: UUID().uuidString)
        try Data().write(to: url)
        do {
            let handle = try FileHandle(forWritingTo: url)
            defer { try? handle.close() }
            let destination = DownloadDestination(fd: try Self.descriptorForSDK(handle))
            if size > 0 {
                try await session.streamRangeTo(
                    destination: destination, rangeStartByte: range?.lowerBound ?? 0, rangeEndByte: lastByte
                )
            }
        } catch {
            try? FileManager.default.removeItem(at: url)
            throw error
        }
        return (url, lastByte)
    }

    /// Uploads a new file and returns its id.
    public func upload(_ url: URL, named name: String, to parentId: String, progress: Progress) async throws -> String {
        let files = client.files()
        let handle = try open(url, progress: progress)
        defer { try? handle.close() }
        files.onTransferEvent(listener: ProgressListener(progress: progress) {
            if case .fileUploadEvent(parentId, name) = $0 { true } else { false }
        })
        let source = UploadSource(fileName: name, fd: try Self.descriptorForSDK(handle))
        return try await files.upload(parentId: parentId, source: source, versionName: nil).fileId
    }

    /// Uploads new contents for a file and returns the id of the version this made. It
    /// becomes the current version, whatever was current before; that one stays in the
    /// file's history, so two people saving at once lose nothing.
    public func replaceContents(of fileId: String, with url: URL, named name: String, progress: Progress) async throws -> String {
        let files = client.files()
        let handle = try open(url, progress: progress)
        defer { try? handle.close() }
        files.onTransferEvent(listener: ProgressListener(progress: progress) {
            if case .fileVersionUploadEvent(fileId, _) = $0 { true } else { false }
        })
        let source = UploadSource(fileName: name, fd: try Self.descriptorForSDK(handle))
        return try await files.overwrite(fileId: fileId, source: source, versionName: nil).versionId
    }

    private func open(_ url: URL, progress: Progress) throws -> FileHandle {
        if progress.totalUnitCount <= 0 {
            progress.totalUnitCount = Int64(try url.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0)
        }
        return try FileHandle(forReadingFrom: url)
    }

    /// The SDK closes the descriptor it is given and `FileHandle` closes its own,
    /// so the SDK gets a duplicate.
    private static func descriptorForSDK(_ handle: FileHandle) throws -> Int32 {
        let fd = dup(handle.fileDescriptor)
        guard fd >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EBADF) }
        return fd
    }
}

private final class ProgressListener: TransferEventListener {
    private let progress: Progress
    private let isMine: @Sendable (TransferMetadata) -> Bool

    init(progress: Progress, isMine: @escaping @Sendable (TransferMetadata) -> Bool) {
        self.progress = progress
        self.isMine = isMine
    }

    func onEvent(event: NetTransferEvent) {
        if isMine(event.metadata) { progress.completedUnitCount = Int64(event.bytesTransferred) }
    }
}
