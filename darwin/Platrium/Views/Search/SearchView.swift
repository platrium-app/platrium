import PlatriumCore
import SwiftUI

/// Where a search was started. What is in the folder comes first.
struct SearchOrigin: Hashable {
    let folderId: String
    /// Nil if only a part of the drive is shared with the user.
    let driveName: String?
}

/// Finds files and folders in everything the user can open, and the places in the app.
struct SearchView: View {
    @Environment(AccountStore.self) private var store
    @Environment(DrivesViewModel.self) private var drives
    var origin: SearchOrigin?
    /// Whether to start typing right away.
    var isFocused = false

    @State private var viewModel = SearchViewModel()
    @State private var typed = ""
    @State private var filters = SearchFilters()
    /// The text the user pressed Return for, or asked to look for inside names.
    @State private var finalText: String?
    @State private var isPresented = false
    /// Changes to search again after a failure.
    @State private var attempt = 0

    private struct Trigger: Hashable {
        let query: SearchViewModel.Query
        let account: String?
        let attempt: Int
    }

    private var service: DriveService? { store.apollo.map { DriveService(apollo: $0) } }
    private var text: String { typed.trimmingCharacters(in: .whitespaces) }
    private var query: SearchViewModel.Query {
        .init(text: text, filters: filters, isFinal: finalText == text, folderId: origin?.folderId)
    }

    /// The filters are about files.
    private var places: [Place] {
        text.isEmpty || !filters.isEmpty ? [] : drives.allPlaces.filter { !NameMatch.ranges(of: text, in: $0.title).isEmpty }
    }

    /// Nothing is in the list.
    private var isEmpty: Bool {
        text.isEmpty && filters.isEmpty ? viewModel.recent.isEmpty : viewModel.hits.isEmpty && places.isEmpty
    }

    var body: some View {
        ScrollViewReader { proxy in
            List {
                if text.isEmpty, filters.isEmpty {
                    recentSection
                } else {
                    if !places.isEmpty {
                        Section("Go To") { ForEach(places) { $0.link } }
                    }
                    hitsSection
                }
            }
            #if os(macOS)
            // Rows that come into an empty list keep the height of a row with one line.
            .id(isEmpty)
            #endif
            // Other results start at the top. Giving the list another ID would interrupt the typing.
            .onChange(of: viewModel.shown) {
                if let place = places.first {
                    proxy.scrollTo(place.id, anchor: .top)
                } else if let hit = viewModel.hits.first {
                    proxy.scrollTo(hit.id, anchor: .top)
                }
            }
        }
        #if os(iOS)
        .listStyle(.plain)
        .scrollDismissesKeyboard(.immediately)
        #endif
        .overlay { emptyView }
        .topBar { SearchFilterBar(filters: $filters) }
        .navigationTitle(Place.search.title)
        #if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
        .searchable(text: $typed, isPresented: $isPresented, placement: .navigationBarDrawer(displayMode: .always), prompt: "Files and folders")
        .textInputAutocapitalization(.never)
        #else
        .searchable(text: $typed, isPresented: $isPresented, prompt: "Files and folders")
        #endif
        .autocorrectionDisabled()
        .onSubmit(of: .search) { finalText = text }
        .opensEntries { await loadRecent() }
        .onAppear { if isFocused, typed.isEmpty { isPresented = true } }
        .onChange(of: store.activeAccount?.id) {
            (typed, filters, finalText) = ("", SearchFilters(), nil)
            viewModel.reset()
        }
        .task(id: store.activeAccount?.id) { await loadRecent() }
        .task(id: Trigger(query: query, account: store.activeAccount?.id, attempt: attempt)) {
            if let service { await viewModel.search(query, using: service) }
        }
        .onReceive(store.changes) { changes in
            if changes.touch(viewModel.hits.map(\.id)), let service { Task { await viewModel.refresh(using: service) } }
        }
    }

    private func loadRecent() async {
        if let service { await viewModel.loadRecent(using: service) }
    }

    // MARK: - Lists

    @ViewBuilder
    private var recentSection: some View {
        if !viewModel.recent.isEmpty {
            Section(Place.recent.title) {
                ForEach(viewModel.recent) { entry in
                    EntryLink(entry: entry) {
                        EntryRow(entry: entry) { Text(entry.activityText ?? "") }
                    }
                }
            }
        }
    }

