import Foundation
import PlatriumSDK

/// Files and folders picked on this device, as the SDK wants them for an upload.
public struct LocalTree: Sendable {
    public struct File: Hashable, Sendable {
        /// Where it goes, relative to the folder uploaded into: "Photos/Trip/a.jpg".
        public var path: String
        public var url: URL
        public var size: UInt64
    }

    public private(set) var files: [File] = []
    public private(set) var folders: [String] = []

    public var isEmpty: Bool { files.isEmpty && folders.isEmpty }

    /// Walks the folders among `urls`. This reads the disk, so call it off the main thread.
    public init(_ urls: [URL]) throws {
        var taken = Set<String>()
        for url in urls {
            // Two picked items can have the same name; inside the batch a path must be unique.
            let name = DriveName.unique(url.lastPathComponent, avoiding: taken)
            taken.insert(name)
            try add(url, at: name)
        }
    }

    private mutating func add(_ url: URL, at path: String) throws {
        let values = try url.resourceValues(forKeys: [.isDirectoryKey, .isRegularFileKey, .fileSizeKey])
        if values.isDirectory == true {
            folders.append(path)
            let children = try FileManager.default.contentsOfDirectory(at: url, includingPropertiesForKeys: [.isDirectoryKey, .fileSizeKey])
            for child in children.sorted(by: { $0.lastPathComponent < $1.lastPathComponent }) where child.lastPathComponent != ".DS_Store" {
                try add(child, at: path + "/" + child.lastPathComponent)
            }
        } else if values.isRegularFile == true {
            files.append(File(path: path, url: url, size: UInt64(values.fileSize ?? 0)))
        }
        // Links, sockets and the like have no contents to upload.
    }

    /// The same for what an upload of this tree left behind: the items at `failed`, each in
    /// the folder it belongs in. `created` has the folders the upload did make, by path, so
    /// trying again doesn't make them twice.
    func leftover(failed: Set<String>, created: [String: String], in parentId: String) -> [UploadJob] {
        var jobs: [UploadJob] = []
        func place(_ path: String, _ add: (inout LocalTree, String) -> Void) {
            let parts = path.split(separator: "/").map(String.init)
            var target = parentId, rest = path
            for depth in stride(from: parts.count - 1, to: 0, by: -1) {
                if let id = created[parts[..<depth].joined(separator: "/")] {
                    target = id
                    rest = parts[depth...].joined(separator: "/")
                    break
                }
            }
            if !jobs.contains(where: { $0.parentId == target }) { jobs.append(UploadJob(parentId: target, tree: LocalTree())) }
            add(&jobs[jobs.firstIndex { $0.parentId == target }!].tree, rest)
        }
        for path in folders where failed.contains(path) { place(path) { $0.folders.append($1) } }
        for file in files where failed.contains(file.path) {
            place(file.path) { $0.files.append(File(path: $1, url: file.url, size: file.size)) }
        }
        return jobs
    }

    private init() {}
}

/// A tree and the folder it goes into.
public struct UploadJob: Sendable {
    public var parentId: String
    public var tree: LocalTree

    public init(parentId: String, tree: LocalTree) {
        self.parentId = parentId
        self.tree = tree
    }
}

/// An item of a transfer that didn't make it. The others did.
public struct TransferFailure: Hashable, Sendable {
    public var path: String
    public var message: String
}

