import Apollo
import ApolloWebSocket
import Foundation
import PlatriumGraphQL

/// What changed on the server.
public enum DriveChanges: Sendable {
    /// Empty if only how full a drive is did.
    case items([SyncChange])
    /// Anything may have: a drive or shared item came or went, or the feed can't tell.
    case anything

    /// Whether a folder looks different now: its items, itself or the folders above it.
    public func show(in folderId: String, above: [String] = [], items shown: [String] = []) -> Bool {
        guard case .items(let changes) = self else { return true }
        let ids = Set(shown + above + [folderId])
        return changes.contains { ids.contains($0.id) || $0.entry?.parentId == folderId }
    }

    /// Whether one of these items changed.
    public func touch(_ ids: [String]) -> Bool {
        guard case .items(let changes) = self else { return true }
        return changes.contains { ids.contains($0.id) }
    }
}

/// Where live updates come from. A protocol, so that tests can play the server.
protocol LiveServer: Sendable {
    /// The drives and the items shared with the user, with their tokens.
    func roots() async throws -> [SyncRoot]
    func changes(in rootId: String, since token: String) async throws -> SyncPage
    /// Says which of these changed. Starts with all of them.
    func rootsChanged(_ rootIds: [String]) async throws -> AsyncThrowingStream<[String], any Error>
}

/// Notices what changes on the server while the app is open.
///
/// The server only says which drives and shared items changed. What did is read from the
/// change feed, with the token of the last time. After every connect the server names all
/// of them, so nothing that happened without a connection is missed.
public actor LiveUpdates {
    /// What the server follows for one connection at most.
    private static let maxRoots = 1000

    private let server: any LiveServer
    private let retry: Duration
    /// How far each root was read.
    private var tokens: [String: String]?

    init(server: any LiveServer, retry: Duration = .seconds(30)) {
        self.server = server
        self.retry = retry
    }

    public init(server: Server, account: Account, vault: any TokenVault, onUnauthorized: @escaping @Sendable () -> Void) {
        self.init(server: RemoteLiveServer(server: server, account: account, vault: vault, onUnauthorized: onUnauthorized))
    }

    /// Follows the server until the task is cancelled or the account is signed out. Cancel
    /// and run it again to look right now, as after the device slept.
    ///
    /// `onReached` is called whenever the server answers after it may not have.
    public func run(
        onReached: @Sendable () async -> Void, onChange: @Sendable (DriveChanges) async -> Void
    ) async {
        while !Task.isCancelled {
            do {
                let roots = try await server.roots()
                await onReached()
                try await compare(with: roots, onChange)
                let ids = Array(roots.map(\.entry.id).prefix(Self.maxRoots))
                if !ids.isEmpty {
                    for try await changed in try await server.rootsChanged(ids) {
                        guard try await read(changed, onChange) else { break }
                    }
                }
            } catch let error as SharingError where error.code == "UNAUTHENTICATED" {
                return
            } catch ClientError.noToken {
                return
            } catch {
                // Tried again below.
            }
            try? await Task.sleep(for: missing ? min(retry, .seconds(1)) : retry)
        }
    }

    /// Set when a root is gone, so that all of them are read again soon.
    private var missing = false

    /// Finds what happened since the last time, also to the list of roots itself.
    private func compare(with roots: [SyncRoot], _ onChange: @Sendable (DriveChanges) async -> Void) async throws {
        guard let before = tokens else {
            tokens = Dictionary(uniqueKeysWithValues: roots.map { ($0.entry.id, $0.token) })
            return
        }
        // A root that is known keeps its token until what changed since was read.
        tokens = Dictionary(uniqueKeysWithValues: roots.map { ($0.entry.id, before[$0.entry.id] ?? $0.token) })
        let isOther = missing || Set(before.keys) != Set(tokens!.keys)
        missing = false
        if isOther { await onChange(.anything) }
        _ = try await read(roots.filter { tokens![$0.entry.id] != $0.token }.map(\.entry.id), onChange)
    }

    /// Returns false if a root is gone, or can't be read from its token.
    private func read(_ rootIds: [String], _ onChange: @Sendable (DriveChanges) async -> Void) async throws -> Bool {
        var isTold = rootIds.isEmpty
        for id in rootIds {
            guard var token = tokens?[id] else { continue }
            var changes: [SyncChange] = []
            do {
                var more = true
                while more {
                    let page = try await server.changes(in: id, since: token)
                    changes += page.changes
                    token = page.next
                    more = page.more
                }
            } catch where error is SyncTokenExpired || (error as? SharingError)?.isDenied == true {
                // Told once the roots were read again, or what happens until then would be missed.
                tokens?[id] = nil
                missing = true
                return false
            }
            // Only now, so that nothing is lost if a page can't be read.
            tokens?[id] = token
            if !changes.isEmpty {
                await onChange(.items(changes))
                isTold = true
            }
        }
        // The feed doesn't say that a drive has more room again.
        if !isTold { await onChange(.items([])) }
        return true
    }
}

private struct RemoteLiveServer: LiveServer {
    let server: Server
    let account: Account
    let vault: any TokenVault
    let onUnauthorized: @Sendable () -> Void
    let feed: ChangeFeed

    init(server: Server, account: Account, vault: any TokenVault, onUnauthorized: @escaping @Sendable () -> Void) {
        self.server = server
        self.account = account
        self.vault = vault
        self.onUnauthorized = onUnauthorized
        feed = ChangeFeed(server: server, token: {
            guard let token = try vault.token(for: account.id) else {
                onUnauthorized()
                throw ClientError.noToken
            }
            return token
        }, onUnauthorized: onUnauthorized)
    }

    func roots() async throws -> [SyncRoot] { try await feed.roots() }
    func changes(in rootId: String, since token: String) async throws -> SyncPage { try await feed.changes(in: rootId, since: token) }

    func rootsChanged(_ rootIds: [String]) async throws -> AsyncThrowingStream<[String], any Error> {
        guard let url = server.liveURL else { throw ClientError.invalidServerURL }
        guard let token = try vault.token(for: account.id) else { throw ClientError.noToken }
        let store = ApolloStore(cache: NoCache())
        let client = ApolloClient(networkTransport: WebSocketTransport(
            urlSession: URLSession(configuration: .ephemeral), store: store, endpointURL: url,
            // The ping notices a connection that died without a word.
            configuration: .init(connectingPayload: ["Authorization": "Bearer \(token)"], pingInterval: 30)
        ), store: store)
        let answers = try client.subscribe(subscription: PlatriumGraphQL.RootsChangedSubscription(rootIds: rootIds), cachePolicy: .networkOnly)
        return AsyncThrowingStream { continuation in
            let reading = Task {
                do {
                    for try await answer in answers {
                        if let ids = answer.data?.rootsChanged { continuation.yield(ids) }
                    }
                    continuation.finish()
                } catch {
                    continuation.finish(throwing: error)
                }
                _ = client // the connection lives as long as this
            }
            continuation.onTermination = { _ in reading.cancel() }
        }
    }
}
