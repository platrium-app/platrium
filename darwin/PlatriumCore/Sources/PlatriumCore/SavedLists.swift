import Apollo
import ApolloAPI
import ApolloSQLite
import Foundation

/// The lists of files and drives an account last saw, so that they show at once and
/// without a connection. Apollo keeps them in an SQLite file, one for each account.
public struct SavedLists: Sendable {
    private let directory: URL

    /// Among the caches: the system may clear them, and they are not backed up.
    public init(accountId: String, in caches: URL = .cachesDirectory) {
        directory = caches.appending(path: "Lists/\(accountId)", directoryHint: .isDirectory)
    }

    func open() -> any NormalizedCache {
        let make = {
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
            return try SQLiteNormalizedCache(fileURL: directory.appending(path: "lists.sqlite"))
        }
        if let cache = try? make() { return cache }
        delete() // it is broken
        return (try? make()) ?? NoCache()
    }

    /// Once the account signed out.
    public func delete() { try? FileManager.default.removeItem(at: directory) }
}

extension ApolloClient {
    /// Asks the server, and saves its answer.
    public func read<Query: GraphQLQuery>(_ query: Query) async throws -> Query.Data
    where Query.ResponseFormat == SingleResponseFormat {
        try SharingService.data(from: try await fetch(
            query: query, cachePolicy: .networkOnly, requestConfiguration: .init(writeResultsToCache: true)
        ))
    }

    /// What the server answered the last time.
    public func saved<Query: GraphQLQuery>(_ query: Query) async throws -> Query.Data {
        guard let data = try await fetch(query: query, cachePolicy: .cacheOnly)?.data else { throw NothingSaved() }
        return data
    }
}

struct NothingSaved: Error {}

/// For clients that never read an answer twice.
final class NoCache: NormalizedCache {
    func loadRecords(forKeys keys: Set<CacheKey>) async throws -> [CacheKey: Record] { [:] }
    func merge(records: RecordSet) async throws -> Set<CacheKey> { [] }
    func removeRecord(for key: CacheKey) async throws {}
    func removeRecords(matching pattern: CacheKey) async throws {}
    func clear() async throws {}
}
