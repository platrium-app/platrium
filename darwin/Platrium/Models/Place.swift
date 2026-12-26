import PlatriumCore
import PlatriumGraphQL
import SwiftUI

/// Somewhere to go in the app. The sidebar, Home on the iPhone and the Go menu all show
/// these, so a place added here (or a new drive) appears in each of them.
struct Place: Identifiable {
    let selection: SidebarSelection
    let title: String
    let systemImage: String
    /// How full it is, for a drive.
    var storage: DriveStorage?

    var id: SidebarSelection { selection }
    var label: some View { Label(title, systemImage: systemImage) }
    var link: some View {
        NavigationLink(value: selection) {
            HStack {
                label
                Spacer()
                StorageRing(storage: storage)
            }
        }
    }

    static let home = Place(selection: .home, title: "Home", systemImage: "house")
    static let search = Place(selection: .search, title: "Search", systemImage: "magnifyingglass")
    static let sharedDrives = Place(
        selection: .sharedDrivesOverview, title: "Shared Drives", systemImage: "externaldrive.badge.person.crop"
    )
    static let settings = Place(selection: .settings, title: "Settings", systemImage: "gear")
    static let recent = Place(selection: .recent, title: "Recent", systemImage: "clock")
    static let sharedWithMe = Place(selection: .sharedWithMe, title: "Shared with me", systemImage: "person.2")
    /// Everything that isn't a drive.
    static let locations = [
        recent,
        sharedWithMe,
        Place(selection: .trash, title: "Trash", systemImage: "trash"),
    ]
}

extension DrivesViewModel {
    /// Everywhere a search can lead.
    var allPlaces: [Place] { privatePlaces + [.sharedDrives] + sharedPlaces + Place.locations + [.settings] }
    var privatePlaces: [Place] {
        privateDrives.map { Place(selection: .myDrive(id: $0.id), title: $0.name, systemImage: "externaldrive", storage: $0.storage) }
    }
    var sharedPlaces: [Place] {
        sharedDrives.map { Place(selection: .sharedDrive(id: $0.id), title: $0.name, systemImage: "externaldrive", storage: $0.storage) }
    }
}
