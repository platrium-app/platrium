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

/// Says that the storage is still taking in a file that was just uploaded, in place of what is usually there.
struct ProcessingText<Usual: View>: View {
    let entry: DriveEntry
    @ViewBuilder let usual: Usual

    var body: some View {
        if entry.isProcessing {
            HStack(spacing: 5) {
                ProgressView()
                    .controlSize(.mini)
                    // Smaller than any that the system has, so that the line stays as high as the others.
                    .scaleEffect(0.8)
                    .frame(width: 12, height: 12)
                Text("Processing")
            }
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("Processing")
            .help("It was just uploaded. It can be opened in a moment.")
        } else {
            usual
        }
    }
}

/// A file or folder in a list with room for two lines.
struct EntryRow<Subtitle: View>: View {
    let entry: DriveEntry
    /// What was searched for. Where it is in the name is marked.
    var match = ""
    @ViewBuilder let subtitle: Subtitle

    private var name: AttributedString {
        var name = AttributedString(entry.name)
        for found in NameMatch.ranges(of: match, in: entry.name) {
            guard let range = Range(found, in: name) else { continue }
            name[range].foregroundColor = .accentColor
            name[range].inlinePresentationIntent = .stronglyEmphasized
        }
        return name
    }

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: entry.systemImage)
                .font(.title2)
                .foregroundStyle(entry.tint)
                .frame(width: 30)

            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(name)
                        .font(.body)
                        .lineLimit(1)
                    TagBadge(tag: entry.confidentiality)
                        // A long name gives way first.
                        .layoutPriority(1)
                }
                ProcessingText(entry: entry) { subtitle }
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
