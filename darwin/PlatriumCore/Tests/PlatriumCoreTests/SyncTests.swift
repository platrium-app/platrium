import FileProvider
import PlatriumSDK
import XCTest
@testable import PlatriumCore

enum PlatriumErrors { static let conflict = PlatriumError.Conflict("newer") }

/// What the system would have on disk, following only what the engine reports.
struct FakeSystem {
    var items: [String: DriveEntry] = [:]
    var listed = Set<String>()
    var anchor: Data?

    mutating func open(_ folder: String, _ engine: SyncEngine) async throws {
        var cursor: String?
        repeat {
            let page = try await engine.contents(of: folder, after: cursor)
            for entry in page.entries { items[entry.id] = entry }
            cursor = page.nextCursor
        } while cursor != nil
        listed.insert(folder)
    }

    /// Asks for changes like the system does. `limit` is small, to see several batches.
    mutating func update(_ engine: SyncEngine, limit: Int = 4) async throws {
        while true {
            let from: Data
            if let anchor { from = anchor } else {
                from = try await engine.currentAnchor()
                items = Dictionary(uniqueKeysWithValues: try await engine.everything(onDisk: Array(listed)).map { ($0.id, $0) })
            }
            guard let changes = try await engine.changes(since: from, limit: limit) else {
                anchor = nil
                continue
            }
            for entry in changes.updated { items[entry.id] = entry }
            for id in changes.deleted { items[id] = nil; listed.remove(id) }
            anchor = changes.anchor
            if !changes.more { return }
        }
    }

    var picture: [String: String] {
        items.mapValues { $0.parentId == SyncStore.trash ? "trash/\($0.name)" : "\($0.parentId ?? "")/\($0.name)/\($0.versionId ?? "")" }
    }
}

class SyncTestCase: XCTestCase {
    var server: FakeSyncServer!
    var engine: SyncEngine!
    var system = FakeSystem()
    let directory = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)

    override func setUp() async throws {
        server = FakeSyncServer()
        await server.add("Drive", in: nil, folder: true, id: "drive")
        await server.add("Folder", in: "drive", folder: true, id: "folder")
        await server.add("a", in: "drive", contents: "a1", id: "a")
        await server.add("b", in: "folder", contents: "b1", id: "b")
        try restart()
        system = FakeSystem()
        for folder in ["drive", "folder"] { try await system.open(folder, engine) }
        try await system.update(engine)
    }

    override func tearDown() { try? FileManager.default.removeItem(at: directory) }

    /// As after the extension was killed.
    func restart() throws {
        engine = SyncEngine(server: server, store: try SyncStore(directory: directory.appending(path: "sync")), syncsTrash: true)
    }

    func file(_ contents: String) throws -> URL {
        let url = directory.appending(path: UUID().uuidString)
        try Data(contents.utf8).write(to: url)
        return url
    }

    func problems() throws -> [String] { try engine.store.problems().map(\.id) }

    func change(
        _ id: String, parent: String? = nil, name: String? = nil, contents: String? = nil, base: String? = nil, failOnConflict: Bool = false
    ) async throws -> SyncEngine.Result {
        let known = system.items[id]
        let result = try await engine.change(.init(
            id: id, parentId: parent ?? known?.parentId ?? "drive", name: name ?? known?.name ?? id, isMoved: parent != nil,
            isRenamed: name != nil, contents: try contents.map(file), base: base ?? known?.versionId, failOnConflict: failOnConflict
        ), progress: Progress())
        if let entry = result.entry { system.items[entry.id] = entry } else { system.items[id] = nil }
        if let entry = result.entry, entry.id != id { system.items[id] = nil }
        return result
    }

    func create(_ name: String, in parent: String = "drive", contents: String? = "new", key: String = "key", mayExist: Bool = false, modified: Date? = nil) async throws -> SyncEngine.Result {
        let result = try await engine.create(.init(
            key: key, parentId: parent, name: name, isFolder: contents == nil, contents: try contents.map(file), modified: modified, mayExist: mayExist
        ), progress: Progress())
        if let entry = result.entry {
            system.items[entry.id] = entry
            if entry.isFolder { system.listed.insert(entry.id) }
        }
        return result
    }

    func assertInSync(_ message: String = "", file: StaticString = #filePath, line: UInt = #line) async throws {
        try await system.update(engine)
        let expected = await server.picture(in: system.listed)
        XCTAssertEqual(system.picture, expected, message, file: file, line: line)
    }

    func names(in parent: String) async -> [String] {
        await server.items.values.filter { $0.entry.parentId == parent && !$0.isTrashed }.map(\.entry.name).sorted()
    }
    func versions(_ id: String) async -> [String] { await server.items[id]?.versions.map { String(decoding: $0.contents, as: UTF8.self) } ?? [] }
}

