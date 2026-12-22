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
            [.allowsReading, .allowsWriting, .allowsRenaming, .allowsReparenting, .allowsDeleting]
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
        XCTAssertEqual(code(FileProviderErrors.writing(api(nil), id: id)), [NSCocoaErrorDomain, String(NSXPCConnectionReplyInvalid)])
        // Errors that already are the system's pass through.
        XCTAssertEqual(code(FileProviderErrors.writing(NSFileProviderError(.excludedFromSync), id: id)), provider(.excludedFromSync))
    }
}

/// A server whose contents a test can change between two listings.
private actor FakeServer {
    var items: [String: DriveEntry] = [:]
    var hidden = Set<String>()
    var offline = false
    var onChildren: (@Sendable () async -> Void)?

    func set(_ id: String, in parent: String?, folder: Bool = false, version: String = "v1") {
        items[id] = DriveEntry(id: id, parentId: parent, name: id, isFolder: folder, versionId: folder ? nil : version)
    }
    func remove(_ id: String) { items[id] = nil }
    func hide(_ ids: String...) { hidden.formUnion(ids) }
    func setOffline(_ value: Bool) { offline = value }
    func beforeListing(_ body: (@Sendable () async -> Void)?) { onChildren = body }

    func roots() throws -> [DriveEntry] {
        if offline { throw URLError(.notConnectedToInternet) }
        return items.values.filter { $0.parentId == nil && !hidden.contains($0.id) }
    }
    func children(_ id: String) async throws -> [DriveEntry] {
        _ = try entry(id)
        let result = items.values.filter { $0.parentId == id && !hidden.contains($0.id) }
        await onChildren?()
        return result
    }
    func entry(_ id: String) throws -> DriveEntry {
        if offline { throw URLError(.notConnectedToInternet) }
        guard let item = items[id], !hidden.contains(id) else { throw SharingError(code: "NOT_FOUND", serverMessage: nil) }
        return item
    }
}

final class ChangeTrackerTests: XCTestCase {
    private var server: FakeServer!
    private var file: URL!

    override func setUp() async throws {
        server = FakeServer()
        file = FileManager.default.temporaryDirectory.appending(path: "\(UUID().uuidString)/state.json")
        await server.set("drive", in: nil, folder: true)
        await server.set("folder", in: "drive", folder: true)
        await server.set("a", in: "drive")
        await server.set("b", in: "folder")
    }

    private func makeTracker() -> ChangeTracker {
        let server = server!
        return ChangeTracker(file: file, source: .init(
            driveRoots: { try await server.roots() }, children: { try await server.children($0) }, entry: { try await server.entry($0) }
        ))
    }

    private let onDisk = ["drive", "folder"]

    private func changes(_ tracker: ChangeTracker, since anchor: Data, in folders: [String]? = nil) async throws -> ChangeTracker.Changes {
        let result = try await tracker.changes(since: anchor, in: folders ?? onDisk)
        return try XCTUnwrap(result, "the anchor expired")
    }

    func testReportsOnlyWhatChanged() async throws {
        let tracker = makeTracker()
        let first = try await changes(tracker, since: try await tracker.currentAnchor())
        XCTAssertEqual(Set(first.updated.map(\.id)), ["drive", "folder", "a", "b"])

        let quiet = try await changes(tracker, since: first.anchor)
        XCTAssertTrue(quiet.updated.isEmpty && quiet.deleted.isEmpty)
        XCTAssertEqual(quiet.anchor, first.anchor)

        await server.set("a", in: "drive", version: "v2")
        await server.set("c", in: "folder")
        await server.remove("b")
        let next = try await changes(tracker, since: first.anchor)
        XCTAssertEqual(Set(next.updated.map(\.id)), ["a", "c"])
        XCTAssertEqual(next.deleted, ["b"])
    }

    func testTheSystemCanAskAgainFromThePreviousAnchor() async throws {
        let tracker = makeTracker()
        let first = try await changes(tracker, since: try await tracker.currentAnchor())
        await server.remove("b")
        _ = try await changes(tracker, since: first.anchor)
        // That answer got lost. The deletion must be in the next one too.
        let again = try await changes(tracker, since: first.anchor)
        XCTAssertEqual(again.deleted, ["b"])
    }

    func testMovedIsNotDeleted() async throws {
        let tracker = makeTracker()
        let first = try await changes(tracker, since: try await tracker.currentAnchor())
        await server.set("elsewhere", in: "drive", folder: true) // not on disk
        await server.set("a", in: "elsewhere")
        await server.set("b", in: "drive")
        let next = try await changes(tracker, since: first.anchor)
        XCTAssertEqual(next.deleted, [])
        XCTAssertEqual(next.updated.first { $0.id == "a" }?.parentId, "elsewhere")
        XCTAssertEqual(next.updated.first { $0.id == "b" }?.parentId, "drive")
    }

    func testLosingAccessRemovesAFolderAndItsContents() async throws {
        let tracker = makeTracker()
        let first = try await changes(tracker, since: try await tracker.currentAnchor())
        await server.hide("drive", "folder", "a", "b")
        let next = try await changes(tracker, since: first.anchor)
        XCTAssertEqual(Set(next.deleted), ["drive", "folder", "a", "b"])
    }

    func testBeingOfflineDeletesNothing() async throws {
        let tracker = makeTracker()
        let first = try await changes(tracker, since: try await tracker.currentAnchor())
        await server.setOffline(true)
        do {
            _ = try await tracker.changes(since: first.anchor, in: onDisk)
            XCTFail("must fail")
        } catch { XCTAssertTrue(error is URLError) }
        let anchor = try await tracker.currentAnchor()
        XCTAssertEqual(anchor, first.anchor)
    }

