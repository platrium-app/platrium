import CoreGraphics
import Foundation
import ImageIO

/// Loads the small pictures of an account's files. Those of a version never change, so they are
/// kept in Caches, which the system may empty.
public final class Thumbnails: @unchecked Sendable {
    public static let directory = URL.cachesDirectory.appending(path: "Thumbnails")

    private let endpoint: String
    private let directory: URL
    private let token: @Sendable () throws -> String?
    private let session: URLSession
    /// What lists show right now, so that scrolling back doesn't flicker.
    private let memory = NSCache<NSString, CGImage>()

    public convenience init(server: Server, account: Account, vault: any TokenVault) {
        self.init(server: server, token: { try vault.token(for: account.id) })
    }

    init(
        server: Server, directory: URL = Thumbnails.directory, session: URLSession = URLSession(configuration: .ephemeral),
        token: @escaping @Sendable () throws -> String?
    ) {
        endpoint = server.restBaseURL + "/files/thumbnail"
        self.directory = directory
        self.session = session
        self.token = token
        memory.totalCostLimit = 64 << 20
    }

    /// The picture, if it was shown before.
    public func shown(for entry: DriveEntry) -> CGImage? {
        entry.thumbnailVersion.flatMap { memory.object(forKey: $0 as NSString) }
    }

    public func image(for entry: DriveEntry) async throws -> CGImage? {
        guard let version = entry.thumbnailVersion, !version.contains("/") else { return nil }
        if let image = shown(for: entry) { return image }
        let file = directory.appending(path: version)
        if let image = (try? Data(contentsOf: file)).flatMap(Self.decode) { return remember(image, version) }
        guard let data = try await data(fileId: entry.id, versionId: version), let image = Self.decode(data) else { return nil }
        try? FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        try? data.write(to: file, options: .atomic)
        return remember(image, version)
    }

    /// The JPEG as the server has it, or nil if the file has none. Without a version, it is that of the current one.
    public func data(fileId: String, versionId: String? = nil) async throws -> Data? {
        guard var url = URLComponents(string: endpoint) else { throw ClientError.invalidServerURL }
        url.queryItems = [URLQueryItem(name: "file_id", value: fileId)] + (versionId.map { [URLQueryItem(name: "version_id", value: $0)] } ?? [])
        guard let url = url.url else { throw ClientError.invalidServerURL }
        guard let token = try token() else { throw ClientError.noToken }
        var request = URLRequest(url: url, timeoutInterval: 30)
        request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        let (data, response) = try await session.data(for: request)
        switch (response as? HTTPURLResponse)?.statusCode {
        case 200: return data
        case 403, 404: return nil
        default: throw URLError(.badServerResponse)
        }
    }

    private func remember(_ image: CGImage, _ version: String) -> CGImage {
        memory.setObject(image, forKey: version as NSString, cost: image.bytesPerRow * image.height)
        return image
    }

    /// Decodes it right here, and not on the main thread when it is drawn.
    private static func decode(_ data: Data) -> CGImage? {
        CGImageSourceCreateWithData(data as CFData, nil).flatMap {
            CGImageSourceCreateImageAtIndex($0, 0, [kCGImageSourceShouldCacheImmediately: true] as CFDictionary)
        }
    }
}
