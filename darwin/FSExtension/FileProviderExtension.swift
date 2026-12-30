import FileProvider
import os
import PlatriumCore
import UniformTypeIdentifiers

private let logger = Logger(subsystem: "org.platrium.FSExtension", category: "Extension")

/// Serves one account's drives to Finder and Files. The rules for items, versions,
/// errors and syncing live in `PlatriumCore`, where they can be tested.
final class FileProviderExtension: NSObject, NSFileProviderReplicatedExtension, NSFileProviderThumbnailing {
    private let manager: NSFileProviderManager?
    /// The account behind this domain, or why there isn't one. A domain without
    /// a usable account answers every request with `notAuthenticated`.
    private let sessionResult: Result<DomainSession, Error>
    private let push: PushRegistration?

    required init(domain: NSFileProviderDomain) {
        manager = NSFileProviderManager(for: domain)
        sessionResult = Result { try DomainSession.open(domainIdentifier: domain.identifier.rawValue) }
        push = (try? sessionResult.get()).flatMap { PushRegistration(session: $0) }
        super.init()
        logger.info("Started for domain \(domain.identifier.rawValue, privacy: .public)")
    }

    func invalidate() {}

    private func session() throws -> DomainSession { try sessionResult.get() }

    /// Contents must be handed over in a file on the same volume as the domain.
    private func temporaryDirectory() -> URL {
        (try? manager?.temporaryDirectoryURL()) ?? FileManager.default.temporaryDirectory
    }

    /// Runs a request of the system and answers it once. When the system cancels, as it does
    /// if something takes too long, it wants its answer right away.
    private func answer<Answer: Sendable>(
        _ what: String, _ id: NSFileProviderItemIdentifier, _ progress: Progress,
        _ work: @escaping @Sendable (DomainSession) async throws -> Answer,
        _ completion: @escaping (Swift.Result<Answer, Error>) -> Void
    ) -> Progress {
        let once = Once(completion)
        let task = Task {
            do {
                once.answer(.success(try await work(try session())))
            } catch {
                logger.error("\(what, privacy: .public) \(id.rawValue, privacy: .public) failed: \(String(describing: error), privacy: .public)")
                once.answer(.failure(error))
            }
        }
        progress.cancellationHandler = {
            task.cancel()
            once.answer(.failure(CocoaError(.userCancelled)))
        }
        return progress
    }

    // MARK: Reading

    func item(
        for identifier: NSFileProviderItemIdentifier, request: NSFileProviderRequest,
        completionHandler: @escaping (NSFileProviderItem?, Error?) -> Void
    ) -> Progress {
        let progress = Progress(totalUnitCount: 1)
        if identifier == .rootContainer {
            completionHandler(FileProviderItem.root, nil)
            return progress
        }
        if identifier == .trashContainer {
            if DomainSession.syncsTrash {
                completionHandler(FileProviderItem.trash, nil)
            } else {
                completionHandler(nil, NSError.fileProviderErrorForNonExistentItem(withIdentifier: identifier))
            }
            return progress
        }
        return answer("Looking up", identifier, progress) { session in
            FileProviderItem(try await session.sync.entry(identifier.rawValue))
        } _: { result in
            switch result {
            case .success(let item): completionHandler(item, nil)
            case .failure(let error): completionHandler(nil, FileProviderErrors.reading(error, id: identifier))
            }
        }
    }

    func fetchContents(
        for itemIdentifier: NSFileProviderItemIdentifier, version requestedVersion: NSFileProviderItemVersion?,
        request: NSFileProviderRequest, completionHandler: @escaping (URL?, NSFileProviderItem?, Error?) -> Void
    ) -> Progress {
        let directory = temporaryDirectory(), progress = Progress(totalUnitCount: -1)
        return answer("Downloading", itemIdentifier, progress) { session in
            // Download exactly the version the returned item describes, even if a newer one appears meanwhile.
            let entry = try await session.sync.entry(itemIdentifier.rawValue)
            let (url, _) = try await session.transfers().download(
                fileId: entry.id, versionId: entry.versionId, into: directory, progress: progress
            )
            return (url, FileProviderItem(entry))
        } _: { result in
            switch result {
            case .success(let (url, item)): completionHandler(url, item, nil)
            case .failure(let error): completionHandler(nil, nil, FileProviderErrors.reading(error, id: itemIdentifier))
            }
        }
    }

