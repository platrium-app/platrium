import PlatriumCore
import SwiftUI
import UniformTypeIdentifiers

/// A list of files and folders with everything that can be done to them. Shows
/// a folder or drive, "Shared with me", and the recent files.
struct FolderDetailView: View {
    private enum Sheet: Identifiable {
        case newFolder
        case rename(DriveEntry)
        case info(DriveEntry)
        case versions(DriveEntry)
        case confidentiality(DriveEntry)
        case share(ShareTarget)
        case move([DriveEntry])
        case copy([DriveEntry])

        var id: String {
            switch self {
            case .newFolder: "new-folder"
            case .rename(let entry): "rename-\(entry.id)"
            case .info(let entry): "info-\(entry.id)"
            case .versions(let entry): "versions-\(entry.id)"
            case .confidentiality(let entry): "confidentiality-\(entry.id)"
            case .share(let target): "share-\(target.id)"
            case .move: "move"
            case .copy: "copy"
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
    @Environment(DrivesViewModel.self) private var drives
    #if os(iOS)
    @State private var editMode: EditMode = .inactive
    #endif
    let source: DriveEntrySource
    /// The folder as the list before had it.
    var known: DriveEntry?

    @State private var viewModel = FolderViewModel()
    @State private var selection = Set<String>()
    /// Empty for the order the server has them in.
    @State private var sortOrder: [KeyPathComparator<DriveEntry>]
    @State private var sheet: Sheet?
    @State private var uploadPicker: UploadPicker?
    @State private var previewer = FilePreviewer()
    /// What to save once the user picked where.
    @State private var saving: [DriveEntry] = []
    @State private var isPickingSaveFolder = false
    @State private var actionError: String?
    /// What to delete once the user confirmed it.
    @State private var trashing: [DriveEntry] = []

    init(source: DriveEntrySource, known: DriveEntry? = nil) {
        self.source = source
        self.known = known
        _sortOrder = State(initialValue: source == .recent ? [] : [SortChoice.name.comparator])
    }

    private var service: DriveService? { store.apollo.map { DriveService(apollo: $0) } }
    /// The folder being shown. What is known of it already counts until it has loaded, so
    /// that the title and the toolbar don't change while the page slides in.
    private var folder: DriveEntry? {
        guard case .folder(let id) = source else { return nil }
        if let loaded = viewModel.folder, loaded.id == id { return loaded }
        return known ?? drives.root(driveId: id)
    }

    private var canCreate: Bool { folder?.capabilities.can(Capability.create) == true }

    private var folderId: String? { folder?.id }

    /// Whether Finder and Files show this place. They show the user's drives, not what others shared.
    private var isInFinder: Bool {
        viewModel.path.first.map { drives.contains(driveId: $0.id) } ?? false
    }

    private var addActions: [AddAction] {
        guard canCreate else { return [] }
        var actions = [
            AddAction(title: "New Folder", systemImage: "folder.badge.plus", shortcut: AddToolbarItem.newShortcut) { sheet = .newFolder },
            AddAction(title: "Upload Files", systemImage: "doc.badge.plus") { uploadPicker = .files },
            AddAction(title: "Upload Folder", systemImage: "square.and.arrow.up.on.square") { uploadPicker = .folder },
        ]
        #if os(iOS)
        actions.append(AddAction(title: "Upload Photos", systemImage: "photo.badge.plus") { uploadPicker = .photos })
        #endif
        return actions
    }

    private var sortedItems: [DriveEntry] {
        if sortOrder.isEmpty { return viewModel.items }
        // Folders always come first.
        let sorted = viewModel.items.sorted(using: sortOrder)
        return sorted.filter(\.isFolder) + sorted.filter { !$0.isFolder }
    }

    var body: some View {
        // The list is always there and the rest goes over it. Swapping one for the other makes
        // the system build the toolbar again, which empties it for a moment.
        contentView
        .overlay {
            if viewModel.isLoading {
                ProgressView("Loading…")
            } else if viewModel.items.isEmpty {
                if let error = viewModel.errorMessage { errorView(error) } else { emptyView }
            }
        }
        .navigationTitle(title)
        #if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
        #endif
        .toolbar { toolbarContent }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .uploads(into: canCreate ? folderId : nil, picker: $uploadPicker)
        .onChange(of: folderId.flatMap { store.transfers.uploadsFinished[$0] }) { old, new in
            // Opening another folder changes this too.
            if let new, new > old ?? 0 { Task { await reread() } }
        }
        .onReceive(store.changes) { changes in
            if isShowing(changes) { Task { await reread() } }
        }
        .background {
            // One view can only have one file importer.
            Color.clear.fileImporter(isPresented: $isPickingSaveFolder, allowedContentTypes: [.folder]) { result in
                guard let context = store.transferContext else { return }
                switch result {
                case .success(let url): store.transfers.save(saving, into: ScopedFiles([url]), in: context)
                case .failure(let error): actionError = error.localizedDescription
                }
            }
            .fileDialogConfirmationLabel("Save Here")
        }
        .filePreviews(previewer)
        .alert("Something Went Wrong", isPresented: Binding(get: { actionError != nil }, set: { if !$0 { actionError = nil } })) {
        } message: {
            Text(actionError ?? "")
        }
        .confirmationDialog(
            trashing.count == 1 ? "Delete “\(trashing[0].name)”?" : "Delete \(trashing.count) items?",
            isPresented: Binding(get: { !trashing.isEmpty }, set: { if !$0 { trashing = [] } }),
            titleVisibility: .visible, presenting: trashing
        ) { items in
            Button("Move to Trash", role: .destructive) { trash(items) }
        } message: { _ in
            Text("You can restore it from the trash for a limited time. Until you do, people it was shared with can't open it.")
        }
        .task(id: [String(describing: source), store.activeAccount?.id ?? ""]) {
            selection = []
            await load()
        }
        .task(id: store.activeAccount?.id) { await refreshTags() }
        .sheet(item: $sheet) { sheet in
            if let service { sheetContent(sheet, service: service) }
        }
    }

    private var title: String {
        switch source {
        case .folder: folder?.name ?? ""
        case .sharedWithMe: "Shared with Me"
        case .recent: "Recent"
        }
    }

    private func isShowing(_ changes: DriveChanges) -> Bool {
        let items = viewModel.items.map(\.id)
        guard case .folder(let id) = source else { return changes.touch(items) }
        return changes.show(in: id, above: viewModel.path.map(\.id), items: items)
    }

    private func load() async {
        if let service { await viewModel.load(source, using: service) }
    }

    /// After a change made here.
    private func refresh() async {
        store.filesChanged()
        await reread()
    }

    private func reread() async {
        if let service { await viewModel.refresh(source, using: service) }
        await refreshTags()
    }

    /// For the item menu, which offers tags only if there are some.
    private func refreshTags() async {
        if let apollo = store.apollo { await drives.refreshTags(apollo: apollo) }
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
        case .versions(let entry):
            VersionHistorySheet(file: entry, service: service, onChange: refresh)
        case .confidentiality(let entry):
            ConfidentialitySheet(entry: entry, service: service, onDone: refresh)
        case .share(let target):
            if let apollo = store.apollo, let server = store.activeServer {
                ShareItemSheet(target: target, service: SharingService(apollo: apollo), serverURL: server.url)
                    // Sharing can change what this user sees (giving up their own access, say).
                    .onDisappear { Task { await refresh() } }
            }
        case .move(let items):
            FolderPickerSheet(purpose: .move, items: items, startingAt: viewModel.path, service: service, onDone: refresh)
        case .copy(let items):
            // Someone else's folder has no drive to start from.
            FolderPickerSheet(purpose: .copy, items: items, startingAt: isInFinder ? viewModel.path : [], service: service, onDone: refresh)
        }
    }

    private func errorView(_ message: String) -> some View {
        ContentUnavailableView {
            Label("Couldn't Load Files", systemImage: "exclamationmark.triangle")
        } description: {
            Text(message)
        } actions: {
            Button("Try Again") { Task { await load() } }
        }
    }

    @ViewBuilder
    private var emptyView: some View {
        if source == .recent {
            ContentUnavailableView(
                "Nothing Here Yet", systemImage: "clock",
                description: Text("Files you open or edit will appear here. Only you can see this list.")
            )
        } else if source == .sharedWithMe {
            ContentUnavailableView(
                "Nothing Shared with You Yet",
                systemImage: "person.2",
                description: Text("Files and folders other people share with you will appear here.")
            )
        } else {
            ContentUnavailableView {
                Label("This Folder Is Empty", systemImage: "folder")
            } actions: {
                ForEach(addActions) { $0.button }
            }
        }
    }

    // MARK: - Toolbar

    @ToolbarContentBuilder
    private var toolbarContent: some ToolbarContent {
        #if os(iOS)
        // The Mac has it in the window's toolbar, on every page.
        TransfersToolbarItem()
        #endif
        #if os(macOS)
        ToolbarItem(placement: .primaryAction) { searchLink }
        #endif
        if canCreate {
            AddToolbarItem(actions: addActions)
        }
        if let folder, folder.capabilities.can(Capability.share) {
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
                searchLink
                Button {
                    withAnimation { editMode = editMode.isEditing ? .inactive : .active }
                    if !editMode.isEditing { selection = [] }
                } label: {
                    Label(editMode.isEditing ? "Done" : "Select", systemImage: "checkmark.circle")
                }
                if editMode.isEditing, !selection.isEmpty {
                    Section("\(selection.count) Selected") { contextMenuOptions(for: selection) }
                }
                #endif
                Menu {
                    if source == .recent {
                        Toggle("Last Opened or Edited", isOn: Binding(get: { sortOrder.isEmpty }, set: { _ in sortOrder = [] }))
                    }
                    ForEach(SortChoice.allCases) { choice in
                        Toggle(choice.rawValue, isOn: Binding(
                            get: { sortOrder.first == choice.comparator },
                            set: { _ in sortOrder = [choice.comparator] }
                        ))
                    }
                } label: {
                    Label("Sort by", systemImage: "arrow.up.arrow.down")
                }
                if let folder {
                    Divider()
                    Button {
                        sheet = .info(folder)
                    } label: {
                        Label("Get Info", systemImage: "info.circle")
                    }
                    labelActions(for: [folder])
                }
            } label: {
                Label("More", systemImage: "ellipsis")
            }
            .menuIndicator(.hidden)
        }
    }

