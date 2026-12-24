import Foundation

/// Something on this device that the server can reach with a push notification.
public struct PushTarget: Sendable, Equatable {
    public enum Purpose: String, Sendable {
        case app = "APP"
        /// What shows the files in Finder and Files. The system wakes it by itself.
        case fileProvider = "FILE_PROVIDER"
    }

    public let purpose: Purpose
    public let token: String

    public init(_ purpose: Purpose, token: Data) {
        self.purpose = purpose
        self.token = token.map { String(format: "%02x", $0) }.joined()
    }

    /// Whether this build may register for push notifications. That needs a paid Apple
    /// developer account, so it is chosen with the build setting PLATRIUM_PUSH.
    public static var isAvailable: Bool {
        (Bundle.main.object(forInfoDictionaryKey: "PlatriumPush") as? String)?.isEmpty == false
    }

    /// Has the server send the account's push notifications here from now on.
    public func register(for account: Account, on server: Server, vault: any TokenVault) async throws {
        guard let credential = try vault.token(for: account.id) else { throw ClientError.noToken }
        let request = try request(for: account, on: server, credential: credential)
        let (_, response) = try await URLSession.shared.data(for: request)
        guard (response as? HTTPURLResponse)?.statusCode == 204 else { throw URLError(.badServerResponse) }
    }

    func request(for account: Account, on server: Server, credential: String) throws -> URLRequest {
        guard let url = URL(string: server.restBaseURL + "/auth/device/push") else { throw ClientError.invalidServerURL }
        var body = ["transport": "APNS", "purpose": purpose.rawValue, "token": token]
        // The domain of an account has its id.
        if purpose == .fileProvider { body["domain"] = account.id }
        var request = URLRequest(url: url, timeoutInterval: 30)
        request.httpMethod = "PUT"
        request.setValue("Bearer \(credential)", forHTTPHeaderField: "Authorization")
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.httpBody = try JSONEncoder().encode(body)
        return request
    }
}
