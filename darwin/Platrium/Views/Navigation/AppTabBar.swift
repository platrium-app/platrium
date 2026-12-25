import PlatriumCore
import SwiftUI

struct AppTabBar: View {
    @Environment(AccountStore.self) private var store
    @Environment(DrivesViewModel.self) private var drivesViewModel

    var body: some View {
        TabView {
            NavigationStack {
                HomeView()
                    .navigationDestination(for: SidebarSelection.self) { DetailView(selection: $0) }
            }
            .tabItem {
                Place.home.label
            }
            
            NavigationStack {
                List {
                    Section("Drives") {
                        DrivesMenuListView(viewModel: drivesViewModel)
                    }

                    Section("Locations") {
                        ForEach(Place.locations) { $0.link }
                    }
                }
                .navigationTitle("Browse")
                .toolbar {
                    TransfersToolbarItem()
                    ToolbarItem(placement: .primaryAction) {
                        Button {
                            store.isShowingAccountSwitcher = true
                        } label: {
                            Label(store.activeAccount?.email ?? "Accounts", systemImage: "person.crop.circle")
                        }
                    }
                }
                .navigationDestination(for: SidebarSelection.self) { sel in
                    DetailView(selection: sel)
                }
            }
            .tabItem {
                Label("Browse", systemImage: "folder")
            }

            NavigationStack {
                SearchView()
                    .navigationDestination(for: SidebarSelection.self) { DetailView(selection: $0) }
            }
            .tabItem {
                Place.search.label
            }

            NavigationStack {
                SettingsView()
                    .navigationDestination(for: SidebarSelection.self) { DetailView(selection: $0) }
            }
            .tabItem {
                Place.settings.label
            }
        }
    }
}

#Preview {
    AppTabBar()
        .environment(AccountStore())
        .environment(DrivesViewModel())
}
