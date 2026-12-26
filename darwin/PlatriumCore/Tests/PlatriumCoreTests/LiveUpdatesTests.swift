import XCTest
@testable import PlatriumCore

final class LiveUpdatesTests: XCTestCase {
    func testToldChangesAreReadFromTheFeed() async throws {
        let server = FakeLiveServer(["a", "b"])
        let heard = Heard()
        let run = follow(server, heard)
        defer { run.cancel() }
        try await until { await server.followed == ["a", "b"] }

        await server.change("a", item: "x")
        try await until { await heard.items == ["x"] }
        await server.change("b", item: "y")
        try await until { await heard.items == ["x", "y"] }
    }

    func testWhatHappenedWithoutAConnectionIsNotMissed() async throws {
        let server = FakeLiveServer(["a"])
        let heard = Heard()
        let run = follow(server, heard)
        defer { run.cancel() }
        try await until { await server.followed == ["a"] }

        await server.goAway()
        await server.change("a", item: "x")
        try await Task.sleep(for: .milliseconds(100))
        var items = await heard.items
        XCTAssertEqual(items, [])
        await server.comeBack()
        try await until { await heard.items == ["x"] }
        try await until { await heard.reached == 2 }
        items = await heard.items
        XCTAssertEqual(items, ["x"], "it came twice")
    }

    func testAShareThatIsGoneIsNotFollowedAnyMore() async throws {
        let server = FakeLiveServer(["a", "share"])
        let heard = Heard()
        let run = follow(server, heard)
        defer { run.cancel() }
        try await until { await server.followed == ["a", "share"] }

        await server.remove("share")
        try await until { await server.followed == ["a"] }
        let anything = await heard.anything
        XCTAssertGreaterThan(anything, 0)
    }

    func testADriveCanChangeWithoutAnythingInTheFeed() async throws {
        let server = FakeLiveServer(["a"])
        let heard = Heard()
        let run = follow(server, heard)
        defer { run.cancel() }
        try await until { await heard.empty == 1 } // the server starts with all of them
        await server.free("a")
        try await until { await heard.empty == 2 }
        let items = await heard.items
        XCTAssertEqual(items, [])
    }

    func testAnExpiredTokenStartsOver() async throws {
        let server = FakeLiveServer(["a"])
        let heard = Heard()
        let run = follow(server, heard)
        defer { run.cancel() }
        try await until { await server.followed == ["a"] }
        await server.expire()
        await server.change("a", item: "x")
        try await until { await heard.anything > 0 }
        await server.change("a", item: "y")
        try await until { await heard.items == ["y"] }
    }

    func testItEndsWhenSignedOut() async throws {
        let server = FakeLiveServer(["a"])
        let run = follow(server, Heard())
        try await until { await server.followed == ["a"] }
        await server.signOut()
        await run.value
    }

    func testWhatAFolderShows() {
        let entry = DriveEntry(id: "x", parentId: "folder", name: "x", isFolder: false)
        let added = DriveChanges.items([SyncChange(id: "x", entry: entry)])
        XCTAssertTrue(added.show(in: "folder"))
        XCTAssertFalse(added.show(in: "other"))
        let gone = DriveChanges.items([SyncChange(id: "x")])
        XCTAssertTrue(gone.show(in: "folder", items: ["x"]))
        XCTAssertTrue(gone.show(in: "inside", above: ["x"]))
        XCTAssertFalse(gone.show(in: "folder"))
        XCTAssertTrue(DriveChanges.anything.show(in: "folder"))
    }

    private func follow(_ server: FakeLiveServer, _ heard: Heard) -> Task<Void, Never> {
        let updates = LiveUpdates(server: server, retry: .milliseconds(20))
        return Task { await updates.run(onReached: { await heard.reach() }, onChange: { await heard.hear($0) }) }
    }

