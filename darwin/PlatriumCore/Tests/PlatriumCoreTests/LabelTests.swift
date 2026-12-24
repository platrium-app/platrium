import XCTest
@testable import PlatriumCore

final class LabelTests: XCTestCase {
    func testLoweringTakesMoreThanEditing() {
        let tags = ["public", "internal", "secret"].map { ConfidentialityTag(id: $0, name: $0) }
        XCTAssertTrue(tags.mayChange(from: nil, to: "public", with: ["EDIT"]))
        XCTAssertTrue(tags.mayChange(from: "internal", to: "secret", with: ["EDIT"]))
        XCTAssertFalse(tags.mayChange(from: "internal", to: "public", with: ["EDIT"]))
        XCTAssertFalse(tags.mayChange(from: "public", to: nil, with: ["EDIT"]))
        XCTAssertTrue(tags.mayChange(from: "secret", to: nil, with: ["EDIT", "MANAGE"]))
        XCTAssertFalse(tags.mayChange(from: nil, to: "public", with: ["VIEW"]))
    }
}

/// Runs against a live engine; see `LiveConfig`.
final class LabelLiveTests: XCTestCase {
    func testColorsTagsAndRecentFiles() async throws {
        let live = try await LiveSession.signIn(try LiveConfig.load())
        let drives = DriveService(apollo: live.apollo)
        let root = try await drives.driveRoots()[0]
        let id = try await drives.createFolder(parentId: root.id, name: "Labels \(UUID().uuidString.prefix(6))")
        let inner = try await drives.createFolder(parentId: id, name: "inner")

        try await drives.setColor(.teal, ofFolder: id)
        var folder = try await drives.entry(id: id)
        XCTAssertEqual(folder.color, .teal)
        try await drives.setColor(nil, ofFolder: id)
        folder = try await drives.entry(id: id)
        XCTAssertNil(folder.color)

        let tags = try await drives.confidentialityTags()
        guard let tag = tags.last else { throw XCTSkip("this organization has no tags") }
        try await drives.setConfidentiality(tag.id, of: id)
        let inside = try await drives.entry(id: inner)
        XCTAssertEqual(inside.confidentiality, tag)
        XCTAssertNil(inside.ownTagId)
        try await drives.setConfidentiality(nil, of: id)
        folder = try await drives.entry(id: id)
        XCTAssertNil(folder.ownTagId)

        let files = try await drives.entries(in: .folder(id: root.id)).entries.filter { !$0.isFolder }
        guard let file = files.first else { throw XCTSkip("no file to open") }
        await drives.noteOpened(fileId: file.id)
        let recent = try await drives.entries(in: .recent).entries.first
        XCTAssertEqual(recent?.id, file.id)
        XCTAssertNotNil(recent?.activity)
        _ = try await drives.recentlyShared(count: 5)
    }
}
