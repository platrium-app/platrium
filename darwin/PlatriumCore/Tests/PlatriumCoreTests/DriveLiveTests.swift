import XCTest
@testable import PlatriumCore

final class DriveNameTests: XCTestCase {
    func testNormalized() {
        XCTAssertEqual(DriveName.normalized("  Plans "), "Plans")
        XCTAssertNil(DriveName.normalized(" \n"))
        XCTAssertNil(DriveName.normalized("same ", replacing: "same"))
    }
}

final class TrashedEntryTests: XCTestCase {
    func testTimeLeft() {
        let now = Date(timeIntervalSince1970: 1_000_000)
        func left(_ seconds: Double) -> String? {
            TrashedEntry(entry: DriveEntry(id: "a", parentId: "p", name: "a", isFolder: false), purgeAfter: now + seconds).timeLeft(now: now)
        }
        let day = 86_400.0
        XCTAssertEqual(left(30 * day - 5), "30 days left")
        XCTAssertEqual(left(day + 60), "2 days left")
        XCTAssertEqual(left(day), "1 day left")
        XCTAssertEqual(left(60), "Less than a day left")
        XCTAssertEqual(left(-60), "Less than a day left")
    }
}

/// Runs against a live engine; see `LiveConfig`.
final class DriveLiveTests: XCTestCase {
    func testCreateRenameAndInspect() async throws {
        let cfg = try LiveConfig.load()
        let drives = DriveService(apollo: try await LiveSession.signIn(cfg).apollo)

        let allowed = try await drives.canCreateSharedDrive()
        try XCTSkipUnless(allowed, "this user may not create shared drives")
        // Shared drive names are unique in an organization.
        let driveName = "Swift test \(UUID().uuidString)"
        let driveId = try await drives.createSharedDrive(name: driveName)
        do {
            try await drives.createSharedDrive(name: driveName)
            XCTFail("a taken name must be refused")
        } catch let error as SharingError {
            XCTAssertEqual(error.code, "CONFLICT")
        }

        let root = try await drives.details(id: driveId)
        XCTAssertEqual(root.entry.name, driveName)
        XCTAssertEqual(root.drive?.isShared, true)
        XCTAssertNil(root.entry.parentId)

        let folderId = try await drives.createFolder(parentId: driveId, name: "Before")
        try await drives.rename(id: folderId, to: "After")
        let page = try await drives.entries(in: .folder(id: driveId))
        XCTAssertEqual(page.entries.map(\.name), ["After"])
        XCTAssertNil(page.nextCursor)

        let folder = try await drives.details(id: folderId)
        XCTAssertEqual(folder.path.map(\.name), [driveName])
        XCTAssertTrue(folder.entry.isFolder)
        XCTAssertNotNil(folder.entry.createdAt)

        _ = try await drives.entries(in: .sharedWithMe)
    }

    func testPagingReturnsEveryEntryOnce() async throws {
        let cfg = try LiveConfig.load()
        let drives = DriveService(apollo: try await LiveSession.signIn(cfg).apollo)
        let driveId = try await drives.createSharedDrive(name: "Swift paging \(UUID().uuidString)")
        for i in 0..<55 { try await drives.createFolder(parentId: driveId, name: "Folder \(i)") }

        let first = try await drives.entries(in: .folder(id: driveId))
        let second = try await drives.entries(in: .folder(id: driveId), after: try XCTUnwrap(first.nextCursor))
        XCTAssertEqual(Set((first.entries + second.entries).map(\.id)).count, 55)
        XCTAssertNil(second.nextCursor)
    }

    func testRevokedTokenStopsWorking() async throws {
        let cfg = try LiveConfig.load()
        let server = Server(name: "live", url: try ServerURL.normalize(cfg.server))
        let repository = AccountRepository(database: try AppDatabase.inMemory())
        let stored = try repository.addServer(url: server.url)
        let vault = InMemoryTokenVault()
        let service = SignInService(
            repository: repository, vault: vault, backend: SDKAuthBackend(),
            device: DeviceDescriptor(platform: "MACOS", name: "Platrium on Test Runner", appVersion: "0.0.1")
        )
        let browser = FakeBrowser(base: server.url)
        try await browser.logIn(email: cfg.email, password: cfg.password)
        let account = try await service.signIn(to: stored) { url, _ in try await browser.approve(authorizeURL: url) }.account
        let token = try XCTUnwrap(try vault.token(for: account.id))

        try await ClientFactory.revoke(token: token, on: stored)
        let apollo = try ClientFactory.makeApollo(server: stored, account: account, vault: vault) { _ in }
        do {
            _ = try await DriveService(apollo: apollo).canCreateSharedDrive()
            XCTFail("a revoked token was accepted")
        } catch {}
    }
}
