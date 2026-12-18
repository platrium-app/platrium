import FileProvider
import os
import PlatriumCore
import UniformTypeIdentifiers

private let logger = Logger(subsystem: "org.platrium.FSExtension", category: "Extension")

/// Serves one account's drives to Finder and Files. The rules for items, versions,
/// errors and change tracking live in `PlatriumCore`, where they can be tested.
final class FileProviderExtension: NSObject, NSFileProviderReplicatedExtension {
    private let manager: NSFileProviderManager?
    /// The account behind this domain, or why there isn't one. A domain without
    /// a usable account answers every request with `notAuthenticated`.
    private let sessionResult: Result<DomainSession, Error>

    required init(domain: NSFileProviderDomain) {
        manager = NSFileProviderManager(for: domain)
        sessionResult = Result { try DomainSession.open(domainIdentifier: domain.identifier.rawValue) }
        super.init()
        logger.info("Started for domain \(domain.identifier.rawValue, privacy: .public)")
    }

    func invalidate() {}

    private func session() throws -> DomainSession { try sessionResult.get() }

    /// Contents must be handed over in a file on the same volume as the domain.
    private func temporaryDirectory() -> URL {
        (try? manager?.temporaryDirectoryURL()) ?? FileManager.default.temporaryDirectory
    }

