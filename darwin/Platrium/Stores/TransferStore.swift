import Foundation
import Observation
import PlatriumCore
import PlatriumSDK
#if os(iOS)
import UIKit
#endif

/// The account a transfer runs for. It keeps its own client, so switching accounts doesn't stop it.
struct TransferContext {
    let accountId: String
    let client: PlatriumClient
}

struct Transfer: Identifiable {
    enum Kind { case upload, save, download }
    enum State {
        case preparing
        case running
        case done
        /// Some items didn't make it; the others did.
        case partlyFailed([TransferFailure])
        case failed(String)
        case cancelled
    }

    let id = UUID()
    let kind: Kind
    var title: String
    var state = State.preparing
    var bytes: UInt64 = 0
    var totalBytes: UInt64 = 0
    var filesDone = 0
    var filesTotal = 0
    var canRetry = false

    var isActive: Bool {
        switch state {
        case .preparing, .running: true
        default: false
        }
    }
    /// Nil while it isn't known how much there is to do.
    var fraction: Double? { totalBytes > 0 ? min(1, Double(bytes) / Double(totalBytes)) : nil }
}

/// Every upload and download the app started, fed by the SDK's transfer events.
@Observable
final class TransferStore {
    private(set) var transfers: [Transfer] = []
    /// Goes up when an upload into a folder ends, by folder id, so an open list knows to read itself again.
    private(set) var uploadsFinished: [String: Int] = [:]

    var active: [Transfer] { transfers.filter(\.isActive) }
    /// Progress of everything running, taken together.
    var fraction: Double? {
        let known = active.compactMap(\.fraction)
        return known.isEmpty ? nil : known.reduce(0, +) / Double(known.count)
    }

    /// Called with the account whose files changed.
    @ObservationIgnored var onUpload: (String) -> Void = { _ in }

    private final class Run {
        var work: () async throws -> [TransferFailure] = { [] }
        var task: Task<Void, Never>?
        /// What is being uploaded. Access to it ends with the run.
        var files: ScopedFiles?
        /// The SDK's id of the part running now, and how to stop it.
        var current: (id: String, transfers: FileTransfers)?
        /// What earlier parts of this transfer already moved.
        var bytesBefore: UInt64 = 0
        var filesBefore = 0
    }
    @ObservationIgnored private var runs: [UUID: Run] = [:]
    /// Parts cancelled by the user. The SDK can't cancel what it hasn't started yet, so these are
    /// cancelled once more if they turn out to run after all.
    @ObservationIgnored private var cancelledParts: [String: FileTransfers] = [:]
    @ObservationIgnored private var listening: Task<Void, Never>?
    #if os(iOS)
    @ObservationIgnored private var backgroundTime = UIBackgroundTaskIdentifier.invalid
    #endif

    // MARK: Starting

    /// Uploads files and folders into a folder. `pick` gets hold of them, which can take a while for photos.
    func upload(_ title: String, to folderId: String, in context: TransferContext, pick: @escaping () async throws -> ScopedFiles) {
        listen(context.client)
        let id = add(Transfer(kind: .upload, title: title))
        guard let run = runs[id] else { return }
        let transfers = FileTransfers(client: context.client)
        var jobs: [UploadJob]?

        run.work = { [weak self, weak run] in
            guard let self, let run else { return [] }
            // Trying again keeps the picked files, and only covers what is left.
            if jobs == nil {
                let files = try await pick()
                run.files = files
                let urls = files.urls
                jobs = [UploadJob(parentId: folderId, tree: try await Task.detached { try LocalTree(urls) }.value)]
            }
            let todo = jobs ?? []
            update(id) {
                $0.totalBytes = todo.flatMap(\.tree.files).reduce(0) { $0 + $1.size }
                $0.filesTotal = todo.reduce(0) { $0 + $1.tree.files.count }
            }
            defer {
                uploadsFinished[folderId, default: 0] += 1
                for job in todo where job.parentId != folderId { uploadsFinished[job.parentId, default: 0] += 1 }
                onUpload(context.accountId)
            }
            var failures: [TransferFailure] = []
            var left: [UploadJob] = []
            for (index, job) in todo.enumerated() where !job.tree.isEmpty {
                do {
                    let result = try await self.run(run, transfers) { try await transfers.upload(job, id: $0) }
                    failures += result.failures
                    left += result.leftover
                } catch {
                    jobs = left + todo[index...]
                    throw error
                }
                run.bytesBefore += job.tree.files.reduce(0) { $0 + $1.size }
                run.filesBefore += job.tree.files.count
            }
            jobs = left
            return failures
        }
        start(id)
    }

    /// Saves files and folders into a folder the user picked on this device.
    func save(_ items: [DriveEntry], into folder: ScopedFiles, in context: TransferContext) {
        listen(context.client)
        let id = add(Transfer(kind: .save, title: Self.title(items.map(\.name))))
        guard let run = runs[id] else { return }
        let transfers = FileTransfers(client: context.client)
        let ids = items.map(\.id)
        run.work = { [weak self, weak run] in
            guard let self, let run else { return [] }
            return try await self.run(run, transfers) { try await transfers.save(ids, into: folder.urls[0], id: $0) }
        }
        start(id)
    }