    @ViewBuilder
    private var searchLink: some View {
        if let folderId {
            NavigationLink(value: SidebarSelection.searchFrom(
                SearchOrigin(folderId: folderId, driveName: isInFinder ? viewModel.path.first?.name : nil)
            )) { Place.search.label }
                .keyboardShortcut("f")
                .help("Search, with this folder first")
        }
    }

    // MARK: - Content

    @ViewBuilder
    private var contentView: some View {
        #if os(macOS)
        VStack(spacing: 0) {
            // A table can't have a row that isn't an item.
            if viewModel.isOffline, !viewModel.items.isEmpty { OfflineNotice() }
            Table(sortedItems, selection: $selection, sortOrder: $sortOrder) {
                TableColumn("Name", value: \.name, comparator: .localizedStandard) { item in
                    if item.isFolder {
                        NavigationLink(value: SidebarSelection.folder(item)) {
                            nameView(for: item)
                        }
                        .buttonStyle(.plain)
                    } else {
                        HStack {
                            nameView(for: item)
                            downloadedBadge(for: item)
                        }
                    }
                }

                TableColumn("Last Modified", value: \.sortableDate) { item in
                    Text(item.modifiedText).foregroundStyle(.secondary)
                }

                TableColumn("Size", value: \.sortableSize) { item in
                    Text(item.sizeText).foregroundStyle(.secondary)
                }

                if source == .recent {
                    TableColumn("Last Opened or Edited") { item in
                        Text(item.activityText ?? "").foregroundStyle(.secondary)
                    }
                }

                if source == .sharedWithMe {
                    TableColumn("Shared as") { item in
                        Text(item.sharedRole.map(SharingFormat.humanizeRole) ?? "").foregroundStyle(.secondary)
                    }
                }
            }
            .alternatingRowBackgrounds(viewModel.items.isEmpty ? .disabled : .enabled)
            .contextMenu(forSelectionType: String.self) { ids in
                contextMenuOptions(for: ids)
            } primaryAction: { ids in
                // Double click. Folders open with a click already.
                if ids.count == 1, let item = ids.first.flatMap(viewModel.item(id:)), !item.isFolder { open(item) }
            }
            .onKeyPress(.space) {
                guard selection.count == 1, let item = selection.first.flatMap(viewModel.item(id:)), !item.isFolder else { return .ignored }
                open(item)
                return .handled
            }
            .overlay(alignment: .bottom) { loadMoreView }
        }
        #else
        List(selection: $selection) {
            if viewModel.isOffline, !viewModel.items.isEmpty {
                OfflineNotice()
                    .listRowSeparator(.hidden)
                    .listRowBackground(Color.clear)
                    .selectionDisabled()
            }
            ForEach(sortedItems) { item in
                Group {
                    if item.isFolder {
                        NavigationLink(value: SidebarSelection.folder(item)) {
                            iosRowView(for: item)
                        }
                    } else {
                        Button {
                            open(item)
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
                // A full swipe would delete, which is too easy to do by accident.
                .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                    if item.canTrash {
                        // Not a destructive role: that removes the row before the user confirmed.
                        Button {
                            trashing = [item]
                        } label: {
                            Label("Delete", systemImage: "trash")
                        }
                        .tint(.red)
                    }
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
            ProcessingBadge(entry: item).layoutPriority(1)
            TagBadge(tag: item.confidentiality).layoutPriority(1)
        }
    }

    #if os(iOS)
    private func iosRowView(for item: DriveEntry) -> some View {
        EntryRow(entry: item) {
            HStack(spacing: 4) {
                downloadedBadge(for: item)
                Text(subtitle(for: item))
            }
        }
    }

    private func subtitle(for item: DriveEntry) -> String {
        [item.activityText ?? item.modifiedText, item.isFolder ? nil : item.sizeText, item.sharedRole.map(SharingFormat.humanizeRole)]
            .compactMap { $0 }.joined(separator: " • ")
    }
    #endif

    @ViewBuilder
    private func downloadedBadge(for item: DriveEntry) -> some View {
        if isOnThisDevice(item) {
            Image(systemName: "arrow.down.circle.fill")
                .imageScale(.small)
                .foregroundStyle(.secondary)
                .accessibilityLabel("Downloaded")
                .help("On this device")
        }
    }

    // MARK: - Actions

    private func isOnThisDevice(_ item: DriveEntry) -> Bool {
        !item.isFolder && (isInFinder || source == .recent) && store.localFiles.downloaded.contains(item.id)
    }

    private func open(_ item: DriveEntry) {
        guard let context = store.transferContext, item.capabilities.can(Capability.download) else {
            sheet = .info(item)
            return
        }
        previewer.open(item, isInFinder: isInFinder || isOnThisDevice(item), localFiles: store.localFiles, context: context)
        guard let service else { return }
        Task {
            await service.noteOpened(fileId: item.id)
            if source == .recent { await reread() }
        }
    }

    private func setColor(_ color: ItemColor?, of folders: [DriveEntry]) {
        guard let service else { return }
        Task {
            do {
                for folder in folders { try await service.setColor(color, ofFolder: folder.id) }
            } catch {
                actionError = error.localizedDescription
            }
            await refresh()
        }
    }

    private func trash(_ items: [DriveEntry]) {
        guard let service else { return }
        Task {
            var failed: Error?
            do { try await service.trash(ids: items.map(\.id)) } catch { failed = error }
            selection.subtract(items.map(\.id))
            actionError = failed?.localizedDescription
            await refresh()
        }
    }

    private func removeDownloads(_ items: [DriveEntry]) {
        Task {
            for item in items {
                do {
                    try await store.localFiles.removeDownload(id: item.id)
                } catch {
                    actionError = "“\(item.name)” couldn't be removed from this device. It may be open, or have changes that aren't uploaded yet."
                }
            }
        }
    }

    // MARK: - Context menu

    /// How items look and how confidential they are.
    @ViewBuilder
    private func labelActions(for items: [DriveEntry]) -> some View {
        if !items.isEmpty, items.allSatisfy(\.canColor) {
            FolderColorMenu(folders: items) { setColor($0, of: items) }
        }
        if items.count == 1, drives.hasTags, items[0].capabilities.can(Capability.edit) {
            Button("Confidentiality…", systemImage: "exclamationmark.shield") { sheet = .confidentiality(items[0]) }
        }
    }

    /// What can be done with any number of items.
    @ViewBuilder
    private func fileActions(for items: [DriveEntry]) -> some View {
        let files = items.filter { !$0.isFolder }
        if items.allSatisfy({ $0.capabilities.can(Capability.download) }) {
            // Finder and Files download a folder's files as they are opened, so only files can be downloaded here.
            if isInFinder, files.count == items.count, let context = store.transferContext {
                let here = files.filter(isOnThisDevice)
                if here.count < files.count {
                    Button("Download", systemImage: "arrow.down.circle") {
                        store.transfers.download(files.filter { !isOnThisDevice($0) }, with: store.localFiles, in: context)
                    }
                }
                if !here.isEmpty {
                    Button("Remove Download", systemImage: "xmark.circle") { removeDownloads(here) }
                }
            }
            Button("Save a Copy…", systemImage: "square.and.arrow.down") {
                saving = items
                isPickingSaveFolder = true
            }
            Divider()
        }
        if !viewModel.path.isEmpty, items.allSatisfy({ $0.capabilities.can(Capability.move) }) {
            Button("Move…", systemImage: "folder") { sheet = .move(items) }
        }
        // The server can only copy files.
        if files.count == items.count, items.allSatisfy({ $0.capabilities.can(Capability.download) }) {
            Button("Make a Copy…", systemImage: "doc.on.doc") { sheet = .copy(items) }
        }
        if !items.isEmpty, items.allSatisfy(\.canTrash) {
            Divider()
            Button("Delete…", systemImage: "trash", role: .destructive) { trashing = items }
        }
    }

    @ViewBuilder
    private func contextMenuOptions(for ids: Set<String>) -> some View {
        if ids.count == 1, let id = ids.first, let item = viewModel.item(id: id) {
            if !item.isFolder, item.capabilities.can(Capability.download) {
                Button("Open", systemImage: "eye") { open(item) }
            }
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
            if !item.isFolder {
                Button("Version History", systemImage: "clock.arrow.circlepath") { sheet = .versions(item) }
            }
            if item.capabilities.can(Capability.edit) {
                Button {
                    sheet = .rename(item)
                } label: {
                    Label("Rename…", systemImage: "pencil")
                }
            }
            labelActions(for: [item])
            Divider()
            fileActions(for: [item])
        } else if ids.isEmpty {
            ForEach(addActions) { $0.button }
        } else {
            let items = ids.compactMap(viewModel.item(id:))
            labelActions(for: items)
            fileActions(for: items)
        }
    }
}