    private func until(_ condition: () async -> Bool, line: UInt = #line) async throws {
        for _ in 0..<500 {
            if await condition() { return }
            try await Task.sleep(for: .milliseconds(10))
        }
        XCTFail("it never happened", line: line)
    }
}

private actor Heard {
    var items: [String] = []
    var anything = 0
    var empty = 0
    var reached = 0
    func reach() { reached += 1 }
    func hear(_ changes: DriveChanges) {
        switch changes {
        case .items(let all):
            items += all.map(\.id)
            if all.isEmpty { empty += 1 }
        case .anything: anything += 1
        }
    }
}

private actor FakeLiveServer: LiveServer {
    private var log: [String: [String]]
    private var isAway = false
    private var isSignedOut = false
    private var oldest = 0
    private var live: AsyncThrowingStream<[String], any Error>.Continuation?
    private(set) var followed: Set<String> = []

    init(_ roots: [String]) { log = Dictionary(uniqueKeysWithValues: roots.map { ($0, []) }) }

    func change(_ root: String, item: String) {
        log[root]?.append(item)
        live?.yield([root])
    }
    /// More room in the drive isn't in the feed.
    func free(_ root: String) { live?.yield([root]) }
    func remove(_ root: String) {
        log[root] = nil
        live?.yield([root])
    }
    /// Every token so far is too old.
    func expire() { oldest = log.values.map(\.count).max()! + 1 }
    func goAway() {
        isAway = true
        live?.finish(throwing: URLError(.networkConnectionLost))
    }
    func comeBack() { isAway = false }
    func signOut() {
        isSignedOut = true
        live?.finish()
    }

    private func check() throws {
        if isAway { throw URLError(.cannotConnectToHost) }
        if isSignedOut { throw SharingError(code: "UNAUTHENTICATED", serverMessage: nil) }
    }

    func roots() throws -> [SyncRoot] {
        try check()
        return log.map { id, changes in
            SyncRoot(entry: DriveEntry(id: id, parentId: nil, name: id, isFolder: true), driveId: id, token: "\(changes.count):\(oldest)")
        }
    }

    func changes(in rootId: String, since token: String) throws -> SyncPage {
        try check()
        guard let changes = log[rootId] else { throw SharingError(code: "NOT_FOUND", serverMessage: nil) }
        let parts = token.split(separator: ":").compactMap { Int($0) }
        guard parts[1] == oldest else { throw SyncTokenExpired() }
        // One at a time, to see that all pages are read.
        let next = min(parts[0] + 1, changes.count)
        return SyncPage(
            changes: changes[parts[0]..<next].map { SyncChange(id: $0) },
            next: "\(next):\(oldest)", more: next < changes.count
        )
    }

    func rootsChanged(_ rootIds: [String]) throws -> AsyncThrowingStream<[String], any Error> {
        try check()
        followed = Set(rootIds)
        return AsyncThrowingStream { continuation in
            live = continuation
            continuation.yield(rootIds)
        }
    }
}

final class LiveUpdatesLiveTests: XCTestCase {
    /// The real socket, sign-in and feed.
    func testAServerTellsWhatChanged() async throws {
        let session = try await LiveSession.signIn(LiveConfig.load())
        let drives = session.drives
        let heard = Heard()
        let updates = LiveUpdates(server: session.server, account: session.account, vault: session.vault) {}
        let run = Task { await updates.run(onReached: { await heard.reach() }, onChange: { await heard.hear($0) }) }
        defer { run.cancel() }
        while await heard.reached == 0 { try await Task.sleep(for: .milliseconds(20)) }
        try await Task.sleep(for: .seconds(1))
        let drive = try await drives.driveRoots()[0]
        let id = try await drives.createFolder(parentId: drive.id, name: "Live \(UUID())")
        for _ in 0..<200 where await !heard.items.contains(id) { try await Task.sleep(for: .milliseconds(20)) }
        let items = await heard.items
        XCTAssertTrue(items.contains(id))
        try await drives.trash(ids: [id])
    }
}
