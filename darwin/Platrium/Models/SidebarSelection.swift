import PlatriumCore
import SwiftUI

enum SidebarSelection: Hashable {
    case home
    case search
    case myDrive(id: String)
    case sharedDrivesOverview
    case sharedDrive(id: String)
    case sharedWithMe
    case recent
    case trash
    case settings
    case devices
    case appTokens
    case syncStatus
    /// With the folder as the list had it, so that its page is complete from the start.
    case folder(DriveEntry)
    /// A search that was started in a folder.
    case searchFrom(SearchOrigin)
}
