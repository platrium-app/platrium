import PlatriumCore
import SwiftUI

extension ItemColor {
    var color: Color {
        switch self {
        case .red: .red
        case .orange: .orange
        case .yellow: .yellow
        case .green: .green
        case .teal: .teal
        case .blue: .blue
        case .purple: .purple
        case .pink: .pink
        case .gray: .gray
        }
    }

    /// A filled circle for a menu. Menus draw ordinary symbols in the color of their text.
    var dot: Image {
        #if os(macOS)
        let symbol = NSImage(systemSymbolName: "circle.fill", accessibilityDescription: nil)?
            .withSymbolConfiguration(.init(paletteColors: [NSColor(color)]))
        return Image(nsImage: symbol ?? NSImage())
        #else
        let symbol = UIImage(systemName: "circle.fill")?.withTintColor(UIColor(color), renderingMode: .alwaysOriginal)
        return Image(uiImage: symbol ?? UIImage())
        #endif
    }
}