public extension FileTransfers {
    /// Uploads a tree into a folder as one transfer, whose progress events carry `id`.
    /// Returns what could not be uploaded, and the jobs that would try just that again.
    func upload(_ job: UploadJob, id: String) async throws -> (failures: [TransferFailure], leftover: [UploadJob]) {
        let tree = job.tree
        let batch = UploadBatch(opener: TreeOpener())
        for folder in tree.folders { batch.addDirectory(path: folder) }
        for file in tree.files { batch.addFile(path: file.path, size: file.size, token: file.url.path(percentEncoded: false)) }
        let result = try await client.files().uploadBatch(
            parentId: job.parentId, batch: batch, options: UploadOptions(versionName: nil, label: nil, transferId: id)
        )
        let failures = result.outcomes.filter { $0.status == .failed }
            .map {
                TransferFailure(path: $0.path, message: $0.failure == .storageFull
                    ? SharingFormat.storageFull($0.message ?? "") : $0.message ?? "Unknown error")
            }
        let created = Dictionary(result.folders.map { ($0.path, $0.folderId) }, uniquingKeysWith: { first, _ in first })
        return (failures, tree.leftover(failed: Set(failures.map(\.path)), created: created, in: job.parentId))
    }

    /// Saves files and folders into a folder on this device, as one transfer whose progress
    /// events carry `id`. Never replaces what is already there. Returns what failed.
    func save(_ itemIds: [String], into folder: URL, id: String) async throws -> [TransferFailure] {
        let request = DownloadRequest(items: itemIds.map { DownloadItem(id: $0, versionId: nil) }, label: nil, transferId: id)
        let sink = FolderSink(folder)
        do {
            let result = try await client.files().downloadBatch(request: request, destination: .tree(sink: sink))
            sink.discardUnfinished()
            return result.failures.map { TransferFailure(path: $0.path, message: $0.message) }
        } catch {
            sink.discardUnfinished()
            throw error
        }
    }

    /// Stops an upload or a download by the `id` it was started with.
    func cancel(id: String) async {
        await client.files().cancelUpload(clientFileId: id)
    }
}

private final class TreeOpener: FileOpener {
    func openFile(token: String) -> Int32 { open(token, O_RDONLY | O_CLOEXEC) }
}

/// Creates what the SDK downloads inside one folder on this device.
final class FolderSink: DownloadSink, @unchecked Sendable {
    private let root: URL
    private let lock = NSLock()
    /// What the top-level names became, where something with that name already existed.
    private var topNames: [String: String] = [:]
    private var unfinished: [String: URL] = [:]

    init(_ root: URL) { self.root = root }

    func createDir(path: String) -> Bool {
        guard let url = location(of: path) else { return false }
        return (try? FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)) != nil
    }

    func openForWrite(path: String, size: UInt64) -> Int32 {
        guard let url = location(of: path) else { return -1 }
        try? FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        // O_EXCL and O_NOFOLLOW: never write over, or through a link to, something that was there.
        let fd = open(url.path(percentEncoded: false), O_WRONLY | O_CREAT | O_EXCL | O_NOFOLLOW | O_CLOEXEC, 0o644)
        if fd >= 0 { lock.withLock { unfinished[path] = url } }
        return fd
    }

    func finished(path: String, ok: Bool) {
        guard let url = lock.withLock({ unfinished.removeValue(forKey: path) }), !ok else { return }
        try? FileManager.default.removeItem(at: url)
    }

    /// Removes the partly written files a cancelled or failed download left.
    func discardUnfinished() {
        let left = lock.withLock { () -> [URL] in
            defer { unfinished = [:] }
            return Array(unfinished.values)
        }
        for url in left { try? FileManager.default.removeItem(at: url) }
    }

    /// Names come from the server, so a path must not be able to leave `root`.
    private func location(of path: String) -> URL? {
        var parts = path.split(separator: "/", omittingEmptySubsequences: false).map(String.init)
        guard !parts.isEmpty, parts.allSatisfy({ !$0.isEmpty && $0 != "." && $0 != ".." && !$0.contains("\0") }) else { return nil }
        parts[0] = lock.withLock {
            if let name = topNames[parts[0]] { return name }
            let existing = (try? FileManager.default.contentsOfDirectory(atPath: root.path(percentEncoded: false))) ?? []
            let name = DriveName.unique(parts[0], avoiding: Set(existing).union(topNames.values))
            topNames[parts[0]] = name
            return name
        }
        return parts.reduce(root) { $0.appending(path: $1) }
    }
}