    func enumerator(
        for containerItemIdentifier: NSFileProviderItemIdentifier, request: NSFileProviderRequest
    ) throws -> NSFileProviderEnumerator {
        if containerItemIdentifier == .workingSet { return WorkingSetEnumerator(session: try session(), manager: manager) }
        if containerItemIdentifier == .trashContainer, !DomainSession.syncsTrash { throw CocoaError(.featureUnsupported) }
        return FolderEnumerator(folder: containerItemIdentifier, session: try session(), manager: manager)
    }

    /// For files that aren't downloaded. The system makes those of the others itself, and keeps them.
    func fetchThumbnails(
        for itemIdentifiers: [NSFileProviderItemIdentifier], requestedSize size: CGSize,
        perThumbnailCompletionHandler: @escaping (NSFileProviderItemIdentifier, Data?, Error?) -> Void,
        completionHandler: @escaping (Error?) -> Void
    ) -> Progress {
        let progress = Progress(totalUnitCount: Int64(itemIdentifiers.count))
        let task = Task {
            do {
                let thumbnails = try session().thumbnails
                await withTaskGroup(of: (NSFileProviderItemIdentifier, Swift.Result<Data?, Error>).self) { group in
                    for id in itemIdentifiers {
                        group.addTask {
                            do { return (id, .success(try await thumbnails.data(fileId: id.rawValue))) } catch { return (id, .failure(error)) }
                        }
                    }
                    for await (id, result) in group {
                        switch result {
                        case .success(let data): perThumbnailCompletionHandler(id, data, nil)
                        case .failure(let error): perThumbnailCompletionHandler(id, nil, FileProviderErrors.reading(error, id: id))
                        }
                        progress.completedUnitCount += 1
                    }
                }
                completionHandler(Task.isCancelled ? CocoaError(.userCancelled) : nil)
            } catch {
                completionHandler(error)
            }
        }
        progress.cancellationHandler = { task.cancel() }
        return progress
    }

    // MARK: Changing

    func createItem(
        basedOn template: NSFileProviderItem, fields: NSFileProviderItemFields, contents url: URL?,
        options: NSFileProviderCreateItemOptions = [], request: NSFileProviderRequest,
        completionHandler: @escaping (NSFileProviderItem?, NSFileProviderItemFields, Bool, Error?) -> Void
    ) -> Progress {
        let progress = Progress(totalUnitCount: -1)
        let parent = template.parentItemIdentifier
        let isFolder = template.contentType?.conforms(to: .directory) == true
        // Drives are created in the app. Aliases have no contents to upload.
        guard parent != .rootContainer, isFolder || template.contentType?.conforms(to: .symbolicLink) != true else {
            completionHandler(nil, [], false, NSFileProviderError(.excludedFromSync))
            return progress
        }
        let modified = template.contentModificationDate ?? nil
        let item = SyncEngine.NewItem(
            key: template.itemIdentifier.rawValue, parentId: parent.rawValue, name: template.filename, isFolder: isFolder,
            contents: isFolder ? nil : url, modified: modified, mayExist: options.contains(.mayAlreadyExist)
        )
        return answer("Creating an item in", parent, progress) { session in
            try await session.sync.create(item, progress: progress)
        } _: { result in
            switch result {
            case .success(let made):
                completionHandler(Self.item(made, modified: modified), [], made.isOutdated, nil)
                if isFolder { self.lookForChanges() }
            case .failure(let error): completionHandler(nil, [], false, FileProviderErrors.writing(error, id: parent))
            }
        }
    }

