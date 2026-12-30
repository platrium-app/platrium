import CoreGraphics
import ImageIO
import UniformTypeIdentifiers
import XCTest
@testable import PlatriumCore

final class ThumbnailTests: ScratchTestCase {
    private func thumbnails() -> Thumbnails {
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [FakeAnswers.self]
        return Thumbnails(
            server: Server(id: "s", name: "s", url: "https://files.example"), directory: scratch.appending(path: "cache"),
            session: URLSession(configuration: configuration), token: { "secret" }
        )
    }

    private func entry(hasThumbnail: Bool = true, version: String = "v1") -> DriveEntry {
        DriveEntry(id: "f 1", parentId: "p", name: "a.jpg", isFolder: false, versionId: version, hasThumbnail: hasThumbnail)
    }

    private func jpeg() throws -> Data {
        let context = try XCTUnwrap(CGContext(
            data: nil, width: 8, height: 4, bitsPerComponent: 8, bytesPerRow: 0, space: CGColorSpaceCreateDeviceRGB(),
            bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
        ))
        let data = NSMutableData()
        let target = try XCTUnwrap(CGImageDestinationCreateWithData(data, UTType.jpeg.identifier as CFString, 1, nil))
        CGImageDestinationAddImage(target, try XCTUnwrap(context.makeImage()), nil)
        XCTAssertTrue(CGImageDestinationFinalize(target))
        return data as Data
    }

    func testAsksOnceForAVersion() async throws {
        FakeAnswers.reset(status: 200, body: try jpeg())
        let first = try await thumbnails().image(for: entry())
        XCTAssertEqual(first?.width, 8)
        // Another run of the app has it from the disk.
        let again = thumbnails()
        XCTAssertNil(again.shown(for: entry()))
        let second = try await again.image(for: entry())
        XCTAssertEqual(second?.width, 8)
        XCTAssertNotNil(again.shown(for: entry()))
        XCTAssertEqual(FakeAnswers.requests.map { $0.url?.absoluteString }, ["https://files.example/api/files/thumbnail?file_id=f%201&version_id=v1"])
        XCTAssertEqual(FakeAnswers.requests.first?.value(forHTTPHeaderField: "Authorization"), "Bearer secret")

        _ = try await again.image(for: entry(version: "v2"))
        XCTAssertEqual(FakeAnswers.requests.count, 2)
    }

    func testFilesWithoutOne() async throws {
        FakeAnswers.reset(status: 404, body: Data())
        let none = try await thumbnails().image(for: entry(hasThumbnail: false))
        XCTAssertNil(none)
        XCTAssertTrue(FakeAnswers.requests.isEmpty)
        let gone = try await thumbnails().image(for: entry())
        XCTAssertNil(gone)
    }
}

private final class FakeAnswers: URLProtocol {
    nonisolated(unsafe) static var requests: [URLRequest] = []
    nonisolated(unsafe) static var answer = (status: 200, body: Data())

    static func reset(status: Int, body: Data) {
        requests = []
        answer = (status, body)
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func startLoading() {
        Self.requests.append(request)
        let response = HTTPURLResponse(url: request.url!, statusCode: Self.answer.status, httpVersion: nil, headerFields: nil)!
        client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: Self.answer.body)
        client?.urlProtocolDidFinishLoading(self)
    }
    override func stopLoading() {}
}
