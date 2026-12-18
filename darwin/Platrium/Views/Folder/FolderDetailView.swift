import PlatriumCore
import SwiftUI

/// A list of files and folders with everything that can be done to them. Shows
/// a folder or drive, and "Shared with me".
struct FolderDetailView: View {
    private enum Sheet: Identifiable {
        case newFolder
        case rename(DriveEntry)
        case info(DriveEntry)
        case share(ShareTarget)

        var id: String {
            switch self {
            case .newFolder: "new-folder"
            case .rename(let entry): "rename-\(entry.id)"
            case .info(let entry): "info-\(entry.id)"
            case .share(let target): "share-\(target.id)"
            }
        }
    }

    private enum SortChoice: String, CaseIterable, Identifiable {
        case name = "Name"
        case modified = "Last Modified"
        case size = "File Size"

        var id: Self { self }
        var comparator: KeyPathComparator<DriveEntry> {
            switch self {
            case .name: KeyPathComparator(\.name, comparator: .localizedStandard)
            case .modified: KeyPathComparator(\.sortableDate, order: .reverse)
            case .size: KeyPathComparator(\.sortableSize, order: .reverse)
            }
        }
    }

    @Environment(AccountStore.self) private var store
    #if os(iOS)
    @State private var editMode: EditMode = .inactive
    #endif
    let source: DriveEntrySource

    @State private var viewModel = FolderViewModel()
    @State private var selection = Set<String>()
    @State private var sortOrder = [SortChoice.name.comparator]
    @State private var sheet: Sheet?

    private var service: DriveService? { store.apollo.map { DriveService(apollo: $0) } }
    private var canCreate: Bool { viewModel.folder?.capabilities.can(Capability.create) == true }

    private var sortedItems: [DriveEntry] {
        // Folders always come first.
        let sorted = viewModel.items.sorted(using: sortOrder)
        return sorted.filter(\.isFolder) + sorted.filter { !$0.isFolder }
    }

