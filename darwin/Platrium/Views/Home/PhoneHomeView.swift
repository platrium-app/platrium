#if os(iOS)
import PlatriumCore
import SwiftUI

/// Home on the iPhone, which has no sidebar: the recent files, and everywhere to go.
struct PhoneHomeView: View {
    @Environment(AccountStore.self) private var store
    @Environment(DrivesViewModel.self) private var drives
    @State private var home = HomeViewModel(withShared: false)

    private var service: DriveService? { store.apollo.map { DriveService(apollo: $0) } }
    private var status: String { home.isOffline ? "Server Unreachable" : store.activeAccount?.organization ?? "" }

    var body: some View {
        List {
            if #unavailable(iOS 26) {
                Section {} header: { Text(status).textCase(nil) }
            }
            if !home.recent.isEmpty { recent }
            Section("Drives") { DrivesMenuListView(viewModel: drives) }
            Section("Locations") {
                // The recent files are above.
                ForEach(Place.locations.filter { $0.selection != .recent }) { $0.link }
            }
        }
        .listStyle(.insetGrouped)
        .navigationTitle(Place.home.title)
        .subtitle(status)
        .toolbar {
            TransfersToolbarItem()
            if #available(iOS 26, *) {
                // The circle is the button, so it needs no glass, except to share it with the transfers.
                ToolbarItem(placement: .primaryAction) { accountButton }
                    .sharedBackgroundVisibility(store.transfers.transfers.isEmpty ? .hidden : .automatic)
            } else {
                ToolbarItem(placement: .primaryAction) { accountButton }
            }
        }
        .opensEntries(onOpen: reload)
        .refreshable {
            if let apollo = store.apollo { await drives.refresh(apollo: apollo) }
            await reload()
        }
        .onReceive(store.changes) { changes in
            if changes.touch(home.recent.map(\.id)) { Task { await reload() } }
        }
        // Runs again each time the user comes back here.
        .task(id: store.activeAccount?.id) {
            if let service { await home.load(account: store.activeAccount?.id, using: service) }
        }
    }

    private var accountButton: some View {
        let email = store.activeAccount?.email ?? ""
        return Button {
            store.isShowingAccountSwitcher = true
        } label: {
            Text(SharingFormat.initials(email))
                .font(.subheadline.weight(.semibold))
                .foregroundStyle(.white)
                .frame(width: 36, height: 36)
                .background(Color.accentColor.gradient, in: .circle)
        }
        .buttonStyle(.plain)
        .accessibilityLabel("Accounts")
        .accessibilityValue(email)
    }

    /// In a header, since a row would cut the tiles off before the edge of the screen.
    private var recent: some View {
        Section {} header: {
            VStack(spacing: 10) {
                HStack {
                    Text(Place.recent.title).accessibilityAddTraits(.isHeader)
                    Spacer()
                    NavigationLink("See All", value: Place.recent.selection)
                        .buttonStyle(.plain)
                        .foregroundStyle(.tint)
                }
                .padding(.horizontal, 16)
                .padding(.top, 8)
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(alignment: .top, spacing: 12) {
                        ForEach(home.recent) { entry in
                            EntryLink(entry: entry) { RecentTile(entry: entry) }
                                .buttonStyle(.plain)
                        }
                    }
                }
                .scrollClipDisabled()
                .foregroundStyle(Color.primary)
            }
            .textCase(nil)
            .listRowInsets(EdgeInsets(top: 0, leading: 0, bottom: 8, trailing: 0))
        }
    }

    private func reload() async {
        if let service { await home.refresh(using: service) }
    }
}

/// A file's icon, with the name on a frosted strip over the bottom of it.
private struct RecentTile: View {
    @ScaledMetric private var width = 168
    let entry: DriveEntry

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 20, style: .continuous)
        VStack(spacing: 0) {
            Image(systemName: entry.systemImage)
                .font(.system(size: width * 0.24))
                .foregroundStyle(entry.tint.gradient)
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            Text(entry.name)
                .font(.footnote.weight(.medium))
                .lineLimit(1)
                .truncationMode(.middle)
                .padding(.horizontal, 12)
                .padding(.vertical, 9)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(.thinMaterial)
        }
        .frame(width: width, height: width * 0.72)
        .background(entry.tint.opacity(0.18))
        .background(Color(.secondarySystemGroupedBackground))
        .clipShape(shape)
        .contentShape(.contextMenuPreview, shape)
    }
}

private extension View {
    /// Small under the title, where the system can do that.
    @ViewBuilder
    func subtitle(_ text: String) -> some View {
        if #available(iOS 26, *) { navigationSubtitle(text) } else { self }
    }
}

#Preview {
    NavigationStack {
        PhoneHomeView()
            .environment(AccountStore())
            .environment(DrivesViewModel())
    }
}
#endif