    func modifyItem(
        _ item: NSFileProviderItem, baseVersion version: NSFileProviderItemVersion, changedFields: NSFileProviderItemFields,
        contents newContents: URL?, options: NSFileProviderModifyItemOptions = [], request: NSFileProviderRequest,
        completionHandler: @escaping (NSFileProviderItem?, NSFileProviderItemFields, Bool, Error?) -> Void
    ) -> Progress {
        let progress = Progress(totalUnitCount: -1)
        let id = item.itemIdentifier
        let isSaved = changedFields.contains(.contents) && newContents != nil
        var failOnConflict = false
        if #available(iOS 26, macOS 26, *) { failOnConflict = options.contains(.failOnConflict) }
        let known = version.contentVersion != NSFileProviderItemVersion.beforeFirstSyncComponent
        // Other fields (tags, last opened) have no place on the server and stay on this device.
        let change = SyncEngine.Change(
            id: id.rawValue, parentId: item.parentItemIdentifier.rawValue, name: item.filename,
            isMoved: changedFields.contains(.parentItemIdentifier), isRenamed: changedFields.contains(.filename),
            contents: isSaved ? newContents : nil, base: known ? String(data: version.contentVersion, encoding: .utf8) : nil,
            failOnConflict: failOnConflict
        )
        let modified = isSaved ? item.contentModificationDate ?? nil : nil
        return answer("Changing", id, progress) { session in
            try await session.sync.change(change, progress: progress)
        } _: { result in
            switch result {
            case .success(let made):
                completionHandler(Self.item(made, modified: modified), [], made.isOutdated, nil)
                // What is in a folder goes and comes back with it.
                if change.isMoved, made.entry?.isFolder == true { self.lookForChanges() }
            case .failure(let error):
                if failOnConflict, #available(iOS 26, macOS 26, *), FileProviderErrors.isConflict(error) {
                    completionHandler(nil, [], false, NSFileProviderError(.localVersionConflictingWithServer))
                } else {
                    completionHandler(nil, [], false, FileProviderErrors.writing(error, id: id))
                }
            }
        }
    }

    func deleteItem(
        identifier: NSFileProviderItemIdentifier, baseVersion version: NSFileProviderItemVersion,
        options: NSFileProviderDeleteItemOptions = [], request: NSFileProviderRequest,
        completionHandler: @escaping (Error?) -> Void
    ) -> Progress {
        answer("Deleting", identifier, Progress(totalUnitCount: 1)) { session in
            try await session.sync.delete(identifier.rawValue, recursive: options.contains(.recursive))
        } _: { result in
            switch result {
            case .success:
                completionHandler(nil)
                // It is in the trash now.
                self.lookForChanges()
            case .failure(let refused as SyncEngine.DeletionRefused):
                completionHandler(NSError.fileProviderErrorForRejectedDeletion(of: FileProviderItem(refused.entry)))
            case .failure(let error):
                completionHandler(FileProviderErrors.writing(error, id: identifier))
            }
        }
    }

    private static func item(_ result: SyncEngine.Result, modified: Date?) -> FileProviderItem? {
        // If the contents here are old, so is their date.
        result.entry.map { FileProviderItem($0, modified: $0.isFolder || result.isOutdated ? nil : modified) }
    }

    /// For changes that follow from one the user made.
    private func lookForChanges() {
        Task { try? await manager?.signalEnumerator(for: .workingSet) }
    }
}

/// A completion handler that is called once, by whoever comes first.
private final class Once<Answer>: @unchecked Sendable {
    private let lock = NSLock()
    private var completion: ((Swift.Result<Answer, Error>) -> Void)?

    init(_ completion: @escaping (Swift.Result<Answer, Error>) -> Void) { self.completion = completion }

    func answer(_ result: Swift.Result<Answer, Error>) {
        let completion = lock.withLock {
            defer { self.completion = nil }
            return self.completion
        }
        completion?(result)
    }
}

#if os(macOS)
extension FileProviderExtension: NSFileProviderPartialContentFetching {
    func fetchPartialContents(
        for itemIdentifier: NSFileProviderItemIdentifier, version requestedVersion: NSFileProviderItemVersion,
        request: NSFileProviderRequest, minimalRange requestedRange: NSRange, aligningTo alignment: Int,
        options: NSFileProviderFetchContentsOptions = [],
        completionHandler: @escaping (URL?, NSFileProviderItem?, NSRange, NSFileProviderMaterializationFlags, (any Error)?) -> Void
    ) -> Progress {
        let progress = Progress(totalUnitCount: Int64(requestedRange.length))
        let start = requestedRange.location - requestedRange.location % alignment
        let end = (requestedRange.upperBound + alignment - 1) / alignment * alignment

        let directory = temporaryDirectory()
        return answer("Downloading part of", itemIdentifier, progress) { session in
            let entry = try await session.sync.entry(itemIdentifier.rawValue)
            let item = FileProviderItem(entry)
            // Parts of two versions must never end up in one file.
            if options.contains(.strictVersioning), item.itemVersion.contentVersion != requestedVersion.contentVersion {
                throw NSFileProviderError(.versionNoLongerAvailable)
            }
            let (url, lastByte) = try await session.transfers().download(
                fileId: entry.id, versionId: entry.versionId, range: UInt64(start)...UInt64(max(start, end - 1)),
                into: directory, progress: progress
            )
            return (url, item, NSRange(location: start, length: entry.size == 0 ? 0 : Int(lastByte) - start + 1))
        } _: { result in
            switch result {
            case .success(let (url, item, range)): completionHandler(url, item, range, [], nil)
            case .failure(let error):
                completionHandler(nil, nil, requestedRange, [], FileProviderErrors.reading(error, id: itemIdentifier))
            }
        }
    }
}
#endif
