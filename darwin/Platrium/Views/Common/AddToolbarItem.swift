import SwiftUI

/// The "+" at the top of a screen. What it adds depends on the screen: a folder
/// in a folder, a shared drive in the list of shared drives.
struct AddToolbarItem: ToolbarContent {
    let title: String
    let action: () -> Void

    var body: some ToolbarContent {
        ToolbarItem(placement: .primaryAction) {
            Button(action: action) {
                Label(title, systemImage: "plus")
            }
            .keyboardShortcut("n", modifiers: [.command, .shift])
            .help(title)
        }
    }
}