/// Changes on the server that have to arrive here.
final class SyncReadingTests: SyncTestCase {
    func testOnlyChangesAreReported() async throws {
        let quiet = try await engine.changes(since: system.anchor!)!
        XCTAssertTrue(quiet.updated.isEmpty && quiet.deleted.isEmpty && !quiet.more)
        XCTAssertEqual(quiet.anchor, system.anchor)
        await server.edit("a", "a2")
        let next = try await engine.changes(since: system.anchor!)!
        XCTAssertEqual(next.updated.map(\.id), ["a"])
    }

    func testNothingChangedCostsOneRequest() async throws {
        await server.forgetRequests()
        try await system.update(engine)
        let requests = await server.requests
        XCTAssertEqual(requests, ["roots"])
    }

    func testAnyOlderAnchorStillWorks() async throws {
        let old = system
        for round in 0..<5 {
            await server.edit("a", "round \(round)")
            await server.add("n\(round)", in: "folder")
            try await system.update(engine)
        }
        await server.trash("b")
        try await assertInSync()
        system = old
        try await assertInSync("from an anchor of long ago")
    }

    func testMoves() async throws {
        await server.add("Elsewhere", in: "drive", folder: true, id: "elsewhere")
        await server.move("b", "elsewhere")
        try await system.update(engine)
        XCTAssertEqual(system.items["b"]?.parentId, "elsewhere", "moved, not deleted")
        await server.move("folder", "elsewhere")
        await server.move("b", "folder")
        try await system.update(engine)
        XCTAssertEqual(system.items["folder"]?.parentId, "elsewhere")
        XCTAssertEqual(system.items["b"]?.parentId, "folder")
    }

    func testMovedOutOfADeletedFolder() async throws {
        await server.move("b", "drive")
        await server.trash("folder")
        try await assertInSync()
        XCTAssertEqual(system.items["b"]?.parentId, "drive")
    }

    func testMovedIntoAFolderNobodyOpened() async throws {
        await server.add("Outer", in: "drive", folder: true, id: "outer")
        await server.add("Inner", in: "outer", folder: true, id: "inner")
        await server.move("a", "inner")
        try await system.update(engine)
        XCTAssertEqual(system.items["a"]?.parentId, "inner")
        XCTAssertNotNil(system.items["inner"], "the system needs the folders above it")
        await server.rename("a", "renamed")
        try await system.update(engine)
        XCTAssertEqual(system.items["a"]?.name, "renamed")
        await server.trash("outer")
        try await system.update(engine)
        XCTAssertNil(system.items["a"])
    }

    func testTrashAndBack() async throws {
        await server.trash("folder")
        try await assertInSync()
        XCTAssertEqual(system.items["folder"]?.parentId, SyncStore.trash)
        XCTAssertNil(system.items["b"], "out of reach")
        await server.putBack("folder")
        try await assertInSync()
        XCTAssertEqual(system.items["b"]?.parentId, "folder", "the system never lists a folder twice, so this has to be reported")
    }

    func testDeletedForeverIsNoticedWhenTheTrashIsOpened() async throws {
        await server.trash("a")
        try await assertInSync()
        await server.purge("a")
        let trash = try await engine.trash()
        XCTAssertEqual(trash, [])
        try await assertInSync()
    }

    func testLosingADrive() async throws {
        await server.removeDrive("drive")
        try await system.update(engine)
        XCTAssertEqual(system.items, [:])
    }

