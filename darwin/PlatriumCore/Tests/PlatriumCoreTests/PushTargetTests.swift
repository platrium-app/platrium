import XCTest
@testable import PlatriumCore

final class PushTargetTests: XCTestCase {
    private let server = Server(name: "s", url: "https://files.example.com")
    private let account = Account(
        id: "account-1", serverId: "s", remoteTenantId: "t", remoteUserId: "u", email: "e", tokenId: "t", deviceId: "d"
    )

    private func body(_ target: PushTarget) throws -> [String: String] {
        let request = try target.request(for: account, on: server, credential: "secret")
        XCTAssertEqual(request.url?.absoluteString, "https://files.example.com/api/auth/device/push")
        XCTAssertEqual(request.httpMethod, "PUT")
        XCTAssertEqual(request.value(forHTTPHeaderField: "Authorization"), "Bearer secret")
        return try JSONDecoder().decode([String: String].self, from: XCTUnwrap(request.httpBody))
    }

    func testTheAppHasNoDomain() throws {
        XCTAssertEqual(
            try body(PushTarget(.app, token: Data([0x00, 0xAB, 0x0F]))),
            ["transport": "APNS", "purpose": "APP", "token": "00ab0f"]
        )
    }

    func testTheFileProviderSaysWhichDomain() throws {
        XCTAssertEqual(
            try body(PushTarget(.fileProvider, token: Data([0xFF]))),
            ["transport": "APNS", "purpose": "FILE_PROVIDER", "token": "ff", "domain": "account-1"]
        )
    }

    func testABuildWithoutTheSettingDoesNotRegister() {
        XCTAssertFalse(PushTarget.isAvailable)
    }
}
