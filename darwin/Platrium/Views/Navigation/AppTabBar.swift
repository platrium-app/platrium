#if os(iOS)
import PlatriumCore
import SwiftUI

struct AppTabBar: View {
    var body: some View {
        TabView {
            NavigationStack {
                HomeView(isBesideSidebar: false)
                    .navigationDestination(for: SidebarSelection.self) { DetailView(selection: $0) }
            }
            .tabItem {
                Place.home.label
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
#endif