    func testANewDrive() async throws {
        await server.add("Two", in: nil, folder: true, id: "two")
        await server.add("x", in: "two", id: "x")
        try await assertInSync()
        try await system.open("two", engine)
        await server.edit("x", "x2")
        try await assertInSync()
    }

    func testOfflineChangesNothing() async throws {
        let before = system
        await server.set(offline: true)
        do { try await system.update(engine); XCTFail("must fail") } catch { XCTAssertTrue(error is URLError) }
        XCTAssertEqual(system.items, before.items)
        await server.set(offline: false)
        await server.edit("a", "a2")
        try await assertInSync()
    }

    func testAnExpiredToken() async throws {
        await server.trash("b")
        await server.rename("a", "renamed")
        await server.add("c", in: "folder")
        await server.set(expired: true)
        try await assertInSync()
    }

    func testAKilledExtensionGoesOn() async throws {
        await server.edit("a", "a2")
        await server.trash("b")
        // Dies in the middle of reading the feed.
        await server.lose("trash")
        do { try await system.update(engine); XCTFail("must fail") } catch {}
        try restart()
        try await assertInSync()
    }

    func testALostDatabaseStartsOver() async throws {
        try FileManager.default.removeItem(at: directory.appending(path: "sync"))
        try restart()
        await server.trash("b")
        let expired = try await engine.changes(since: system.anchor!)
        XCTAssertNil(expired)
        try await assertInSync()
        await server.add("c", in: "folder")
        try await assertInSync("the folders on disk are followed again")
    }

    func testChangesWhileAFolderIsListed() async throws {
        await server.add("Big", in: "drive", folder: true, id: "big")
        for n in 1...9 { await server.add("f\(n)", in: "big", id: "f\(n)") }
        try await system.update(engine)
        let server = server!
        // After the first page was read, but before it arrives.
        await server.during("children") {
            await server.trash("f1")
            await server.rename("f9", "late")
            await server.add("f0", in: "big", id: "f0")
        }
        try await system.open("big", engine)
        try await assertInSync()
    }

    func testAnchorsAreSmall() async throws {
        XCTAssertLessThan(system.anchor!.count, 500)
    }
}

/// Changes on this device, and all that can go wrong with them.
final class SyncWritingTests: SyncTestCase {
    func testRenameMoveAndSaveAtOnce() async throws {
        let result = try await change("a", parent: "folder", name: "z", contents: "a2")
        XCTAssertEqual(result.entry?.name, "z")
        XCTAssertEqual(result.entry?.parentId, "folder")
        XCTAssertFalse(result.isOutdated)
        try await assertInSync()
        XCTAssertEqual(try problems(), [])
    }

    func testARefusedRenameIsPutBack() async throws {
        await server.refuse("rename")
        let result = try await change("a", name: "z")
        XCTAssertEqual(result.entry?.name, "a", "the system puts the old name back")
        XCTAssertEqual(try problems(), ["a"])
        await server.refuse()
        _ = try await change("a", name: "y")
        XCTAssertEqual(try problems(), [], "it worked now")
        try await assertInSync()
    }

    func testARefusedMoveIsPutBack() async throws {
        await server.refuse("move")
        let result = try await change("b", parent: "drive")
        XCTAssertEqual(result.entry?.parentId, "folder")
        XCTAssertEqual(try problems(), ["b"])
        // Moving to another drive, and next to the drives.
        await server.refuse()
        await server.add("Two", in: nil, folder: true, id: "two")
        try await system.update(engine)
        for target in ["two", NSFileProviderItemIdentifier.rootContainer.rawValue] {
            let result = try await change("a", parent: target)
            XCTAssertEqual(result.entry?.parentId, "drive")
        }
        try await assertInSync()
    }

