import Apollo
import Combine
import FileProvider
import Foundation
import Observation
import OSLog
import PlatriumCore
import PlatriumSDK

/// The app's view of servers and signed-in accounts. State lives in the SQLite
/// file shared with the File Provider extension; tokens live in the Keychain.
@Observable
final class AccountStore {
    private(set) var servers: [Server] = []
    private(set) var accounts: [Account] = []
    private(set) var activeServer: Server?
    private(set) var activeAccount: Account?

    /// Clients for the active account. Nil until someone is signed in.
    private(set) var apollo: ApolloClient?
    private(set) var sdk: PlatriumClient?
    private(set) var thumbnails: Thumbnails?

    /// Set when the shared store could not be opened. The app cannot work without it.
    private(set) var storageError: String?

    var isShowingAccountSwitcher = false

    let transfers = TransferStore()
    let localFiles = LocalFiles()

    /// What an upload or download needs to run for the active account.
    var transferContext: TransferContext? {
        guard let activeAccount, let sdk else { return nil }
        return TransferContext(accountId: activeAccount.id, client: sdk)
    }

    private let repository: AccountRepository
    private let vault: any TokenVault
    private let signInService: SignInService
    private var clientsKey: String?
    /// What changes on the server, for the pages of the active account.
    let changes = PassthroughSubject<DriveChanges, Never>()
    /// Follows the server of every signed-in account.
    private var live: [String: (key: String, updates: LiveUpdates, run: Task<Void, Never>)] = [:]
    private var checkedLiveAt = Date.distantPast
    private let logger = Logger(subsystem: "org.platrium.Platrium", category: "AccountStore")

    init() {
        let vault = KeychainTokenVault()
        let database: AppDatabase
        do {
            database = try AppDatabase.openShared()
        } catch {
            storageError = error.localizedDescription
            // Keep the app launchable; it shows the error instead of the content.
            database = try! AppDatabase.inMemory()
        }
        let repository = AccountRepository(database: database)
        self.vault = vault
        self.repository = repository
        self.signInService = SignInService(repository: repository, vault: vault)
        transfers.onUpload = { [weak self] in self?.filesChanged(accountId: $0) }
        reload()
    }

    // MARK: Lifecycle

    /// Called once at launch.
    func start() async {
        Task.detached {
            PreviewCache().prune(olderThan: 7 * 24 * 60 * 60)
            PreviewCache(directory: Thumbnails.directory).prune(olderThan: 30 * 24 * 60 * 60)
        }
        await FileProviderDomainManager.reconcile(accounts: accounts, servers: servers)
    }

    // MARK: Live updates

    /// Looks for what changed right now. The connection ends while the device sleeps, or the
    /// app is in the background.
    func lookForChanges() {
        // The Mac calls this for every switch between windows.
        guard Date().timeIntervalSince(checkedLiveAt) > 10 else { return }
        for account in Array(live.keys) { stopFollowing(account) }
        followAccounts()
    }

    private func followAccounts() {
        checkedLiveAt = Date()
        let active = accounts.filter { $0.status == .active }
        PushNotifications.shared.follow(active.compactMap { account in
            servers.first { $0.id == account.serverId }.map { (account, $0) }
        })
        for id in live.keys where !active.contains(where: { $0.id == id && $0.tokenId == live[id]?.key }) {
            stopFollowing(id)
            live[id] = nil
        }
        for account in active where live[account.id]?.run.isCancelled != false {
            guard let server = servers.first(where: { $0.id == account.serverId }) else { continue }
            let id = account.id
            // Kept while the app runs: it knows how far it read.
            let updates = live[id]?.updates ?? LiveUpdates(server: server, account: account, vault: vault) { [weak self] in
                Task { @MainActor in self?.markNeedsReauth(id) }
            }
            live[id] = (account.tokenId, updates, Task { [weak self] in
                await updates.run(
                    onReached: { await FileProviderDomainManager.signalChanges(for: [account]) },
                    onChange: { changes in
                        await self?.tell(changes, in: id)
                        await FileProviderDomainManager.signalChanges(for: [account])
                    }
                )
            })
        }
    }

    private func stopFollowing(_ accountId: String) { live[accountId]?.run.cancel() }

    @MainActor
    private func tell(_ changes: DriveChanges, in accountId: String) {
        if accountId == activeAccount?.id { self.changes.send(changes) }
    }

    /// Call after changing files, so Finder and Files show it right away.
    func filesChanged() {
        if let activeAccount { filesChanged(accountId: activeAccount.id) }
    }

    /// What Finder and Files couldn't upload to a full drive may fit now.
    func storageFreed() {
        guard let id = activeAccount?.id else { return }
        Task { try? await FileProviderDomainManager.manager(forAccount: id)?.signalErrorResolved(NSFileProviderError(.insufficientQuota)) }
    }