    /// With nothing found there are only places above, and what else to try. `emptyView` has that when there are no places.
    @ViewBuilder
    private var hitsSection: some View {
        if !viewModel.hits.isEmpty || !places.isEmpty {
            Section {
                ForEach(viewModel.hits) { hit in
                    EntryLink(entry: hit.entry) {
                        EntryRow(entry: hit.entry, match: viewModel.shown.text) { subtitle(of: hit) }
                    }
                }
                if let cursor = viewModel.nextCursor {
                    more(after: cursor)
                } else if viewModel.errorMessage != nil {
                    Button("Couldn't search your files. Try again.") { attempt += 1 }
                }
                if viewModel.narrowed == .nameStart { insideNamesButton }
            } header: {
                if !viewModel.hits.isEmpty, !places.isEmpty { Text("Files") }
            } footer: {
                currentDriveNote
            }
            .listSectionSeparator(.hidden, edges: .top)
        }
    }

    private func subtitle(of hit: SearchHit) -> some View {
        HStack(spacing: 4) {
            Text(hit.location.isEmpty ? Place.sharedWithMe.title : hit.location.joined(separator: " / "))
                .truncationMode(.middle)
            // The date is always there in full.
            Text("• \(hit.entry.modifiedText)").layoutPriority(1)
        }
        .lineLimit(1)
    }

    @ViewBuilder
    private func more(after cursor: String) -> some View {
        Group {
            if let error = viewModel.errorMessage {
                Button("Couldn't load more. Try again.") { load() }.help(error)
            } else {
                ProgressView().controlSize(.small).task(id: cursor) {
                    if let service { await viewModel.loadMore(using: service) }
                }
            }
        }
        .frame(maxWidth: .infinity)
    }

    private func load() {
        if let service { Task { await viewModel.loadMore(using: service) } }
    }

    // MARK: - Short words

    /// The drive that a search for one or two letters looks in.
    private var place: String {
        if let location = filters.location { return drives.name(of: location) }
        guard let origin else { return "My Drive" }
        return origin.driveName ?? "this drive"
    }

    private var insideNamesButton: some View {
        Button("Search Inside Names in \(place)", systemImage: "text.magnifyingglass") { finalText = text }
    }

    @ViewBuilder
    private var currentDriveNote: some View {
        if viewModel.narrowed == .currentDrive {
            Text("Only from \(place). Type three letters or more to search everywhere.")
        }
    }

    // MARK: - Nothing to list

    @ViewBuilder
    private var emptyView: some View {
        if isEmpty {
            if text.isEmpty, filters.isEmpty {
                ContentUnavailableView(
                    "Search Your Files", systemImage: "magnifyingglass",
                    description: Text("Find files and folders by name, in every drive and folder you can open.")
                )
            } else if viewModel.isSearching {
                ProgressView()
            } else if let error = viewModel.errorMessage {
                ContentUnavailableView {
                    Label("Couldn't Search", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(error)
                } actions: {
                    Button("Try Again") { attempt += 1 }
                }
            } else if !viewModel.shown.isEmpty {
                ContentUnavailableView {
                    Label(
                        viewModel.narrowed == .nameStart ? "No Names Start with “\(viewModel.shown.text)”" : "Nothing Found",
                        systemImage: "magnifyingglass"
                    )
                } description: {
                    currentDriveNote
                } actions: {
                    if viewModel.narrowed == .nameStart { insideNamesButton }
                }
            }
        }
    }
}

private extension View {
    /// Keeps a bar above the list, which fades out below it where the system can do that.
    @ViewBuilder
    func topBar(@ViewBuilder content: () -> some View) -> some View {
        if #available(iOS 26, macOS 26, *) {
            safeAreaBar(edge: .top, spacing: 0, content: content)
        } else {
            safeAreaInset(edge: .top, spacing: 0) { content().background(.bar) }
        }
    }
}

#Preview {
    NavigationStack {
        SearchView()
            .environment(AccountStore())
            .environment(DrivesViewModel())
    }
}