    func testLostAnswers() async throws {
        func twice(_ request: String, _ work: () async throws -> SyncEngine.Result) async throws {
            await server.lose(request)
            do { _ = try await work(); XCTFail("\(request) must fail") } catch { XCTAssertTrue(error is URLError, "\(error)") }
            try restart()
            _ = try await work()
        }
        try await twice("rename") { try await change("a", name: "z") }
        try await twice("move") { try await change("a", parent: "folder") }
        try await twice("save") { try await change("a", contents: "a2") }
        try await twice("moveToTrash") { try await change("a", parent: SyncStore.trash) }
        try await twice("restore") { try await change("a", parent: "drive") }
        try await twice("upload") { try await create("new.txt") }
        try await twice("createFolder") { try await create("New", contents: nil, key: "key2") }
        try await twice("entry") { try await create("third.txt", key: "key3") }
        try await assertInSync()
        let versions = await versions("a"), names = await names(in: "drive")
        XCTAssertEqual(versions, ["a1", "a2"])
        XCTAssertEqual(names, ["Folder", "New", "a", "new.txt", "third.txt"].map { $0 == "a" ? "z" : $0 }.sorted(), "nothing twice")
        XCTAssertEqual(try problems(), [])
    }

    func testAnUploadKilledAfterItArrived() async throws {
        await server.lose("upload")
        do { _ = try await create("new.txt", contents: "one"); XCTFail("must fail") } catch {}
        // The feed brings it before the system tries again.
        try restart()
        try await system.update(engine)
        let again = try await create("new.txt", contents: "one")
        let names = await names(in: "drive")
        XCTAssertEqual(names.filter { $0 == "new.txt" }.count, 1)
        XCTAssertNotNil(again.entry)
        try await assertInSync()
    }

    func testOfflineAndBack() async throws {
        await server.set(offline: true)
        for work in [{ try await self.change("a", name: "z", contents: "a2") }, { try await self.create("new") }] as [() async throws -> SyncEngine.Result] {
            do { _ = try await work(); XCTFail("must fail") } catch {
                let code = (FileProviderErrors.writing(error, id: .init("a")) as NSError).code
                XCTAssertEqual(code, NSFileProviderError.serverUnreachable.rawValue, "the system tries again")
            }
        }
        XCTAssertEqual(try problems(), [], "waiting is not a problem")
        XCTAssertEqual(try engine.store.waitingCreations().map(\.name), ["new"])
        await server.set(offline: false)
        _ = try await change("a", name: "z", contents: "a2")
        _ = try await create("new")
        XCTAssertTrue(try engine.store.waitingCreations().isEmpty)
        try await assertInSync()
    }

    func testTwoPeopleSave() async throws {
        await server.edit("a", "theirs")
        let result = try await change("a", contents: "mine")
        XCTAssertFalse(result.isOutdated)
        let versions = await server.items["a"]!.versions
        XCTAssertEqual(versions.map { String(decoding: $0.contents, as: UTF8.self) }, ["a1", "theirs", "mine"])
        XCTAssertEqual(versions.map(\.isReplacedUnseen), [false, true, false])
        try await assertInSync()
    }

    func testTheySaveRightAfter() async throws {
        let server = server!
        await server.during("save") { await server.edit("a", "theirs") }
        let result = try await change("a", contents: "mine")
        XCTAssertTrue(result.isOutdated, "the system has to download theirs")
        try await assertInSync()
    }

    func testFailOnConflict() async throws {
        await server.edit("a", "theirs")
        do { _ = try await change("a", contents: "mine", failOnConflict: true); XCTFail("must fail") } catch {
            XCTAssertTrue(FileProviderErrors.isConflict(error))
        }
        let versions = await versions("a")
        XCTAssertEqual(versions, ["a1", "theirs"])
        XCTAssertEqual(try problems(), [], "the app that saved asks the user")
    }

    func testARefusedSaveKeepsTheContents() async throws {
        await server.refuse("save")
        do { _ = try await change("a", contents: "mine"); XCTFail("must fail") } catch {
            XCTAssertEqual((FileProviderErrors.writing(error, id: .init("a")) as NSError).code, NSFileProviderError.cannotSynchronize.rawValue)
        }
        XCTAssertEqual(try problems(), ["a"])
        await server.refuse("upload")
        do { _ = try await create("new"); XCTFail("must fail") } catch {}
        XCTAssertEqual(try problems().sorted(), ["a", "key"])
    }