    private func log(_ error: Error, _ what: String, _ id: NSFileProviderItemIdentifier) {
        logger.error("\(what, privacy: .public) \(id.rawValue, privacy: .public) failed: \(String(describing: error), privacy: .public)")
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
            completionHandler(nil, NSError.fileProviderErrorForNonExistentItem(withIdentifier: identifier))
            return progress
        }
        Task {
            do {
                completionHandler(FileProviderItem(try await session().drives.entry(id: identifier.rawValue)), nil)
            } catch {
                log(error, "Looking up", identifier)
                completionHandler(nil, FileProviderErrors.reading(error, id: identifier))
            }
        }
        return progress
    }

    func fetchContents(
        for itemIdentifier: NSFileProviderItemIdentifier, version requestedVersion: NSFileProviderItemVersion?,
        request: NSFileProviderRequest, completionHandler: @escaping (URL?, NSFileProviderItem?, Error?) -> Void
    ) -> Progress {
        let progress = Progress(totalUnitCount: -1)
        Task {
            do {
                let session = try session()
                // Download exactly the version the returned item describes, even if a newer one appears meanwhile.
                let entry = try await session.drives.entry(id: itemIdentifier.rawValue)
                let (url, _) = try await session.transfers().download(
                    fileId: entry.id, versionId: entry.versionId, into: temporaryDirectory(), progress: progress
                )
                completionHandler(url, FileProviderItem(entry), nil)
            } catch {
                log(error, "Downloading", itemIdentifier)
                completionHandler(nil, nil, FileProviderErrors.reading(error, id: itemIdentifier))
            }
        }
        return progress
    }

    func enumerator(
        for containerItemIdentifier: NSFileProviderItemIdentifier, request: NSFileProviderRequest
    ) throws -> NSFileProviderEnumerator {
        switch containerItemIdentifier {
        case .trashContainer:
            throw CocoaError(.featureUnsupported)
        case .workingSet:
            return WorkingSetEnumerator(session: try session(), manager: manager)
        default:
            return FolderEnumerator(folder: containerItemIdentifier, session: try session())
        }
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
        Task {
            do {
                // Drives are created in the app. Aliases have no contents to upload.
                guard parent != .rootContainer, isFolder || template.contentType?.conforms(to: .symbolicLink) != true else {
                    throw NSFileProviderError(.excludedFromSync)
                }
                let session = try session()
                // The system is rebuilding its copy and can't tell whether this was uploaded before.
                let existing: DriveEntry? = options.contains(.mayAlreadyExist)
                    ? try await session.drives.allEntries(inFolder: parent.rawValue)
                        .first { $0.name == template.filename && $0.isFolder == isFolder }
                    : nil

                let id: String
                if isFolder {
                    if let existing {
                        id = existing.id
                    } else {
                        id = try await session.drives.createFolder(parentId: parent.rawValue, name: template.filename)
                    }
                } else if let url {
                    if let existing {
                        _ = try await session.transfers().replaceContents(
                            of: existing.id, with: url, named: existing.name, progress: progress
                        )
                        id = existing.id
                    } else {
                        id = try await session.transfers().upload(
                            url, named: template.filename, to: parent.rawValue, progress: progress
                        )
                    }
                } else if let existing {
                    id = existing.id
                } else {
                    // A placeholder for a file that is no longer on the server: let the system drop it.
                    completionHandler(nil, [], false, nil)
                    return
                }

                let entry = try await session.drives.entry(id: id)
                try? await session.tracker.note([entry])
                completionHandler(FileProviderItem(entry), [], false, nil)
            } catch {
                log(error, "Creating an item in", parent)
                completionHandler(nil, [], false, FileProviderErrors.writing(error, id: parent))
            }
        }
        return progress
    }

    func modifyItem(
        _ item: NSFileProviderItem, baseVersion version: NSFileProviderItemVersion, changedFields: NSFileProviderItemFields,
        contents newContents: URL?, options: NSFileProviderModifyItemOptions = [], request: NSFileProviderRequest,
        completionHandler: @escaping (NSFileProviderItem?, NSFileProviderItemFields, Bool, Error?) -> Void
    ) -> Progress {
        let progress = Progress(totalUnitCount: -1)
        let id = item.itemIdentifier
        Task {
            do {
                let session = try session()
                if changedFields.contains(.filename) {
                    try await session.drives.rename(id: id.rawValue, to: item.filename)
                }
                if changedFields.contains(.parentItemIdentifier) {
                    try await session.drives.move(id: id.rawValue, to: item.parentItemIdentifier.rawValue)
                }
                // Last, because a failure makes the system repeat the whole change, and
                // repeating this step would add another version.
                var uploaded: String?
                if changedFields.contains(.contents), let newContents {
                    uploaded = try await session.transfers().replaceContents(
                        of: id.rawValue, with: newContents, named: item.filename, progress: progress
                    )
                }
                // Other fields (tags, last opened) have no place on the server and stay on this device.

                let entry = try await session.drives.entry(id: id.rawValue)
                try? await session.tracker.note([entry])
                // Somebody saved again right after this upload: what is on disk is already old.
                let isOutdated = uploaded != nil && entry.versionId != uploaded
                completionHandler(FileProviderItem(entry), [], isOutdated, nil)
            } catch {
                log(error, "Changing", id)
                completionHandler(nil, [], false, FileProviderErrors.writing(error, id: id))
            }
        }
        return progress
    }

    func deleteItem(
        identifier: NSFileProviderItemIdentifier, baseVersion version: NSFileProviderItemVersion,
        options: NSFileProviderDeleteItemOptions = [], request: NSFileProviderRequest,
        completionHandler: @escaping (Error?) -> Void
    ) -> Progress {
        let progress = Progress(totalUnitCount: 1)
        Task {
            do {
                try await session().drives.delete(id: identifier.rawValue)
                completionHandler(nil)
            } catch where FileProviderErrors.isMissing(error) {
                completionHandler(nil)
            } catch {
                log(error, "Deleting", identifier)
                // The server said no (today it always does, deleting isn't built yet). Put the item back.
                if FileProviderErrors.isServerAnswer(error), let entry = try? await session().drives.entry(id: identifier.rawValue) {
                    completionHandler(NSError.fileProviderErrorForRejectedDeletion(of: FileProviderItem(entry)))
                } else {
                    completionHandler(FileProviderErrors.writing(error, id: identifier))
                }
            }
        }
        return progress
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

        Task {
            do {
                let session = try session()
                let entry = try await session.drives.entry(id: itemIdentifier.rawValue)
                let item = FileProviderItem(entry)
                // Parts of two versions must never end up in one file.
                if options.contains(.strictVersioning), item.itemVersion.contentVersion != requestedVersion.contentVersion {
                    throw NSFileProviderError(.versionNoLongerAvailable)
                }
                let (url, lastByte) = try await session.transfers().download(
                    fileId: entry.id, versionId: entry.versionId, range: UInt64(start)...UInt64(max(start, end - 1)),
                    into: temporaryDirectory(), progress: progress
                )
                let length = entry.size == 0 ? 0 : Int(lastByte) - start + 1
                completionHandler(url, item, NSRange(location: start, length: length), [], nil)
            } catch {
                log(error, "Downloading part of", itemIdentifier)
                completionHandler(nil, nil, requestedRange, [], FileProviderErrors.reading(error, id: itemIdentifier))
            }
        }
        return progress
    }
}
#endif
