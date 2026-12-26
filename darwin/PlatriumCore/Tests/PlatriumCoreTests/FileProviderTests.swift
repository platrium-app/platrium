import FileProvider
import PlatriumSDK
import UniformTypeIdentifiers
import XCTest
@testable import PlatriumCore

final class FileProviderItemTests: XCTestCase {
    private func file(_ caps: [String], version: String = "v1", updated: Double = 1) -> FileProviderItem {
        FileProviderItem(DriveEntry(
            id: "f", parentId: "p", name: "a.pdf", isFolder: false, mimeType: "application/pdf", size: 0,
            updatedAt: Date(timeIntervalSince1970: updated), versionId: version, capabilities: caps
        ))
    }

    func testCapabilitiesFollowTheRole() {
        XCTAssertEqual(file(["VIEW", "DOWNLOAD"]).capabilities, [.allowsReading])
        XCTAssertEqual(file(["VIEW"]).capabilities, [])
        XCTAssertEqual(
            file(["VIEW", "DOWNLOAD", "EDIT", "MOVE", "TRASH"]).capabilities,
            [.allowsReading, .allowsWriting, .allowsRenaming, .allowsReparenting, .allowsTrashing, .allowsDeleting]
        )
    }

    func testADriveCanOnlyBeOpenedAndAddedTo() {
        let all = ["LIST", "CREATE", "EDIT", "MOVE", "TRASH"]
        let drive = FileProviderItem(DriveEntry(id: "d", parentId: nil, name: "D", isFolder: true, capabilities: all))
        XCTAssertEqual(drive.capabilities, [.allowsContentEnumerating, .allowsAddingSubItems])
        XCTAssertEqual(drive.parentItemIdentifier, .rootContainer)
        XCTAssertEqual(drive.contentType, .folder)
    }

    func testVersions() {
        let base = file(["EDIT"]).itemVersion
        // New contents are what makes the system download again.
        XCTAssertNotEqual(file(["EDIT"], version: "v2").itemVersion.contentVersion, base.contentVersion)
        // A rename or a changed role must not.
        let renamed = file(["EDIT"], updated: 2).itemVersion
        XCTAssertEqual(renamed.contentVersion, base.contentVersion)
        XCTAssertNotEqual(renamed.metadataVersion, base.metadataVersion)
        XCTAssertNotEqual(file([]).itemVersion.metadataVersion, base.metadataVersion)
        XCTAssertLessThanOrEqual(base.metadataVersion.count, 128)
    }

    func testAnEmptyFileStillHasASize() {
        XCTAssertEqual(file([]).documentSize, 0)
    }
}

final class FileProviderErrorTests: XCTestCase {
    private func code(_ error: Error) -> [String] { [(error as NSError).domain, String((error as NSError).code)] }
    private func provider(_ code: NSFileProviderError.Code) -> [String] { [NSFileProviderErrorDomain, String(code.rawValue)] }

    func testMapping() {
        let id = NSFileProviderItemIdentifier("x")
        func api(_ code: String?) -> SharingError { SharingError(code: code, serverMessage: nil) }

        XCTAssertEqual(code(FileProviderErrors.reading(api("UNAUTHENTICATED"), id: id)), provider(.notAuthenticated))
        XCTAssertEqual(code(FileProviderErrors.reading(PlatriumError.Unauthorized(""), id: id)), provider(.notAuthenticated))
        XCTAssertEqual(code(FileProviderErrors.reading(api("NOT_FOUND"), id: id)), provider(.noSuchItem))
        XCTAssertEqual(code(FileProviderErrors.reading(URLError(.notConnectedToInternet), id: id)), provider(.serverUnreachable))
        XCTAssertEqual(code(FileProviderErrors.reading(api("FORBIDDEN"), id: id)), [NSCocoaErrorDomain, String(NSFileReadNoPermissionError)])
        // Refused changes are not retried forever, unknown failures are retried.
        XCTAssertEqual(code(FileProviderErrors.writing(PlatriumError.Forbidden(""), id: id)), provider(.cannotSynchronize))
        XCTAssertEqual(code(FileProviderErrors.writing(PlatriumError.StorageFull(""), id: id)), provider(.insufficientQuota))
        XCTAssertEqual(code(FileProviderErrors.writing(api("STORAGE_FULL"), id: id)), provider(.insufficientQuota))
        XCTAssertEqual(code(FileProviderErrors.writing(api(nil), id: id)), [NSCocoaErrorDomain, String(NSXPCConnectionReplyInvalid)])
        // Errors that already are the system's pass through.
        XCTAssertEqual(code(FileProviderErrors.writing(NSFileProviderError(.excludedFromSync), id: id)), provider(.excludedFromSync))
    }
}