    /// Puts files on this device, where Finder and Files keep them too.
    func download(_ items: [DriveEntry], with localFiles: LocalFiles, in context: TransferContext) {
        let id = add(Transfer(kind: .download, title: Self.title(items.map(\.name)), filesTotal: items.count))
        var left = items
        runs[id]?.work = { [weak self] in
            // The system does the transfer, in the extension, so there are only whole files to count.
            while let item = left.first {
                _ = try await localFiles.download(id: item.id, account: context.accountId)
                left.removeFirst()
                self?.update(id) { $0.filesDone += 1 }
            }
            return []
        }
        start(id)
    }

    // MARK: Controls

    func cancel(_ id: UUID) {
        guard let run = runs[id] else { return }
        update(id) {
            $0.state = .cancelled
            $0.canRetry = false
        }
        run.task?.cancel()
        if let (sdkId, transfers) = run.current {
            cancelledParts[sdkId] = transfers
            Task { await transfers.cancel(id: sdkId) }
        }
        runs[id] = nil
        updateBackgroundTime()
    }

    func retry(_ id: UUID) {
        guard let transfer = transfers.first(where: { $0.id == id }), transfer.canRetry else { return }
        start(id)
    }

    func clearFinished() {
        for transfer in transfers where !transfer.isActive { runs[transfer.id] = nil }
        transfers.removeAll { !$0.isActive }
    }

    // MARK: Running

    private func add(_ transfer: Transfer) -> UUID {
        transfers.insert(transfer, at: 0)
        runs[transfer.id] = Run()
        return transfer.id
    }

    private func start(_ id: UUID) {
        guard let run = runs[id] else { return }
        run.bytesBefore = 0
        run.filesBefore = 0
        update(id) {
            $0.state = .preparing
            $0.canRetry = false
            $0.bytes = 0
            if $0.kind != .download { $0.filesDone = 0 }
        }
        run.task = Task {
            do {
                let failures = try await run.work()
                guard runs[id] != nil else { return } // cancelled
                update(id) {
                    $0.state = failures.isEmpty ? .done : .partlyFailed(failures)
                    $0.canRetry = !failures.isEmpty && $0.kind == .upload
                }
                if failures.isEmpty { runs[id] = nil }
            } catch {
                guard runs[id] != nil else { return }
                update(id) {
                    $0.state = .failed(userMessage(for: error))
                    // Saving again would make a second copy of what was already saved.
                    $0.canRetry = $0.kind != .save
                }
            }
            updateBackgroundTime()
        }
        updateBackgroundTime()
    }

    /// Runs one SDK transfer as part of `run`, under an id of its own.
    private func run<T>(_ run: Run, _ transfers: FileTransfers, _ body: (String) async throws -> T) async throws -> T {
        try Task.checkCancellation()
        let id = UUID().uuidString
        run.current = (id, transfers)
        defer { run.current = nil }
        return try await body(id)
    }

    private func update(_ id: UUID, _ change: (inout Transfer) -> Void) {
        if let index = transfers.firstIndex(where: { $0.id == id }) { change(&transfers[index]) }
    }

    // MARK: Events

    /// The SDK has one transfer manager for the whole process, so one listener hears every account.
    private func listen(_ client: PlatriumClient) {
        guard listening == nil else { return }
        let (events, feed) = AsyncStream.makeStream(of: NetTransferEvent.self)
        _ = client.files().onTransferEvent(listener: EventFeed(feed: feed))
        listening = Task { [weak self] in
            for await event in events { self?.apply(event) }
        }
    }

    private func apply(_ event: NetTransferEvent) {
        if let transfers = cancelledParts[event.transferId] {
            switch event.status {
            case .preparing, .transferring: Task { await transfers.cancel(id: event.transferId) }
            case .completed, .error, .cancelled: cancelledParts[event.transferId] = nil
            }
            return
        }
        guard let (id, run) = runs.first(where: { $0.value.current?.id == event.transferId }) else { return }
        update(id) {
            guard $0.isActive else { return }
            if case .preparing = event.status {} else { $0.state = .running }
            $0.bytes = run.bytesBefore + event.bytesTransferred
            $0.filesDone = run.filesBefore + Int(event.filesDone)
            // An upload's size is known from the start, a folder's being saved only as it is read.
            if $0.kind == .save {
                $0.totalBytes = event.totalBytes
                $0.filesTotal = Int(event.filesTotal)
            }
        }
    }

    // MARK: Background

    /// iOS stops an app soon after it leaves the screen. This asks for the little extra time it
    /// gives; what doesn't finish fails, and can be tried again.
    private func updateBackgroundTime() {
        #if os(iOS)
        if !active.isEmpty, backgroundTime == .invalid {
            backgroundTime = UIApplication.shared.beginBackgroundTask(withName: "Transfers") { [weak self] in
                self?.endBackgroundTime()
            }
        } else if active.isEmpty {
            endBackgroundTime()
        }
        #endif
    }

    #if os(iOS)
    private func endBackgroundTime() {
        guard backgroundTime != .invalid else { return }
        UIApplication.shared.endBackgroundTask(backgroundTime)
        backgroundTime = .invalid
    }
    #endif

    static func title(_ names: [String]) -> String {
        names.count == 1 ? names[0] : "\(names.count) items"
    }
}

/// Events arrive on the SDK's threads, in order; the stream keeps them in order.
private nonisolated final class EventFeed: TransferEventListener {
    private let feed: AsyncStream<NetTransferEvent>.Continuation
    init(feed: AsyncStream<NetTransferEvent>.Continuation) { self.feed = feed }
    func onEvent(event: NetTransferEvent) { feed.yield(event) }
}
