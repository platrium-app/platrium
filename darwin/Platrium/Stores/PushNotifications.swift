import OSLog
import PlatriumCore
import PushKit
import SwiftUI
import UserNotifications

/// Gets the tokens that push notifications need from Apple, and gives them to the servers
/// of the signed-in accounts. Without a connection to either, that is done at the next
/// launch.
final class PushNotifications: NSObject {
    static let shared = PushNotifications()

    private var targets: [PushTarget.Purpose: PushTarget] = [:]
    private var accounts: [(account: Account, server: Server)] = []
    /// Who has which token already, since the launch.
    private var registered: [String: PushTarget] = [:]
    private var registry: PKPushRegistry?
    private let vault = KeychainTokenVault()
    private let logger = Logger(subsystem: "org.platrium.Platrium", category: "PushNotifications")

    func start() {
        guard PushTarget.isAvailable else { return }
        let registry = PKPushRegistry(queue: .main)
        registry.delegate = self
        registry.desiredPushTypes = [.fileProvider]
        self.registry = registry

        let center = UNUserNotificationCenter.current()
        center.delegate = self
        // Provisional ones arrive quietly, so the user isn't asked before there is a reason.
        center.requestAuthorization(options: [.alert, .sound, .provisional]) { _, _ in }
        #if os(macOS)
        NSApplication.shared.registerForRemoteNotifications()
        #else
        UIApplication.shared.registerForRemoteNotifications()
        #endif
    }

    func follow(_ accounts: [(account: Account, server: Server)]) {
        self.accounts = accounts
        registerAll()
    }

    func received(_ target: PushTarget) {
        targets[target.purpose] = target
        registerAll()
    }

    func failed(_ error: any Error) {
        logger.error("Apple gave no push token: \(error.localizedDescription, privacy: .public)")
    }

    private func registerAll() {
        for (account, server) in accounts {
            for target in targets.values {
                // Somebody who signs in again is a new device to the server.
                let key = account.tokenId + target.purpose.rawValue
                guard registered[key] != target else { continue }
                registered[key] = target
                Task {
                    do {
                        try await target.register(for: account, on: server, vault: vault)
                    } catch {
                        registered[key] = nil
                        logger.error("Could not register for push notifications: \(error.localizedDescription, privacy: .public)")
                    }
                }
            }
        }
    }
}

extension PushNotifications: PKPushRegistryDelegate {
    func pushRegistry(_ registry: PKPushRegistry, didUpdate credentials: PKPushCredentials, for type: PKPushType) {
        if type == .fileProvider { received(PushTarget(.fileProvider, token: credentials.token)) }
    }
}

extension PushNotifications: UNUserNotificationCenterDelegate {
    /// Shown while the app is open too.
    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions { [.banner, .list, .sound] }
}

#if os(macOS)
final class AppDelegate: NSObject, NSApplicationDelegate {
    func applicationDidFinishLaunching(_ notification: Notification) { PushNotifications.shared.start() }

    func application(_ application: NSApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) {
        PushNotifications.shared.received(PushTarget(.app, token: token))
    }

    func application(_ application: NSApplication, didFailToRegisterForRemoteNotificationsWithError error: any Error) {
        PushNotifications.shared.failed(error)
    }
}
#else
final class AppDelegate: NSObject, UIApplicationDelegate {
    func application(
        _ application: UIApplication, didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]? = nil
    ) -> Bool {
        PushNotifications.shared.start()
        return true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) {
        PushNotifications.shared.received(PushTarget(.app, token: token))
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: any Error) {
        PushNotifications.shared.failed(error)
    }
}
#endif
