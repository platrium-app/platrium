import PlatriumCore
import PlatriumSDK
import SwiftUI

struct DetailView: View {
    let selection: SidebarSelection

    var body: some View {
        VStack(spacing: 16) {
            switch selection {
            case .home:
                HomeView()
            case .myDrive(let id):
                FolderDetailView(source: .folder(id: id))
            case .sharedDrivesOverview:
                SharedDrivesView()
            case .sharedDrive(let id):
                FolderDetailView(source: .folder(id: id))
            case .sharedWithMe:
                FolderDetailView(source: .sharedWithMe)
            case .trash:
                ContentUnavailableView(
                    "Trash Isn't Available Yet", systemImage: "trash",
                    description: Text("Deleting files is not supported yet.")
                )
            case .settings:
                SettingsView()
            case .devices:
                SignedInClientsView(kind: .device)
            case .appTokens:
                SignedInClientsView(kind: .app)
            case .folder(let id):
                FolderDetailView(source: .folder(id: id))
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

#Preview {
    DetailView(selection: .home)
        .environment(AccountStore())
        .environment(DrivesViewModel())
}
