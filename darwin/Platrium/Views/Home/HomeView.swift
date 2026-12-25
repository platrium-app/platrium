import PlatriumCore
import SwiftUI

/// Home on the Mac and iPad, beside the sidebar: what the user worked on last, and what others
/// shared with them. The iPhone has `PhoneHomeView`.
struct HomeView: View {
    @Environment(AccountStore.self) private var store
    @State private var home = HomeViewModel()

    private var service: DriveService? { store.apollo.map { DriveService(apollo: $0) } }

    var body: some View {
        List {
            if home.isOffline, !(home.recent.isEmpty && home.shared.isEmpty) {
                OfflineNotice()
                    .listRowSeparator(.hidden)
                    .listRowBackground(Color.clear)
            }
            section(home.recent, of: .recent, empty: "Files you open or edit will appear here.")
            section(home.shared, of: .sharedWithMe, empty: "Files and folders other people share with you will appear here.")
        }
        #if os(iOS)
        .listStyle(.insetGrouped)
        #endif
        .overlay {
            if home.isLoading { ProgressView("Loading…") }
        }
        .navigationTitle("Home")
        .opensEntries(onOpen: reload)
        .refreshable { await reload() }
        .onReceive(store.changes) { changes in
            if changes.touch((home.recent + home.shared).map(\.id)) { Task { await reload() } }
        }
        // Runs again each time the user comes back here.
        .task(id: store.activeAccount?.id) {
            if let service { await home.load(account: store.activeAccount?.id, using: service) }
        }
        #if os(iOS)
        .toolbar {
            TransfersToolbarItem()
            ToolbarItem(placement: .primaryAction) {
                Button {
                    store.isShowingAccountSwitcher = true
                } label: {
                    Label(store.activeAccount?.email ?? "Accounts", systemImage: "person.crop.circle")
                }
            }
        }
        #endif
    }

    @ViewBuilder
    private func section(_ entries: [DriveEntry], of place: Place, empty: String) -> some View {
        Section {
            if !entries.isEmpty {
                ForEach(entries) { entry in
                    EntryLink(entry: entry) {
                        EntryRow(entry: entry) { Text(entry.activityText ?? "") }
                    }
                }
            } else if let error = home.errorMessage {
                Label(error, systemImage: "exclamationmark.triangle").foregroundStyle(.secondary)
            } else if !home.isLoading {
                Text(empty).foregroundStyle(.secondary)
            }
        } header: {
            HStack {
                Text(place.title)
                Spacer()
                if !entries.isEmpty {
                    NavigationLink("See All", value: place.selection)
                        .buttonStyle(.plain)
                        .foregroundStyle(.tint)
                }
            }
        }
    }

    private func reload() async {
        if let service { await home.refresh(using: service) }
    }
}

@MainActor
@Observable
final class HomeViewModel {
    private(set) var recent: [DriveEntry] = []
    private(set) var shared: [DriveEntry] = []
    private(set) var isLoading = true
    private(set) var errorMessage: String?
    /// The server can't be reached, so these are the lists as they were the last time.
    private(set) var isOffline = false

    /// How many of each to show.
    private var count: Int32 { withShared ? 6 : 10 }
    private let withShared: Bool
    private var account: String?
    /// Bumped by every load, so an answer that arrives late can't replace a newer one.
    private var generation = 0

    init(withShared: Bool = true) { self.withShared = withShared }

    /// Keeps what is on screen if it is of the same account.
    func load(account: String?, using service: DriveService) async {
        if account != self.account {
            self.account = account
            (recent, shared, isLoading, isOffline, errorMessage) = ([], [], true, false, nil)
            generation += 1
            let mine = generation
            if let saved = try? await read(using: service, saved: true), mine == generation {
                show(saved)
            }
            guard mine == generation else { return }
        }
        await refresh(using: service)
    }

    func refresh(using service: DriveService) async {
        generation += 1
        let mine = generation
        do {
            let lists = try await read(using: service, saved: false)
            guard mine == generation else { return }
            show(lists)
            (isOffline, errorMessage) = (false, nil)
        } catch {
            guard mine == generation, !(error is CancellationError), (error as? URLError)?.code != .cancelled else { return }
            errorMessage = error.localizedDescription
            isOffline = error is URLError
            isLoading = false
        }
    }

    private typealias Lists = (recent: [DriveEntry], shared: [DriveEntry])

    private func read(using service: DriveService, saved: Bool) async throws -> Lists {
        async let recent = service.entries(in: .recent, pageSize: count, saved: saved).entries
        async let shared = withShared ? service.recentlyShared(count: count, saved: saved) : []
        return try await (recent, shared)
    }

    private func show(_ lists: Lists) {
        (recent, shared) = lists
        isLoading = false
    }
}

#Preview {
    NavigationStack {
        HomeView()
            .environment(AccountStore())
    }
}
