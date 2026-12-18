import Apollo
import FileProvider
import PlatriumCore

/// Everything one File Provider domain needs to talk to its server: which
/// account it belongs to (the domain identifier is the account id), a GraphQL
/// client, the change tracker, and a way to build transfer clients. The token is read from the
/// shared Keychain on use, so signing in again in the app takes effect without
/// restarting the extension.
final class DomainSession: @unchecked Sendable {
    let account: Account
    let server: Server
    let drives: DriveService
    let tracker: ChangeTracker

    private let vault: any TokenVault

    private init(account: Account, server: Server, drives: DriveService, tracker: ChangeTracker, vault: any TokenVault) {
        self.account = account
        self.server = server
        self.drives = drives
        self.tracker = tracker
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
        let apollo = try ClientFactory.makeApollo(server: server, account: account, vault: vault) { accountId in
            // The app picks this up when it returns to the foreground.
            try? repository.setStatus(.needsReauth, forAccount: accountId)
        }
        let drives = DriveService(apollo: apollo)
        let tracker = ChangeTracker(file: try AppDatabase.syncStateFile(forAccount: account.id), source: .init(drives))
        return DomainSession(account: account, server: server, drives: drives, tracker: tracker, vault: vault)
    }

    /// Moves file contents with the account's current token.
    func transfers() throws -> FileTransfers {
        FileTransfers(client: try ClientFactory.makeSDK(server: server, account: account, vault: vault))
    }
}
