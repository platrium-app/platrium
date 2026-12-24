import PlatriumCore
import SwiftUI

/// How confidential something is. It takes no room without a tag.
struct TagBadge: View {
    let tag: ConfidentialityTag?

    var body: some View {
        if let tag {
            let color = tag.color?.color ?? .gray
            Text(tag.name)
                .font(.caption2.weight(.medium))
                .lineLimit(1)
                .padding(.horizontal, 6)
                .padding(.vertical, 2)
                // The color alone is too light to read on its own tint.
                .foregroundStyle(.primary.opacity(0.8))
                .background(color.opacity(0.25), in: Capsule())
                .accessibilityLabel("Confidentiality: \(tag.name)")
                .help(tag.details.isEmpty ? "Confidentiality" : tag.details)
        }
    }
}

/// A file or folder in a list with room for two lines.
struct EntryRow<Subtitle: View>: View {
    let entry: DriveEntry
    @ViewBuilder let subtitle: Subtitle

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: entry.systemImage)
                .font(.title2)
                .foregroundStyle(entry.tint)
                .frame(width: 30)

            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(entry.name)
                        .font(.body)
                        .lineLimit(1)
                    TagBadge(tag: entry.confidentiality)
                        // A long name gives way first.
                        .layoutPriority(1)
                }
                subtitle
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        }
    }
}

/// Gives folders a color, in a menu.
struct FolderColorMenu: View {
    let folders: [DriveEntry]
    let choose: (ItemColor?) -> Void

    var body: some View {
        Menu("Folder Color", systemImage: "paintpalette") {
            ForEach(ItemColor.allCases) { color in
                Toggle(isOn: isOn(color)) { Label { Text(color.name) } icon: { color.dot } }
            }
            Divider()
            Toggle("None", isOn: isOn(nil))
        }
    }

    private func isOn(_ color: ItemColor?) -> Binding<Bool> {
        Binding(get: { folders.allSatisfy { $0.color == color } }, set: { _ in choose(color) })
    }
}
