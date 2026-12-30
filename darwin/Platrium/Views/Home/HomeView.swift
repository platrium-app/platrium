import PlatriumCore
import SwiftUI

/// The files the user worked on last. Beside the sidebar there is also what others shared with them,
/// and on the iPhone, which has none, there is everywhere to go.
struct HomeView: View {
    @Environment(AccountStore.self) private var store
    @Environment(DrivesViewModel.self) private var drives
    @State private var home: HomeViewModel
    /// How many tiles fit next to each other.
    @State private var columns = 4
    private let isBesideSidebar: Bool

    init(isBesideSidebar: Bool = true) {
        self.isBesideSidebar = isBesideSidebar
        home = HomeViewModel(withShared: isBesideSidebar)
    }

    private var service: DriveService? { store.apollo.map { DriveService(apollo: $0) } }
    private var status: String { home.isOffline ? "Server Unreachable" : store.activeAccount?.organization ?? "" }

    var body: some View {
        Group {
            if isBesideSidebar { files } else { places }
        }
        .navigationTitle(Place.home.title)
        .subtitle(status)
        #if os(iOS)
        // The Mac has it in the window's toolbar, on every page.
        .toolbar { AccountToolbar() }
        #endif
        .opensEntries(onOpen: reload)
        .refreshable {
            if let apollo = store.apollo { await drives.refresh(apollo: apollo) }
            await reload()
        }
        .onReceive(store.changes) { changes in
            if changes.touch((home.recent + home.shared).map(\.id)) { Task { await reload() } }
        }
        // Runs again each time the user comes back here.
        .task(id: store.activeAccount?.id) {
            if let service { await home.load(account: store.activeAccount?.id, using: service) }
        }
    }

    // MARK: - Beside the sidebar

    private var files: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 28) {
                grid(home.recent, of: .recent, rows: 2, empty: "Files you open or edit will appear here.")
                grid(home.shared, of: .sharedWithMe, rows: 1, empty: "Files and folders other people share with you will appear here.")
            }
            .onGeometryChange(for: Int.self) {
                max(1, Int(($0.size.width + Self.spacing) / (FileTile.width + Self.spacing)))
            } action: {
                columns = $0
            }
            .padding(20)
        }
        .overlay {
            if home.isLoading { ProgressView("Loading…") }
        }
    }

    /// As many as fit in the rows. The rest is behind See All.
    @ViewBuilder
    private func grid(_ entries: [DriveEntry], of place: Place, rows: Int, empty: String) -> some View {
        if !home.isLoading {
            VStack(alignment: .leading, spacing: 10) {
                header(of: place, hasMore: !entries.isEmpty).font(.headline)
                if entries.isEmpty {
                    Text(home.errorMessage ?? empty).foregroundStyle(.secondary)
                } else {
                    LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: Self.spacing), count: columns), spacing: Self.spacing) {
                        ForEach(entries.prefix(columns * rows)) { tile($0) }
                    }
                }
            }
        }
    }

    // MARK: - On the iPhone

    private var places: some View {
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
        #if os(iOS)
        .listStyle(.insetGrouped)
        #endif
    }

    /// In a header, since a row would cut the tiles off before the edge of the screen.
    private var recent: some View {
        Section {} header: {
            VStack(spacing: 10) {
                header(of: .recent, hasMore: true)
                    .padding(.horizontal, 16)
                    .padding(.top, 8)
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(alignment: .top, spacing: Self.spacing) {
                        ForEach(home.recent) { tile($0).frame(width: FileTile.width * scale) }
                    }
                }
                .scrollClipDisabled()
                .foregroundStyle(Color.primary)
            }
            .textCase(nil)
            .listRowInsets(EdgeInsets(top: 0, leading: 0, bottom: 8, trailing: 0))
        }
    }

    // MARK: - Tiles

    private static let spacing: CGFloat = 12
    @ScaledMetric private var scale = 1.0

    private func header(of place: Place, hasMore: Bool) -> some View {
        HStack {
            Text(place.title).accessibilityAddTraits(.isHeader)
            Spacer()
            if hasMore {
                NavigationLink("See All", value: place.selection)
                    .buttonStyle(.plain)
                    .foregroundStyle(.tint)
            }
        }
    }

    private func tile(_ entry: DriveEntry) -> some View {
        EntryLink(entry: entry) { FileTile(entry: entry) }
            .buttonStyle(.plain)
    }

    private func reload() async {
        if let service { await home.refresh(using: service) }
    }
}

/// The thumbnail or icon of a file or folder, with the name on a frosted strip over the bottom of it.
private struct FileTile: View {
    static let width: CGFloat = 168
    @ScaledMetric private var iconSize = 40
    let entry: DriveEntry

    #if os(macOS)
    private static let base = Color(.controlBackgroundColor)
    #else
    private static let base = Color(.secondarySystemGroupedBackground)
    #endif

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 20, style: .continuous)
        EntryPicture(entry: entry) { picture in
            strip(over: picture == nil)
                .background(alignment: entry.pictureAlignment) { picture?.scaledToFill() }
        }
        .background(entry.tint.opacity(0.18))
        .background(Self.base)
        .clipShape(shape)
        .contentShape(shape)
        #if os(iOS)
        .contentShape(.contextMenuPreview, shape)
        #endif
    }

    private func strip(over icon: Bool) -> some View {
        VStack(spacing: 0) {
            Image(systemName: entry.systemImage)
                .font(.system(size: iconSize))
                .foregroundStyle(entry.tint.gradient)
                .opacity(icon ? 1 : 0)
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
        .aspectRatio(1.4, contentMode: .fit)
    }
}

private extension View {
    /// Small under the title, where the system can do that.
    @ViewBuilder
    func subtitle(_ text: String) -> some View {
        if #available(iOS 26, *) { navigationSubtitle(text) } else { self }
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

    private let withShared: Bool
    private var account: String?
    /// Bumped by every load, so an answer that arrives late can't replace a newer one.
    private var generation = 0

    init(withShared: Bool) { self.withShared = withShared }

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
        async let recent = service.entries(in: .recent, pageSize: withShared ? 24 : 10, saved: saved).entries
        async let shared = withShared ? service.recentlyShared(count: 12, saved: saved) : []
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
            .environment(DrivesViewModel())
    }
}
