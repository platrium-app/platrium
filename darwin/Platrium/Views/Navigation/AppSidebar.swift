import PlatriumCore
import SwiftUI

struct AppSidebar: View {
    @Binding var selection: SidebarSelection?
    @Environment(DrivesViewModel.self) private var drivesViewModel

    var body: some View {
        List(selection: $selection) {
            Section {
                Place.home.link
                Place.search.link
            }

            Section("Drives") {
                DrivesMenuListView(viewModel: drivesViewModel)
            }

            Section("Locations") {
                ForEach(Place.locations) { $0.link }
            }

            Section {
                Place.settings.link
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
