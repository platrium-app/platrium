import SwiftUI

/// Something the "+" can add.
struct AddAction: Identifiable {
    let title: String
    let systemImage: String
    var shortcut: KeyboardShortcut?
    let action: () -> Void

    var id: String { title }

    var button: some View {
        Button(title, systemImage: systemImage, action: action).keyboardShortcut(shortcut)
    }
}

/// The "+" at the top of a screen. What it adds depends on the screen. With one thing to
/// add it does that right away, with several it is a menu.
struct AddToolbarItem: ToolbarContent {
    static let newShortcut = KeyboardShortcut("n", modifiers: [.command, .shift])
    let actions: [AddAction]

    var body: some ToolbarContent {
        ToolbarItem(placement: .primaryAction) {
            if actions.count == 1, let only = actions.first {
                Button(only.title, systemImage: "plus", action: only.action)
                    .keyboardShortcut(only.shortcut)
                    .help(only.title)
            } else if !actions.isEmpty {
                Menu {
                    ForEach(actions) { $0.button }
                } label: {
                    Label("Add", systemImage: "plus")
                }
                .menuIndicator(.hidden)
                .help("Add files and folders")
            }
        }
    }
}