    func testSavedWhileSomebodyDeletedIt() async throws {
        await server.trash("a")
        let result = try await change("a", contents: "mine")
        XCTAssertEqual(result.entry?.id, "a")
        XCTAssertEqual(result.entry?.parentId, "drive", "an edit wins")
        await server.trash("a")
        await server.purge("a")
        let kept = try await change("a", contents: "mine 2")
        XCTAssertNotNil(kept.entry)
        XCTAssertNotEqual(kept.entry?.id, "a")
        let versions = await versions(kept.entry!.id)
        XCTAssertEqual(versions, ["mine 2"])
        try await assertInSync()
    }

    func testRenamedWhileSomebodyDeletedIt() async throws {
        await server.trash("a")
        await server.purge("a")
        do { _ = try await change("a", name: "z"); XCTFail("must fail") } catch { XCTAssertTrue(FileProviderErrors.isMissing(error)) }
        system.items["a"] = nil
        try await assertInSync()
    }

    func testMovedIntoAFolderThatIsGone() async throws {
        await server.trash("folder")
        do { _ = try await change("a", parent: "folder"); XCTFail("must fail") } catch {
            XCTAssertEqual((error as NSError).code, NSFileProviderError.noSuchItem.rawValue)
        }
        try await assertInSync()
        XCTAssertEqual(system.items["a"]?.parentId, "drive")
    }

    func testARenameWhileAnUploadRuns() async throws {
        let engine = engine!, server = server!, url = try file("a2")
        await server.during("save") {
            _ = try? await engine.change(.init(
                id: "b", parentId: "folder", name: "renamed", isMoved: false, isRenamed: true, contents: nil, base: nil, failOnConflict: false
            ), progress: Progress())
            // Of the same file, from the web.
            await server.rename("a", "theirs")
        }
        let result = try await engine.change(.init(
            id: "a", parentId: "drive", name: "a", isMoved: false, isRenamed: false, contents: url, base: system.items["a"]?.versionId, failOnConflict: false
        ), progress: Progress())
        XCTAssertEqual(result.entry?.name, "theirs")
        try await assertInSync()
    }

    func testAnOldListingDoesNotUndoARename() async throws {
        let engine = engine!, server = server!
        await server.edit("a", "a2")
        // The feed was read before the rename, and arrives after it.
        await server.during("changes") {
            _ = try? await engine.change(.init(
                id: "a", parentId: "drive", name: "mine", isMoved: false, isRenamed: true, contents: nil, base: nil, failOnConflict: false
            ), progress: Progress())
        }
        try await assertInSync()
        XCTAssertEqual(system.items["a"]?.name, "mine")
    }

    func testATakenName() async throws {
        // The server allows it, and the system tells them apart by itself.
        await server.add("same", in: "drive", contents: "theirs", id: "theirs")
        let result = try await create("same", contents: "mine")
        XCTAssertNotEqual(result.entry?.id, "theirs")
        let versions = await versions("theirs")
        XCTAssertEqual(versions, ["theirs"])
        try await assertInSync()
    }

    func testManyQuickSaves() async throws {
        for n in 2...30 { _ = try await change("a", contents: "a\(n)") }
        let versions = await server.items["a"]!.versions
        XCTAssertEqual(versions.count, 30)
        XCTAssertFalse(versions.contains(where: \.isReplacedUnseen))
        try await assertInSync()
    }

    /// How many apps save: write a new file, put it in the place of the old one, and delete that.
    func testSavingWithATemporaryFile() async throws {
        for n in 1...5 {
            let new = try await create("a.tmp", contents: "a\(n)", key: "tmp\(n)").entry!.id
            let old = system.items.values.first { $0.name == "a" && $0.parentId == "drive" }!.id
            _ = try await change(old, name: "a.bak")
            _ = try await change(new, name: "a")
            try await engine.delete(old, recursive: false)
            try await assertInSync()
        }
        let names = await names(in: "drive")
        XCTAssertEqual(names, ["Folder", "a"])
    }