    var body: some View {
        Group {
            if viewModel.isLoading {
                ProgressView("Loading…")
            } else if let error = viewModel.errorMessage, viewModel.items.isEmpty {
                ContentUnavailableView {
                    Label("Couldn't Load Files", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(error)
                } actions: {
                    Button("Try Again") { Task { await load() } }
                }
            } else if viewModel.items.isEmpty {
                emptyView
            } else {
                contentView
            }
        }
        .navigationTitle(source == .sharedWithMe ? "Shared with Me" : viewModel.folder?.name ?? "")
        #if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
        #endif
        .toolbar { toolbarContent }
        .task(id: [String(describing: source), store.activeAccount?.id ?? ""]) {
            selection = []
            await load()
        }
        .sheet(item: $sheet) { sheet in
            if let service { sheetContent(sheet, service: service) }
        }
    }

    private func load() async {
        if let service { await viewModel.load(source, using: service) }
    }

    /// After a change made here.
    private func refresh() async {
        store.filesChanged()
        if let service { await viewModel.refresh(source, using: service) }
    }

    @ViewBuilder
    private func sheetContent(_ sheet: Sheet, service: DriveService) -> some View {
        switch sheet {
        case .newFolder:
            NamePromptSheet(title: "New Folder", actionTitle: "Create") { name in
                guard case .folder(let id) = source else { return }
                try await service.createFolder(parentId: id, name: name)
                await refresh()
            }
        case .rename(let entry):
            NamePromptSheet(title: "Rename", actionTitle: "Rename", initialName: entry.name) { name in
                try await service.rename(id: entry.id, to: name)
                await refresh()
            }
        case .info(let entry):
            ItemInfoSheet(entry: entry, service: service)
        case .share(let target):
            if let apollo = store.apollo, let server = store.activeServer {
                ShareItemSheet(target: target, service: SharingService(apollo: apollo), serverURL: server.url)
                    // Sharing can change what this user sees (giving up their own access, say).
                    .onDisappear { Task { await refresh() } }
            }
        }
    }

    @ViewBuilder
    private var emptyView: some View {
        if source == .sharedWithMe {
            ContentUnavailableView(
                "Nothing Shared with You Yet",
                systemImage: "person.2",
                description: Text("Files and folders other people share with you will appear here.")
            )
        } else {
            ContentUnavailableView {
                Label("This Folder Is Empty", systemImage: "folder")
            } actions: {
                if canCreate {
                    Button("New Folder") { sheet = .newFolder }
                }
            }
        }
    }

    // MARK: - Toolbar

    @ToolbarContentBuilder
    private var toolbarContent: some ToolbarContent {
        if canCreate {
            AddToolbarItem(title: "New Folder") { sheet = .newFolder }
        }
        if let folder = viewModel.folder, folder.capabilities.can(Capability.share) {
            ToolbarItem(placement: .primaryAction) {
                Button {
                    sheet = .share(folder.shareTarget)
                } label: {
                    Label(
                        folder.shareTarget.sheetTitle,
                        systemImage: folder.shareTarget.isDriveRoot ? "person.2" : "person.badge.plus"
                    )
                }
                .help(folder.shareTarget.isDriveRoot ? "Manage access to this drive" : "Share this folder")
            }
        }
        ToolbarItem(placement: .primaryAction) {
            Menu {
                #if os(iOS)
                Button {
                    withAnimation { editMode = editMode.isEditing ? .inactive : .active }
                    if !editMode.isEditing { selection = [] }
                } label: {
                    Label(editMode.isEditing ? "Done" : "Select", systemImage: "checkmark.circle")
                }
                #endif
                Menu {
                    ForEach(SortChoice.allCases) { choice in
                        Toggle(choice.rawValue, isOn: Binding(
                            get: { sortOrder.first == choice.comparator },
                            set: { _ in sortOrder = [choice.comparator] }
                        ))
                    }
                } label: {
                    Label("Sort by", systemImage: "arrow.up.arrow.down")
                }
                if let folder = viewModel.folder {
                    Divider()
                    Button {
                        sheet = .info(folder)
                    } label: {
                        Label("Get Info", systemImage: "info.circle")
                    }
                }
            } label: {
                Label("More", systemImage: "ellipsis")
            }
            .menuIndicator(.hidden)
        }
    }

    // MARK: - Content

    @ViewBuilder
    private var contentView: some View {
        #if os(macOS)
        Table(sortedItems, selection: $selection, sortOrder: $sortOrder) {
            TableColumn("Name", value: \.name, comparator: .localizedStandard) { item in
                if item.isFolder {
                    NavigationLink(value: SidebarSelection.folder(id: item.id)) {
                        nameView(for: item)
                    }
                    .buttonStyle(.plain)
                } else {
                    nameView(for: item)
                }
            }

            TableColumn("Last Modified", value: \.sortableDate) { item in
                Text(item.modifiedText).foregroundStyle(.secondary)
            }

            TableColumn("Size", value: \.sortableSize) { item in
                Text(item.sizeText).foregroundStyle(.secondary)
            }

            if source == .sharedWithMe {
                TableColumn("Shared as") { item in
                    Text(item.sharedRole.map(SharingFormat.humanizeRole) ?? "").foregroundStyle(.secondary)
                }
            }
        }
        .alternatingRowBackgrounds(.enabled)
        .contextMenu(forSelectionType: String.self) { ids in
            contextMenuOptions(for: ids)
        }
        .overlay(alignment: .bottom) { loadMoreView }
        #else
        List(selection: $selection) {
            ForEach(sortedItems) { item in
                Group {
                    if item.isFolder {
                        NavigationLink(value: SidebarSelection.folder(id: item.id)) {
                            iosRowView(for: item)
                        }
                    } else {
                        // Files can't be opened in the app yet, so a tap shows what they are.
                        Button {
                            sheet = .info(item)
                        } label: {
                            iosRowView(for: item)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                    }
                }
                .swipeActions(edge: .leading) {
                    if item.capabilities.can(Capability.share) {
                        Button {
                            sheet = .share(item.shareTarget)
                        } label: {
                            Label("Share", systemImage: "person.badge.plus")
                        }
                        .tint(.blue)
                    }
                }
                .swipeActions(edge: .trailing) {
                    if item.capabilities.can(Capability.edit) {
                        Button {
                            sheet = .rename(item)
                        } label: {
                            Label("Rename", systemImage: "pencil")
                        }
                        .tint(.orange)
                    }
                }
                .contextMenu { contextMenuOptions(for: [item.id]) }
            }

            loadMoreView.frame(maxWidth: .infinity)
        }
        .listStyle(.inset)
        .environment(\.editMode, $editMode)
        .refreshable { await refresh() }
        #endif
    }

    /// Reads the next page whenever there is one, until the whole list is here.
    @ViewBuilder
    private var loadMoreView: some View {
        if let cursor = viewModel.nextCursor {
            if let error = viewModel.errorMessage {
                Button("Couldn't load more. Try again.") { Task { await refresh() } }
                    .help(error)
                    .padding()
            } else {
                ProgressView()
                    .controlSize(.small)
                    .padding()
                    .task(id: cursor) {
                        if let service { await viewModel.loadMore(source, using: service) }
                    }
            }
        }
    }

    // MARK: - Rows

    private func nameView(for item: DriveEntry) -> some View {
        HStack {
            Image(systemName: item.systemImage).foregroundStyle(item.tint)
            Text(item.name).lineLimit(1)
        }
    }

    #if os(iOS)
    private func iosRowView(for item: DriveEntry) -> some View {
        HStack(spacing: 12) {
            Image(systemName: item.systemImage)
                .font(.title2)
                .foregroundStyle(item.tint)
                .frame(width: 30)

            VStack(alignment: .leading, spacing: 4) {
                Text(item.name)
                    .font(.body)
                    .lineLimit(1)
                Text(subtitle(for: item))
                    .font(.caption)
                    .foregroundStyle(.secondary)
            }
        }
    }

    private func subtitle(for item: DriveEntry) -> String {
        [item.modifiedText, item.isFolder ? nil : item.sizeText, item.sharedRole.map(SharingFormat.humanizeRole)]
            .compactMap { $0 }.joined(separator: " • ")
    }
    #endif

    // MARK: - Context menu

    @ViewBuilder
    private func contextMenuOptions(for ids: Set<String>) -> some View {
        if ids.count == 1, let id = ids.first, let item = viewModel.item(id: id) {
            if item.capabilities.can(Capability.share) {
                Button {
                    sheet = .share(item.shareTarget)
                } label: {
                    Label("\(item.shareTarget.sheetTitle)…", systemImage: "person.badge.plus")
                }
            }
            Button {
                sheet = .info(item)
            } label: {
                Label("Get Info", systemImage: "info.circle")
            }
            if item.capabilities.can(Capability.edit) {
                Button {
                    sheet = .rename(item)
                } label: {
                    Label("Rename…", systemImage: "pencil")
                }
            }
        } else if ids.isEmpty, canCreate {
            Button {
                sheet = .newFolder
            } label: {
                Label("New Folder", systemImage: "folder.badge.plus")
            }
        }
    }
}
