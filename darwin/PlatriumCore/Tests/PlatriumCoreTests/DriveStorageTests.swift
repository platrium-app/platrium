import XCTest
@testable import PlatriumCore

final class DriveStorageTests: XCTestCase {
    private func storage(_ files: Int64, _ versions: Int64 = 0, limit: Int64? = 100, counts: Bool = false) -> DriveStorage {
        DriveStorage(files: files, versions: versions, limit: limit, countsVersions: counts)
    }

    func testTheColorSaysHowFullItIs() {
        XCTAssertEqual([0, 50, 51, 75, 76, 120].map { storage($0).level }, [.low, .low, .medium, .medium, .high, .high])
        XCTAssertEqual(storage(40, 40).level, .low)
        XCTAssertEqual(storage(40, 40, counts: true).level, .high)
        XCTAssertNil(storage(40, limit: nil).percent)
    }

    func testTheTextNamesOldVersionsThatDontCount() {
        XCTAssertTrue(storage(5_000_000, 3_000_000, limit: 10_000_000).text.hasSuffix("(50%), and \(DriveStorage.size(3_000_000)) in old versions"))
        XCTAssertTrue(storage(5_000_000, 3_000_000, limit: 10_000_000, counts: true).text.hasSuffix("(80%)"))
        XCTAssertEqual(storage(5_000_000, limit: nil).text, "\(DriveStorage.size(5_000_000)) used")
    }

    func testWhatFreesRoom() {
        XCTAssertTrue(storage(80).hasMoreRoom(than: storage(100)))
        XCTAssertTrue(storage(100, limit: 200).hasMoreRoom(than: storage(100)))
        XCTAssertTrue(storage(100, limit: nil).hasMoreRoom(than: storage(100)))
        XCTAssertFalse(storage(100).hasMoreRoom(than: storage(100)))
        XCTAssertFalse(storage(100).hasMoreRoom(than: storage(80)))
        XCTAssertFalse(storage(0).hasMoreRoom(than: storage(0, limit: nil)))
    }

    func testAFullDriveIsExplained() {
        XCTAssertEqual(SharingFormat.friendlyMessage(code: "STORAGE_FULL", message: "storage full: not enough space left in the drive"), "Not enough space left in the drive.")
        XCTAssertEqual(SharingFormat.friendlyMessage(code: "STORAGE_FULL", message: nil), "Not enough space left.")
    }
}