    private func filesChanged(accountId: String) {
        let changed = accounts.filter { $0.id == accountId }
        Task { await FileProviderDomainManager.signalChanges(for: changed) }
    }

    /// Re-reads the shared store. Also called when the app returns to the
    /// foreground, because the File Provider extension may have marked an
    /// account as signed out.
    func reload() {
        do {
            servers = try repository.servers()
            accounts = try repository.accounts()
            let selection = try repository.selection()
            activeServer = selection.server
            activeAccount = selection.account
        } catch {
            logger.error("Could not read accounts: \(error.localizedDescription, privacy: .public)")
        }
        rebuildClients()
        localFiles.follow(accountId: activeAccount?.id)
        followAccounts()
    }

    func accounts(for server: Server) -> [Account] {
        accounts.filter { $0.serverId == server.id }
    }

    /// What to call a server: the organizations of the accounts on it, or its address until they are known.
    func title(of server: Server) -> String {
        let names = Set(accounts(for: server).compactMap(\.organization))
        return names.isEmpty ? server.name : names.sorted().formatted(.list(type: .and))
    }

    // MARK: Servers and accounts

    /// Checks that the address is a Platrium server, then remembers it and makes it the active server.
    func addServer(address: String) async throws -> (server: Server, details: ServerDetails) {
        let normalized = try ServerURL.normalize(address)
        let details = try await ServerProbe.fetch(serverURL: normalized)
        let server = try repository.addServer(url: normalized)
        try repository.setActive(serverId: server.id)
        reload()
        return (server, details)
    }

    func selectAccount(_ account: Account) {
        try? repository.setActive(accountId: account.id)
        reload()
    }

    /// Signs a user in on `server` through the browser, registering this
    /// installation as a device, and makes that account active.
    func signIn(to server: Server, authenticate: @escaping BrowserAuthenticator) async throws {
        let result = try await signInService.signIn(to: server, authenticate: authenticate)
        try repository.setActive(accountId: result.account.id)
        reload()
        clientsKey = nil
        rebuildClients() // the token changed, and the SDK client has it baked in

        await FileProviderDomainManager.ensureDomain(for: result.account, server: server, multipleServers: servers.count > 1)
        if !result.isNewAccount {
            await FileProviderDomainManager.signalSignedBackIn(result.account)
        }
    }

    /// Signs an account out and forgets it on this device. Being offline doesn't
    /// stop that: ending the credential on the server is best effort.
    func removeAccount(_ account: Account) async throws {
        let server = servers.first { $0.id == account.serverId }
        let token = try? vault.token(for: account.id)

        try repository.removeAccount(id: account.id)
        try? vault.deleteToken(for: account.id)
        reload()
        SavedLists(accountId: account.id).delete()
        // They don't say whose files they hold, and they are only caches.
        Task.detached {
            PreviewCache().prune(olderThan: 0)
            PreviewCache(directory: Thumbnails.directory).prune(olderThan: 0)
        }

        await FileProviderDomainManager.removeDomain(for: account)
        if let server, let token {
            do {
                try await ClientFactory.revoke(token: token, on: server)
            } catch {
                logger.error("Could not end the session on the server: \(error.localizedDescription, privacy: .public)")
            }
        }
    }

    /// Keeps the names of the active account's user and organization, to show them before the server answers.
    func setNames(displayName: String, organization: String) {
        guard let activeAccount, activeAccount.displayName != displayName || activeAccount.organization != organization else { return }
        try? repository.setNames(displayName: displayName, organization: organization, forAccount: activeAccount.id)
        reload()
    }

    /// The server (or the vault) said this account's token no longer works.
    func markNeedsReauth(_ accountId: String) {
        guard accounts.first(where: { $0.id == accountId })?.status == .active else { return }
        try? repository.setStatus(.needsReauth, forAccount: accountId)
        reload()
    }

    // MARK: Clients

    private func rebuildClients() {
        guard let server = activeServer, let account = activeAccount, account.status == .active else {
            apollo = nil
            sdk = nil
            thumbnails = nil
            clientsKey = nil
            return
        }
        let key = account.id + "|" + account.tokenId
        guard key != clientsKey else { return }

        do {
            apollo = try ClientFactory.makeApollo(
                server: server, account: account, vault: vault, savedLists: SavedLists(accountId: account.id)
            ) { [weak self] id in
                Task { @MainActor in self?.markNeedsReauth(id) }
            }
            sdk = try ClientFactory.makeSDK(server: server, account: account, vault: vault)
            thumbnails = Thumbnails(server: server, account: account, vault: vault)
            clientsKey = key
        } catch ClientError.noToken {
            markNeedsReauth(account.id)
        } catch {
            logger.error("Could not create clients: \(error.localizedDescription, privacy: .public)")
            apollo = nil
            sdk = nil
        }
    }
}
