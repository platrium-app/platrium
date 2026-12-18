import Foundation
#if canImport(UIKit)
import UIKit
#endif

/// What the server shows for this installation under Devices & Apps.
public struct DeviceDescriptor: Sendable, Equatable {
    /// `IOS`, `MACOS`, ... (the engine stores it as given).
    public var platform: String
    /// The device's own name, e.g. "Atheesh's MacBook Pro".
    public var name: String
    public var appVersion: String

    public init(platform: String, name: String, appVersion: String) {
        self.platform = platform
        self.name = name
        self.appVersion = appVersion
    }

    public static var current: DeviceDescriptor {
        let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? ""
        #if os(iOS)
        // The name the user gave the device needs the entitlement
        // com.apple.developer.device-information.user-assigned-device-name,
        // which Apple grants on request. Without it iOS answers "iPhone" or "iPad".
        let device = UIDevice.current.name
        let platform = "IOS"
        #else
        let device = Host.current().localizedName ?? "Mac"
        let platform = "MACOS"
        #endif
        return DeviceDescriptor(platform: platform, name: device, appVersion: version)
    }
}
