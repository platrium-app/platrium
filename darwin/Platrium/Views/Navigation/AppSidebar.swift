import PlatriumCore
import SwiftUI

struct AppSidebar: View {
    @Binding var selection: SidebarSelection?
    @Environment(DrivesViewModel.self) private var drivesViewModel

    var body: some View {
        List(selection: $selection) {
            Section {
                NavigationLink(value: SidebarSelection.home) {
                    Label("Home", systemImage: "house")
                }
            }

            Section("Drives") {
                DrivesMenuListView(
                    viewModel: drivesViewModel,
                    selection: $selection
                )
            }

            Section("Locations") {
                NavigationLink(value: SidebarSelection.sharedWithMe) {
                    Label("Shared with me", systemImage: "person.2")
                }

                NavigationLink(value: SidebarSelection.trash) {
                    Label("Trash", systemImage: "trash")
                }
            }

            Section {
                NavigationLink(value: SidebarSelection.settings) {
                    Label("Settings", systemImage: "gear")
                }
            }
        }
        .listStyle(.sidebar)
        .navigationTitle("Platrium")
    }
}

#Preview {
    NavigationSplitView {
        AppSidebar(selection: .constant(.home))
            .environment(AccountStore())
        .environment(DrivesViewModel())
    } detail: {
        Text("Detail View")
    }
}