    func testReimport() async throws {
        // The system lost its copy of the state and finds the files on disk.
        let same = try await create("a", contents: "a1", mayExist: true)
        XCTAssertEqual(same.entry?.id, "a")
        let folder = try await create("Folder", contents: nil, key: "key2", mayExist: true)
        XCTAssertEqual(folder.entry?.id, "folder")
        // An old copy must not become the current version.
        let old = try await create("a", contents: "ancient", key: "key3", mayExist: true, modified: .distantPast)
        XCTAssertTrue(old.isOutdated)
        // A newer one was not uploaded yet.
        _ = try await create("a", contents: "newer", key: "key4", mayExist: true, modified: .distantFuture)
        let versions = await versions("a")
        XCTAssertEqual(versions, ["a1", "newer"])
        try await assertInSync()
    }

    func testANewFolderIsFollowed() async throws {
        let id = try await create("New", contents: nil).entry!.id
        await server.add("x", in: id)
        try await assertInSync()
        XCTAssertEqual(system.items.values.filter { $0.parentId == id }.map(\.name), ["x"])
    }

    // MARK: Trash

    func testTrashFromHere() async throws {
        _ = try await change("folder", parent: SyncStore.trash)
        try await assertInSync()
        _ = try await change("folder", parent: "drive")
        try await assertInSync()
        XCTAssertEqual(system.items["b"]?.parentId, "folder")
        // Dragged out to another place than it came from.
        _ = try await change("a", parent: SyncStore.trash)
        let result = try await change("a", parent: "folder")
        XCTAssertEqual(result.entry?.parentId, "folder")
        try await assertInSync()
    }

    func testDelete() async throws {
        try await engine.delete("a", recursive: false)
        try await assertInSync()
        XCTAssertEqual(system.items["a"]?.parentId, SyncStore.trash, "the first time to the trash")
        await server.refuse("deleteForever")
        do { try await engine.delete("a", recursive: false); XCTFail("must fail") } catch let error as SyncEngine.DeletionRefused {
            XCTAssertEqual(error.entry.parentId, SyncStore.trash)
        }
        await server.refuse()
        await server.lose("deleteForever")
        do { try await engine.delete("a", recursive: false); XCTFail("must fail") } catch {}
        try await engine.delete("a", recursive: false)
        try await assertInSync()
        let gone = await server.items["a"]
        XCTAssertNil(gone)
    }

    func testAFullFolderIsOnlyDeletedWithItsContents() async throws {
        do { try await engine.delete("folder", recursive: false); XCTFail("must fail") } catch {
            XCTAssertEqual((error as NSError).code, NSFileProviderError.directoryNotEmpty.rawValue)
        }
        try await engine.delete("folder", recursive: true)
        try await assertInSync()
    }

    func testARefusedTrashComesBack() async throws {
        await server.refuse("moveToTrash")
        let result = try await change("a", parent: SyncStore.trash)
        XCTAssertEqual(result.entry?.parentId, "drive")
        do { try await engine.delete("a", recursive: false); XCTFail("must fail") } catch let error as SyncEngine.DeletionRefused {
            XCTAssertEqual(error.entry.id, "a")
        }
        try await assertInSync()
    }

    func testWithoutATrashDeletedIsGone() async throws {
        engine = SyncEngine(server: server, store: try SyncStore(directory: directory.appending(path: "other")), syncsTrash: false)
        system = FakeSystem()
        for folder in ["drive", "folder"] { try await system.open(folder, engine) }
        try await engine.delete("a", recursive: false)
        try await system.update(engine)
        XCTAssertNil(system.items["a"])
        XCTAssertNotNil(system.items["b"])
    }
}

