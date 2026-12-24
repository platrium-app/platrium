import SwiftUI

/// Says that a list is a saved one. Quiet and centered above the items, like the notes
/// between messages.
struct OfflineNotice: View {
    var body: some View {
        Text("\(Image(systemName: "network.slash")) Server unreachable. Downloaded files are available.")
            .font(.caption)
            .foregroundStyle(.secondary)
            .multilineTextAlignment(.center)
            .frame(maxWidth: .infinity)
            .padding(.vertical, 8)
    }
}
