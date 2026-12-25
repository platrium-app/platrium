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
            case .search:
                SearchView(isFocused: true)
            case .searchFrom(let origin):
                SearchView(origin: origin, isFocused: true)
            case .myDrive(let id):
                FolderDetailView(source: .folder(id: id))
            case .sharedDrivesOverview:
                SharedDrivesView()
            case .sharedDrive(let id):
                FolderDetailView(source: .folder(id: id))
            case .sharedWithMe:
                FolderDetailView(source: .sharedWithMe)
            case .recent:
                FolderDetailView(source: .recent)
            case .trash:
                TrashView()
            case .settings:
                SettingsView()
            case .devices:
                SignedInClientsView(kind: .device)
            case .appTokens:
                SignedInClientsView(kind: .app)
            case .syncStatus:
                SyncStatusView()
            case .folder(let folder):
                FolderDetailView(source: .folder(id: folder.id), known: folder)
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
