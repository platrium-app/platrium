import os
import PlatriumCore
import PushKit

private let logger = Logger(subsystem: "org.platrium.FSExtension", category: "Push")

/// Keeps the server's push token for Finder and Files up to date. The app does so too, but
/// only when somebody opens it. When a push comes, the system asks the working set for
/// changes by itself.
final class PushRegistration: NSObject, PKPushRegistryDelegate {
    private let session: DomainSession
    private let registry = PKPushRegistry(queue: nil)

    /// Nil if this build can't have push notifications.
    init?(session: DomainSession) {
        guard PushTarget.isAvailable else { return nil }
        self.session = session
        super.init()
        registry.delegate = self
        registry.desiredPushTypes = [.fileProvider]
    }

    func pushRegistry(_ registry: PKPushRegistry, didUpdate credentials: PKPushCredentials, for type: PKPushType) {
        guard type == .fileProvider else { return }
        let target = PushTarget(.fileProvider, token: credentials.token)
        Task { [session] in
            do {
                try await session.register(target)
            } catch {
                logger.error("Could not register for push notifications: \(error.localizedDescription, privacy: .public)")
            }
        }
    }
}
