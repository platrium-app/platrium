import AuthenticationServices
import PlatriumCore
import SwiftUI

extension WebAuthenticationSession {
    /// Runs the sign-in page in an ephemeral browser session, so it never reuses
    /// Safari's cookies. That is what lets a second user sign in on the same server.
    var browserAuthenticator: BrowserAuthenticator {
        { url, scheme in
            let started = ContinuousClock.now
            do {
                return try await authenticate(
                    using: url,
                    callback: .customScheme(scheme),
                    preferredBrowserSession: .ephemeral,
                    additionalHeaderFields: [:]
                )
            } catch let error as ASWebAuthenticationSessionError where error.code == .canceledLogin {
                #if os(macOS)
                // The default browser runs this on the Mac, and one that refuses the address reports
                // the same as a user closing the window. Nobody closes it this fast.
                if url.scheme == "http", started.duration(to: .now) < .seconds(1) { throw SignInError.refusedByBrowser }
                #endif
                throw SignInError.cancelled
            }
        }
    }
}
