import Apollo
import FileProvider
import PlatriumCore

/// Everything one File Provider domain needs to talk to its server: which
/// account it belongs to (the domain identifier is the account id), a GraphQL
/// client, the sync engine, and a way to build transfer clients. The token is read from the
/// shared Keychain on use, so signing in again in the app takes effect without
/// restarting the extension.
final class DomainSession: @unchecked Sendable {
    let account: Account
    let server: Server
    let drives: DriveService
    let sync: SyncEngine

    private let vault: any TokenVault

    private init(account: Account, server: Server, drives: DriveService, sync: SyncEngine, vault: any TokenVault) {
        self.account = account
        self.server = server
        self.drives = drives
        self.sync = sync
        self.vault = vault
    }

    /// Looks the domain's account up in the store shared with the app. Throws
    /// `notAuthenticated` when the domain has no account, which makes the system
    /// show it as signed out instead of retrying forever.
    static func open(domainIdentifier: String) throws -> DomainSession {
        let repository = AccountRepository(database: try AppDatabase.openShared())
        guard let account = try repository.account(forDomain: domainIdentifier),
              let server = try repository.server(id: account.serverId)
        else { throw NSFileProviderError(.notAuthenticated) }

        let vault = KeychainTokenVault()
        let onUnauthorized: @Sendable () -> Void = {
            // The app picks this up when it returns to the foreground.
            try? repository.setStatus(.needsReauth, forAccount: account.id)
        }
        let apollo = try ClientFactory.makeApollo(server: server, account: account, vault: vault) { _ in onUnauthorized() }
        let drives = DriveService(apollo: apollo)
        let feed = ChangeFeed(server: server, token: {
            guard let token = try vault.token(for: account.id) else {
                onUnauthorized()
                throw ClientError.noToken
            }
            return token
        }, onUnauthorized: onUnauthorized)
        let remote = RemoteSyncServer(drives: drives, feed: feed) {
            FileTransfers(client: try ClientFactory.makeSDK(server: server, account: account, vault: vault))
        }
        let sync = SyncEngine(
            remote: remote, store: try SyncStore(directory: AppDatabase.syncDirectory(forAccount: account.id)), syncsTrash: syncsTrash
        )
        return DomainSession(account: account, server: server, drives: drives, sync: sync, vault: vault)
    }

    /// Files shows the trash of an app like ours since iOS 18.
    static var syncsTrash: Bool {
        if #available(iOS 18, macOS 13, *) { true } else { false }
    }

    /// Has the server's push notifications for this account sent there.
    func register(_ target: PushTarget) async throws {
        try await target.register(for: account, on: server, vault: vault)
    }

    var thumbnails: Thumbnails { Thumbnails(server: server, account: account, vault: vault) }

    /// Moves file contents with the account's current token.
    func transfers() throws -> FileTransfers {
        FileTransfers(client: try ClientFactory.makeSDK(server: server, account: account, vault: vault))
    }
}