    func testDeletingANotedItemIsNoticed() async throws {
        let tracker = makeTracker()
        let first = try await changes(tracker, since: try await tracker.currentAnchor())
        // Created from Finder, then deleted elsewhere before the next check.
        await server.set("new", in: "drive")
        try await tracker.note([try await server.entry("new")])
        await server.remove("new")
        let next = try await changes(tracker, since: first.anchor)
        XCTAssertEqual(next.deleted, ["new"])
    }

    func testItemsNotedWhileListingAreKept() async throws {
        let tracker = makeTracker()
        let first = try await changes(tracker, since: try await tracker.currentAnchor())
        let late = DriveEntry(id: "late", parentId: "drive", name: "late", isFolder: false, versionId: "v1")
        await server.set("a", in: "drive", version: "v2")
        await server.beforeListing { try? await tracker.note([late]) }
        let second = try await changes(tracker, since: first.anchor)
        await server.beforeListing(nil)
        let third = try await changes(tracker, since: second.anchor)
        XCTAssertEqual(third.deleted, ["late"])
    }

    func testAFolderNotYetOnDiskIsRemembered() async throws {
        let tracker = makeTracker()
        try await tracker.note([try await server.entry("b")])
        let first = try await changes(tracker, since: try await tracker.currentAnchor(), in: ["drive"])
        await server.remove("b")
        let next = try await changes(tracker, since: first.anchor)
        XCTAssertEqual(next.deleted, ["b"])
    }

    func testStateSurvivesARestartAndALostFileExpiresAnchors() async throws {
        let anchor = try await makeTracker().currentAnchor()
        let first = try await changes(makeTracker(), since: anchor)
        await server.remove("b")
        let next = try await changes(makeTracker(), since: first.anchor)
        XCTAssertEqual(next.deleted, ["b"])

        try FileManager.default.removeItem(at: file)
        let lost = try await makeTracker().changes(since: next.anchor, in: onDisk)
        XCTAssertNil(lost)
        let old = try await makeTracker().changes(since: Data("2026-12-18T00:00:00Z".utf8), in: onDisk)
        XCTAssertNil(old)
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

    func testSavingAnExistingFileMakesAVersionAndIsNoticed() async throws {
        let session = try await LiveSession.signIn(try LiveConfig.load())
        let drives = DriveService(apollo: session.apollo)
        let transfers = FileTransfers(client: session.sdk)
        let root = try await drives.driveRoots()[0]
        let folder = try await drives.createFolder(parentId: root.id, name: "Sync \(UUID().uuidString.prefix(6))")
        let tracker = ChangeTracker(file: directory.appending(path: "state.json"), source: .init(drives))

        let before = Data("first".utf8)
        let id = try await transfers.upload(try local(before), named: "note.txt", to: folder, progress: Progress(totalUnitCount: -1))
        let created = try await drives.entry(id: id)
        let first = try await tracker.changes(since: try await tracker.currentAnchor(), in: [root.id, folder])
        XCTAssertTrue(try XCTUnwrap(first).updated.contains { $0.id == id })
        // Listings and lookups must agree, or every item would look changed every time.
        let quiet = try await tracker.changes(since: try XCTUnwrap(first).anchor, in: [root.id, folder])
        XCTAssertEqual(quiet?.updated.map(\.name), [])
        let lookedUp = try await drives.entry(id: root.id)
        XCTAssertEqual(lookedUp.name, root.name)
        XCTAssertEqual(lookedUp.parentId, root.parentId)
        XCTAssertEqual(lookedUp.syncFingerprint, root.syncFingerprint)

        let after = Data((0..<6_000_000).map { UInt8(truncatingIfNeeded: $0 &* 31 >> 3) })
        let progress = Progress(totalUnitCount: -1)
        let version = try await transfers.replaceContents(of: id, with: try local(after), named: "note.txt", progress: progress)
        let saved = try await drives.entry(id: id)
        XCTAssertEqual(saved.versionId, version)
        XCTAssertNotEqual(saved.versionId, created.versionId)
        XCTAssertEqual(progress.totalUnitCount, 6_000_000)

        let next = try await tracker.changes(since: try XCTUnwrap(first).anchor, in: [root.id, folder])
        XCTAssertTrue(try XCTUnwrap(next).updated.contains { $0.id == id })

        let (contents, _) = try await download(transfers, saved)
        XCTAssertEqual(contents, after)
        let (old, _) = try await download(transfers, created)
        XCTAssertEqual(old, before, "the earlier save must stay in the history")

        // A part sits at its own offset, and stops at the end of the file.
        let (part, last) = try await download(transfers, saved, range: 4_997_120...6_999_999)
        XCTAssertEqual(last, 5_999_999)
        XCTAssertEqual(part[4_997_120...], after[4_997_120...])

        let other = try await drives.createFolder(parentId: root.id, name: "Elsewhere")
        try await drives.move(id: id, to: other)
        let moved = try await tracker.changes(since: try XCTUnwrap(next).anchor, in: [root.id, folder])
        XCTAssertEqual(moved?.deleted, [])
        XCTAssertEqual(moved?.updated.first { $0.id == id }?.parentId, other)
    }

    func testEmptyFile() async throws {
        let session = try await LiveSession.signIn(try LiveConfig.load())
        let drives = DriveService(apollo: session.apollo)
        let transfers = FileTransfers(client: session.sdk)
        let root = try await drives.driveRoots()[0]
        let id = try await transfers.upload(try local(Data()), named: "empty.txt", to: root.id, progress: Progress(totalUnitCount: -1))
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
