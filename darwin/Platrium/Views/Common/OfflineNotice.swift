import SwiftUI

/// Says that a list is a saved one.
struct OfflineNotice: View {
    var body: some View {
        Label("You're offline. This is what was here the last time.", systemImage: "wifi.slash")
            .font(.caption)
            .foregroundStyle(.secondary)
            .frame(maxWidth: .infinity)
            .padding(.vertical, 6)
            .padding(.horizontal)
            .background(.bar)
    }
}
