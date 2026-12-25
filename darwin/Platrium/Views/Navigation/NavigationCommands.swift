import SwiftUI

/// The Go menu, and Settings in the app's own menu. They act on the front window, and are
/// disabled when there is none or nobody is signed in.
struct NavigationCommands: Commands {
    @FocusedValue(Navigator.self) private var navigator
    @FocusedValue(DrivesViewModel.self) private var drives

    var body: some Commands {
        CommandGroup(replacing: .appSettings) {
            Button("Settings…", systemImage: Place.settings.systemImage) { navigator?.go(to: .settings) }
                .keyboardShortcut(",")
                .disabled(navigator == nil)
        }
        CommandMenu("Go") {
            Group {
                items([.home])
                Button(Place.search.title, systemImage: Place.search.systemImage) { navigator?.go(to: .search) }
                    .keyboardShortcut("k")
                Divider()
                items(drives?.privatePlaces ?? [])
                Divider()
                items([.sharedDrives] + (drives?.sharedPlaces ?? []))
                Divider()
                items(Place.locations)
            }
            .disabled(navigator == nil)
        }
    }

    private func items(_ places: [Place]) -> some View {
        ForEach(places) { place in
            Button { navigator?.go(to: place.selection) } label: { place.label }
        }
    }
}
