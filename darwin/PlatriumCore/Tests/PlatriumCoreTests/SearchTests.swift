import XCTest
@testable import PlatriumCore

final class SearchTests: XCTestCase {
    private func matches(_ text: String, in name: String) -> [String] {
        NameMatch.ranges(of: text, in: name).map { String(name[$0]) }
    }

    func testMatchesIgnoreCaseAndAccents() {
        XCTAssertEqual(matches("resume", in: "My Résumé.pdf"), ["Résumé"])
        XCTAssertEqual(matches("RE", in: "report"), ["re"])
        XCTAssertEqual(matches("report 2026", in: "2026 Report.pdf"), ["Report", "2026"])
        XCTAssertEqual(matches("x", in: "report"), [])
        XCTAssertEqual(matches(" ", in: "report"), [])
    }

    func testMatchesTheStartOfAWordFirst() {
        let name = "Unplanned plan"
        XCTAssertEqual(NameMatch.ranges(of: "plan", in: name).map { name.distance(from: name.startIndex, to: $0.lowerBound) }, [10])
        XCTAssertEqual(NameMatch.ranges(of: "lan", in: name).map { name.distance(from: name.startIndex, to: $0.lowerBound) }, [3])
    }

    func testModifiedRanges() throws {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = try XCTUnwrap(TimeZone(identifier: "UTC"))
        let now = try Date("2026-03-05T15:00:00Z", strategy: .iso8601)
        func range(_ modified: SearchFilters.Modified) -> [String?] {
            let range = modified.range(now: now, calendar: calendar)
            return [range.from, range.before].map { $0?.formatted(.iso8601) }
        }
        XCTAssertEqual(range(.today), ["2026-03-05T00:00:00Z", nil])
        XCTAssertEqual(range(.week), ["2026-02-26T00:00:00Z", nil])
        XCTAssertEqual(range(.month), ["2026-02-03T00:00:00Z", nil])
        XCTAssertEqual(range(.year), ["2026-01-01T00:00:00Z", nil])
        XCTAssertEqual(range(.lastYear), ["2025-01-01T00:00:00Z", "2026-01-01T00:00:00Z"])
    }
}

/// Runs against a live engine; see `LiveConfig`.
final class SearchLiveTests: XCTestCase {
    func testFindsFiltersAndPages() async throws {
        let live = try await LiveSession.signIn(LiveConfig.load())
        let drives = DriveService(apollo: live.apollo)
        // Of letters only, so that it is one word.
        let word = String(UUID().uuidString.compactMap { $0.hexDigitValue }.map { Character(UnicodeScalar(UInt8(97 + $0))) })
        let driveId = try await drives.createSharedDrive(name: "Swift search \(word)")
        let folderId = try await drives.createFolder(parentId: driveId, name: "Café \(word)")
        for i in 0..<3 { try await drives.createFolder(parentId: folderId, name: "\(word) \(i)") }

        let cafe = try await drives.search("\(word.uppercased()) cafe")
        XCTAssertEqual(cafe.hits.map(\.id), [folderId])
        XCTAssertEqual(cafe.hits.first?.location, ["Swift search \(word)"])
        XCTAssertNil(cafe.narrowed)

        let inDrive = SearchFilters(kind: .folder, modified: .today, location: .drive(id: driveId))
        let first = try await drives.search(word, filters: inDrive, pageSize: 3)
        let second = try await drives.search(word, filters: inDrive, after: try XCTUnwrap(first.nextCursor), pageSize: 3)
        XCTAssertEqual(Set((first.hits + second.hits).map(\.id)).count, 4)
        XCTAssertNil(second.nextCursor)

        let nothing = SearchFilters(modified: .lastYear, location: .drive(id: driveId))
        let found = try await drives.search(word, filters: nothing).hits
        XCTAssertEqual(found, [])

        let typing = try await drives.search("ca", currentFolderId: folderId, typing: true)
        XCTAssertEqual(typing.narrowed, .nameStart)
        XCTAssertTrue(typing.hits.contains { $0.id == folderId })
        let done = try await drives.search("af", currentFolderId: folderId)
        XCTAssertEqual(done.narrowed, .currentDrive)
        XCTAssertTrue(done.hits.contains { $0.id == folderId })
    }
}
