import PlatriumCore
import PlatriumGraphQL
import SwiftUI

/// Every shared drive the user can open, and the way to make a new one.
struct SharedDrivesView: View {
    @Environment(DrivesViewModel.self) private var drives

    var body: some View {
        Group {
            if drives.isLoading {
                ProgressView("Loading…")
            } else if let error = drives.errorMessage {
                ContentUnavailableView(
                    "Couldn't Load Shared Drives", systemImage: "exclamationmark.triangle", description: Text(error)
                )
            } else if drives.sharedDrives.isEmpty {
                ContentUnavailableView {
                    Label("No Shared Drives", systemImage: "externaldrive.badge.person.crop")
                } description: {
                    Text("A shared drive belongs to your organization, not to one person.")
                } actions: {
                    if drives.canCreateSharedDrive {
                        Button("New Shared Drive") { drives.isCreatingSharedDrive = true }
                    }
                }
            } else {
                List(drives.sharedDrives, id: \.id) { drive in
                    NavigationLink(value: SidebarSelection.sharedDrive(id: drive.id)) {
                        Label(drive.name, systemImage: "externaldrive")
                    }
                }
            }
        }
        .navigationTitle("Shared Drives")
        .toolbar {
            if drives.canCreateSharedDrive {
                AddToolbarItem(actions: [
                    AddAction(title: "New Shared Drive", systemImage: "externaldrive.badge.plus", shortcut: AddToolbarItem.newShortcut) {
                        drives.isCreatingSharedDrive = true
                    },
                ])
            }
        }
    }
}
