import Apollo
import PlatriumGraphQL
import XCTest
@testable import PlatriumCore

/// Runs against a live engine; see `LiveConfig`.
final class SavedListsLiveTests: XCTestCase {
    func testTheLastListIsThereWithoutAServer() async throws {
        let live = try await LiveSession.signIn(try LiveConfig.load())
        let caches = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: caches) }
        let lists = SavedLists(accountId: "me", in: caches)
        func client(_ server: Server) throws -> ApolloClient {
            try ClientFactory.makeApollo(server: server, account: live.account, vault: live.vault, savedLists: lists) { _ in }
        }
        func open(_ server: Server) throws -> DriveService { DriveService(apollo: try client(server)) }

        let drives = try open(live.server)
        let root = try await drives.driveRoots()[0]
        let folder = try await drives.createFolder(parentId: root.id, name: "Saved \(UUID().uuidString.prefix(6))")
        for name in ["a", "b", "c"] { _ = try await drives.createFolder(parentId: folder, name: name) }
        do { _ = try await drives.entries(in: .folder(id: folder), saved: true); XCTFail("never read") } catch { XCTAssertTrue(error is NothingSaved) }
        let first = try await drives.entries(in: .folder(id: folder), pageSize: 2)
        _ = try await drives.entries(in: .folder(id: folder), after: first.nextCursor, pageSize: 2)
        _ = try await drives.details(id: folder)
        _ = try await drives.canCreateSharedDrive()

        // Started again, with nobody at that address.
        var nowhere = live.server
        nowhere.url = "http://127.0.0.1:9"
        let offline = try open(nowhere)
        let page = try await offline.entries(in: .folder(id: folder), pageSize: 2, saved: true)
        XCTAssertEqual(page.entries, first.entries)
        let rest = try await offline.entries(in: .folder(id: folder), after: page.nextCursor, pageSize: 2, saved: true)
        XCTAssertEqual((page.entries + rest.entries).map(\.name).sorted(), ["a", "b", "c"])
        let details = try await offline.details(id: folder, saved: true)
        XCTAssertEqual(details.path.map(\.id), [root.id])
        do { _ = try await offline.entries(in: .folder(id: folder), pageSize: 2); XCTFail("must fail") } catch { XCTAssertTrue(error is URLError, "\(error)") }

        // Only lists are kept, and nothing after signing out.
        do { _ = try await client(nowhere).saved(CanCreateSharedDriveQuery()); XCTFail("not a list") } catch { XCTAssertTrue(error is NothingSaved) }
        lists.delete()
        do { _ = try await open(nowhere).entries(in: .folder(id: folder), pageSize: 2, saved: true); XCTFail("deleted") } catch {}
        XCTAssertTrue(FileManager.default.fileExists(atPath: caches.path))
    }
}