/// Everything at once, at random. Once it is quiet, both sides have to agree.
final class SyncRandomTests: SyncTestCase {
    func testEverythingAtOnce() async throws {
        let rounds = Int(ProcessInfo.processInfo.environment["SYNC_ROUNDS"] ?? "") ?? 40
        for round in 0..<rounds {
            try? FileManager.default.removeItem(at: directory)
            try await setUp()
            let server = server!, directory = directory
            await server.set(slow: true)
            for id in 0..<4 { await server.add("Sub", in: "drive", folder: true, id: "sub\(id)") }

            for step in 0..<12 {
                let engine = engine!, snapshot = system
                try await withThrowingTaskGroup(of: Void.self) { group in
                    group.addTask { for _ in 0..<4 { await Self.act(on: server, step) } }
                    group.addTask { for n in 0..<3 { await Self.act(through: engine, snapshot, directory, "\(step)-\(n)") } }
                    if Bool.random() { group.addTask { _ = try? await engine.sync() } }
                    if Bool.random() { group.addTask { _ = try? await engine.trash() } }
                    if Int.random(in: 0..<6) == 0 { await server.set(expired: true) }
                    if Int.random(in: 0..<4) == 0 { await server.lose(["entry", "changes", "children", "trash", "rename", "save", "upload"].randomElement()!) }
                    try await group.waitForAll()
                }
                // A copy made of the engine's reports, whichever folders happen to be open.
                for folder in ["sub\(step % 4)", "folder"] where Bool.random() {
                    do { try await system.open(folder, engine) } catch {}
                }
                do { try await system.update(engine) } catch {}
                if Int.random(in: 0..<4) == 0 { try restart() }
            }
            await server.set(slow: false)
            _ = try? await engine.sync()
            // Purges are found by looking at the trash.
            _ = try? await engine.trash()
            _ = try await engine.trash()
            try await system.update(engine)

            // The system may know more than the open folders, but nothing may be wrong or missing.
            let truth = await server.picture()
            for (id, state) in system.picture where truth[id] != state {
                return XCTFail("round \(round): \(id) is \(state), but \(truth[id] ?? "gone") on the server")
            }
            for folder in system.listed where truth[folder] != nil && !truth[folder]!.hasPrefix("trash/") {
                for (id, state) in truth where state.hasPrefix("\(folder)/") && system.items[id] == nil {
                    let log = await server.log
                    return XCTFail("round \(round): \(id) \(state) is missing here, listed \(try engine.store.isListed(folder)), known \(String(describing: try engine.store.entry(id)))\n" + log.suffix(80).joined(separator: "\n"))
                }
            }
            for (id, state) in truth where state.hasPrefix("trash/") && system.items[id] == nil {
                return XCTFail("round \(round): \(id) is missing in the trash")
            }
        }
    }

    private static func pick(_ server: FakeSyncServer, folders: Bool? = nil) async -> String {
        await server.items.values.filter { folders == nil || $0.entry.isFolder == folders }.randomElement()?.entry.id ?? "drive"
    }

    private static func act(on server: FakeSyncServer, _ step: Int) async {
        let id = await pick(server), folder = await pick(server, folders: true)
        guard id != "drive" else { return }
        switch Int.random(in: 0..<8) {
        case 0: await server.add("s\(step)", in: folder, folder: true)
        case 1: await server.add("f\(step)", in: folder, contents: "\(step)")
        case 2: await server.rename(id, "r\(step)")
        case 3, 4: await server.move(id, folder)
        case 5: await server.trash(id)
        case 6: await server.putBack(id)
        default: if await server.items[id]?.isTrashed == true { await server.purge(id) } else { await server.edit(await pick(server, folders: false), "e\(step)") }
        }
    }

    private static func act(through engine: SyncEngine, _ system: FakeSystem, _ directory: URL, _ step: String) async {
        guard let item = system.items.values.filter({ $0.parentId != nil }).randomElement(),
              let folder = system.items.values.filter({ $0.isFolder && $0.parentId != SyncStore.trash }).randomElement() else { return }
        let url = directory.appending(path: UUID().uuidString)
        try? Data("mine \(step)".utf8).write(to: url)
        let what = Int.random(in: 0..<6)
        do {
            switch what {
            case 0:
                _ = try await engine.create(.init(key: step, parentId: folder.id, name: "m\(step)", isFolder: Bool.random(), contents: url, modified: nil, mayExist: false), progress: Progress())
            case 1: try await engine.delete(item.id, recursive: true)
            default:
                _ = try await engine.change(.init(
                    id: item.id, parentId: what == 2 ? folder.id : what == 3 ? SyncStore.trash : item.parentId!, name: "n\(step)",
                    isMoved: what == 2 || what == 3, isRenamed: what == 4, contents: what == 5 && !item.isFolder ? url : nil,
                    base: item.versionId, failOnConflict: false
                ), progress: Progress())
            }
        } catch {}
    }
}
