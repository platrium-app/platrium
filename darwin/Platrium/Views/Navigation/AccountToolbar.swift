import PlatriumCore
import SwiftUI

/// The transfers, when there are any, and the user's avatar, which opens the accounts.
struct AccountToolbar: ToolbarContent {
    @Environment(AccountStore.self) private var store

    var body: some ToolbarContent {
        TransfersToolbarItem()
        if #available(iOS 26, macOS 26, *) {
            // The circle is the button, so it needs no glass, except to share it with the transfers.
            ToolbarItem(placement: .primaryAction) { AccountButton() }
                .sharedBackgroundVisibility(store.transfers.transfers.isEmpty ? .hidden : .automatic)
        } else {
            ToolbarItem(placement: .primaryAction) { AccountButton() }
        }
    }
}

private struct AccountButton: View {
    @Environment(AccountStore.self) private var store

    #if os(macOS)
    private static let size: CGFloat = 28
    #else
    private static let size: CGFloat = 36
    #endif

    var body: some View {
        let account = store.activeAccount
        Button {
            store.isShowingAccountSwitcher = true
        } label: {
            Text(SharingFormat.initials(account?.displayName ?? account?.email ?? ""))
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(.white)
                .frame(width: Self.size, height: Self.size)
                .background(Color.accentColor.gradient, in: .circle)
        }
        .buttonStyle(.plain)
        .help("Accounts")
        .accessibilityLabel("Accounts")
        .accessibilityValue(account?.email ?? "")
    }
}