/// Runs against a live engine; see `LiveConfig`.
final class FileProviderLiveTests: XCTestCase {
    private let directory = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)

    override func setUpWithError() throws {
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
    }
    override func tearDown() { try? FileManager.default.removeItem(at: directory) }

    private func local(_ data: Data) throws -> URL {
        let url = directory.appending(path: UUID().uuidString)
        try data.write(to: url)
        return url
    }

    /// New chunks are checked in the background, and can't be downloaded until then.
    private func download(_ transfers: FileTransfers, _ entry: DriveEntry, range: ClosedRange<UInt64>? = nil) async throws -> (Data, UInt64) {
        for attempt in 0... {
            do {
                let result = try await transfers.download(
                    fileId: entry.id, versionId: entry.versionId, range: range, into: directory, progress: Progress(totalUnitCount: -1)
                )
                return (try Data(contentsOf: result.url), result.lastByte)
            } catch where attempt < 20 {
                try await Task.sleep(for: .milliseconds(250))
            }
        }
        fatalError()
    }

    /// The whole client against a real server.
    func testSync() async throws {
        let live = try await LiveSession.signIn(try LiveConfig.load())
        let engine = SyncEngine(remote: live.remote, store: try SyncStore(directory: directory.appending(path: "sync")), syncsTrash: true)
        let none = Progress(totalUnitCount: -1)
        func new(_ name: String, in parent: String, _ data: Data? = nil) async throws -> DriveEntry {
            let made = try await engine.create(.init(
                key: UUID().uuidString, parentId: parent, name: name, isFolder: data == nil, contents: try data.map(local), modified: nil, mayExist: false
            ), progress: none)
            return try XCTUnwrap(made.entry)
        }
        func change(_ entry: DriveEntry, to parent: String? = nil, name: String? = nil, _ data: Data? = nil) async throws -> SyncEngine.Result {
            try await engine.change(.init(
                id: entry.id, parentId: parent ?? entry.parentId!, name: name ?? entry.name, isMoved: parent != nil, isRenamed: name != nil,
                contents: try data.map(local), base: entry.versionId, failOnConflict: false
            ), progress: none)
        }

        let drives = try await engine.drives()
        let root = try XCTUnwrap(drives.first)
        let folder = try await new("Sync & more \(UUID().uuidString.prefix(6))", in: root.id)
        let note = try await new("note.txt", in: folder.id, Data("first".utf8))
        _ = try await engine.contents(of: root.id, after: nil)
        var anchor = try await engine.currentAnchor()
        // The feed, listings and lookups must agree, or items would look changed every time.
        let quiet = try await engine.changes(since: anchor)
        XCTAssertEqual(quiet?.updated.map(\.name), [])

        // From somewhere else.
        try await live.drives.rename(id: note.id, to: "renamed.txt")
        var next = try await engine.changes(since: anchor)
        XCTAssertEqual(next?.updated.filter { !$0.isFolder }.map(\.name), ["renamed.txt"])
        anchor = try XCTUnwrap(next).anchor
        _ = try await live.transfers.save(try local(Data("theirs".utf8)), to: note.id, base: note.versionId, progress: none)

        // Saved here without having seen that.
        let mine = Data((0..<6_000_000).map { UInt8(truncatingIfNeeded: $0 &* 31 >> 3) })
        let saved = try await change(note, mine)
        XCTAssertFalse(saved.isOutdated)
        let versions = try await live.drives.versions(ofFile: note.id)
        XCTAssertEqual(versions.map(\.isReplacedUnseen), [false, true, false])
        // The answer got lost, so the system says it again.
        let again = try await change(note, mine)
        XCTAssertEqual(again.entry?.versionId, saved.entry?.versionId)

        let entry = try XCTUnwrap(saved.entry)
        let (contents, _) = try await download(live.transfers, entry)
        XCTAssertEqual(contents, mine)
        let (old, _) = try await download(live.transfers, note)
        XCTAssertEqual(old, Data("first".utf8), "the earlier save must stay in the history")
        // A part sits at its own offset, and stops at the end of the file.
        let (part, last) = try await download(live.transfers, entry, range: 4_997_120...6_999_999)
        XCTAssertEqual(last, 5_999_999)
        XCTAssertEqual(part[4_997_120...], mine[4_997_120...])

        // To the trash with its folder, and back.
        let trashed = try await change(folder, to: SyncStore.trash)
        XCTAssertEqual(trashed.entry?.parentId, SyncStore.trash)
        next = try await engine.changes(since: anchor)
        XCTAssertEqual(next?.deleted, [note.id])
        let back = try await change(folder, to: root.id)
        XCTAssertEqual(back.entry?.parentId, root.id)
        next = try await engine.changes(since: try XCTUnwrap(next).anchor)
        XCTAssertTrue(try XCTUnwrap(next).updated.contains { $0.id == note.id })

        // To the trash and gone.
        try await engine.delete(folder.id, recursive: true)
        try await engine.delete(folder.id, recursive: true)
        let left = try await engine.trash()
        XCTAssertFalse(left.contains { $0.id == folder.id })
        do {
            _ = try await engine.create(.init(
                key: "x", parentId: folder.id, name: "x", isFolder: false, contents: try local(mine), modified: nil, mayExist: false
            ), progress: none)
            XCTFail("its folder is gone")
        } catch { XCTAssertTrue(FileProviderErrors.isMissing(error), "\(error)") }
    }

    func testEmptyFile() async throws {
        let session = try await LiveSession.signIn(try LiveConfig.load())
        let drives = DriveService(apollo: session.apollo)
        let transfers = FileTransfers(client: session.sdk)
        let root = try await drives.driveRoots()[0]
        let id = try await transfers.upload(try local(Data()), named: "empty.txt", to: root.id, progress: Progress(totalUnitCount: -1)).fileId
        let (contents, _) = try await download(transfers, try await drives.entry(id: id))
        XCTAssertEqual(contents, Data())
    }

    func testDeletingMovesToTheTrashAndRestoringBringsItBack() async throws {
        let session = try await LiveSession.signIn(try LiveConfig.load())
        let drives = DriveService(apollo: session.apollo)
        let root = try await drives.driveRoots()[0]
        let folder = try await drives.createFolder(parentId: root.id, name: "Old")
        let inside = try await drives.createFolder(parentId: folder, name: "Inside")

        try await drives.trash(ids: [folder])
        for id in [folder, inside] {
            do {
                _ = try await drives.entry(id: id)
                XCTFail("it must be out of reach in the trash")
            } catch { XCTAssertTrue(FileProviderErrors.isMissing(error), "\(error)") }
        }
        let trash = try await drives.trash(inDrive: root.id)
        let trashed = try XCTUnwrap(trash.first { $0.id == folder })
        XCTAssertFalse(trash.contains { $0.id == inside }, "only what was deleted is listed")
        XCTAssertGreaterThan(try XCTUnwrap(trashed.purgeAfter), try XCTUnwrap(trashed.trashedAt))

        try await drives.restore(ids: [folder])
        _ = try await drives.entry(id: inside)
        let after = try await drives.trash(inDrive: root.id)
        XCTAssertFalse(after.contains { $0.id == folder })
    }

    func testDeletingForeverCannotBeUndone() async throws {
        let session = try await LiveSession.signIn(try LiveConfig.load())
        let drives = DriveService(apollo: session.apollo)
        let root = try await drives.driveRoots()[0]
        let folder = try await drives.createFolder(parentId: root.id, name: "Gone")
        try await drives.trash(ids: [folder])
        let trashed = try await drives.trash(inDrive: root.id).first { $0.id == folder }
        XCTAssertEqual(trashed?.entry.capabilities.can(Capability.delete), true, "the owner may")

        try await drives.deleteForever(ids: [folder])
        let after = try await drives.trash(inDrive: root.id)
        XCTAssertFalse(after.contains { $0.id == folder })
        do {
            try await drives.restore(ids: [folder])
            XCTFail("it must not come back")
        } catch { XCTAssertTrue(FileProviderErrors.isMissing(error), "\(error)") }
    }

    func testAMissingItem() async throws {
        let drives = DriveService(apollo: try await LiveSession.signIn(try LiveConfig.load()).apollo)
        do {
            _ = try await drives.entry(id: "does-not-exist")
            XCTFail("must fail")
        } catch { XCTAssertTrue(FileProviderErrors.isMissing(error), "\(error)") }
    }
}
