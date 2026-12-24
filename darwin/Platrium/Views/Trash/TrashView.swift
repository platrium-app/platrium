import PlatriumCore
import PlatriumGraphQL
import SwiftUI

/// What was deleted, one drive at a time, and the way to get it back.
struct TrashView: View {
    @Environment(AccountStore.self) private var store
    @Environment(DrivesViewModel.self) private var drives

    #if os(iOS)
    @State private var editMode: EditMode = .inactive
    #endif
    @State private var chosenDrive: String?
    @State private var items: [TrashedEntry] = []
    @State private var selection = Set<String>()
    @State private var isLoading = true
    @State private var loadError: String?
    @State private var actionError: String?
    /// What to delete for good once the user confirmed it.
    @State private var deleting: [TrashedEntry] = []
    /// Restoring or deleting, which takes a while for many items.
    @State private var isWorking = false
    /// The drive `items` belongs to, so an answer for another one is dropped.
    @State private var shownDrive: String?

    private var service: DriveService? { store.apollo.map { DriveService(apollo: $0) } }
    private var places: [(id: String, name: String)] {
        (drives.privateDrives + drives.sharedDrives).map { ($0.id, $0.name) }
    }
    private var driveId: String? {
        places.contains { $0.id == chosenDrive } ? chosenDrive : places.first?.id
    }

    var body: some View {
        // Always there, for the toolbar's sake: see FolderDetailView.
        list
        .overlay {
            if isLoading {
                ProgressView("Loading…")
            } else if let loadError, items.isEmpty {
                ContentUnavailableView {
                    Label("Couldn't Load the Trash", systemImage: "exclamationmark.triangle")
                } description: {
                    Text(loadError)
                } actions: {
                    Button("Try Again") { Task { await load() } }
                }
            } else if items.isEmpty {
                ContentUnavailableView(
                    "The Trash Is Empty", systemImage: "trash",
                    description: Text("Files and folders deleted from this drive appear here.")
                )
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .navigationTitle(title)
        .toolbar { toolbarContent }
        #if os(iOS)
        .modifier(Subtitle(text: driveName))
        .navigationBarBackButtonHidden(editMode.isEditing)
        // The actions take its place.
        .toolbar(editMode.isEditing ? .hidden : .automatic, for: .tabBar)
        #endif
        .alert("Something Went Wrong", isPresented: Binding(get: { actionError != nil }, set: { if !$0 { actionError = nil } })) {
        } message: {
            Text(actionError ?? "")
        }
        .confirmationDialog(
            deleting.count == 1 ? "Delete “\(deleting[0].entry.name)” forever?" : "Delete \(deleting.count) items forever?",
            isPresented: Binding(get: { !deleting.isEmpty }, set: { if !$0 { deleting = [] } }),
            titleVisibility: .visible, presenting: deleting
        ) { chosen in
            Button("Delete Forever", role: .destructive) { perform(on: chosen) { try await $0.deleteForever(ids: $1) } }
        } message: { _ in
            Text("This can't be undone. Everything inside a folder is deleted with it.")
        }
        .onReceive(store.changes) { _ in Task { await load() } }
        .task(id: [driveId ?? "", store.activeAccount?.id ?? "", String(drives.isLoading)]) {
            if shownDrive != driveId {
                items = []
                stopSelecting()
                isLoading = true
            }
            await load()
        }
    }

    // MARK: - Toolbar

    private var selected: [TrashedEntry] { items.filter { selection.contains($0.id) } }

    @ToolbarContentBuilder
    private var toolbarContent: some ToolbarContent {
        #if os(iOS)
        if editMode.isEditing {
            ToolbarItem(placement: .topBarLeading) {
                let all = selection.count == items.count
                Button(all ? "Deselect All" : "Select All") { selection = all ? [] : Set(items.map(\.id)) }
            }
            ToolbarItem(placement: .confirmationAction) {
                Button("Done") { withAnimation { stopSelecting() } }
            }
            ToolbarItemGroup(placement: .bottomBar) {
                Group {
                    restoreButton(selected)
                    Spacer()
                    if canDelete(selected) {
                        deleteButton(selected, role: .destructive).tint(.red)
                    }
                }
                .labelStyle(.titleOnly)
                .disabled(selection.isEmpty || isWorking)
            }
        } else {
            drivePicker
            if !items.isEmpty {
                ToolbarItem(placement: .primaryAction) {
                    Button("Select") { withAnimation { editMode = .active } }.disabled(isWorking)
                }
            }
        }
        #else
        drivePicker
        ToolbarItemGroup(placement: .primaryAction) {
            actions(for: selected).disabled(selection.isEmpty || isWorking)
        }
        #endif
    }

    @ToolbarContentBuilder
    private var drivePicker: some ToolbarContent {
        if places.count > 1 {
            ToolbarItem(placement: .primaryAction) {
                #if os(iOS)
                // Only an icon, since names can be too long for here. The subtitle has the name.
                Menu("Choose a Drive", systemImage: "externaldrive") { choice(.inline) }
                    .accessibilityValue(driveName ?? "")
                #else
                choice(.menu)
                #endif
            }
        }
    }

    private func choice(_ style: some PickerStyle) -> some View {
        Picker("Drive", selection: Binding(get: { driveId }, set: { chosenDrive = $0 })) {
            ForEach(places, id: \.id) { Text($0.name).tag(Optional($0.id)) }
        }
        .pickerStyle(style)
    }

    /// The drive on screen, if there are others to choose from.
    private var driveName: String? {
        places.count > 1 ? places.first { $0.id == driveId }?.name : nil
    }

    private var title: String {
        #if os(iOS)
        if editMode.isEditing { return selection.isEmpty ? "Select Items" : "\(selection.count) Selected" }
        // Subtitles came with iOS 26.
        if #unavailable(iOS 26), let driveName { return "Trash – \(driveName)" }
        #endif
        return "Trash"
    }

    private func stopSelecting() {
        selection = []
        #if os(iOS)
        editMode = .inactive
        #endif
    }

    /// What can be done to one or several items, wherever it is offered.
    @ViewBuilder
    private func actions(for chosen: [TrashedEntry]) -> some View {
        restoreButton(chosen)
        if canDelete(chosen) {
            deleteButton(chosen, role: .destructive)
        }
    }

    // MARK: - Content

    private var list: some View {
        List(selection: $selection) {
            ForEach(items) { item in
                TrashRow(item: item)
                .swipeActions(edge: .leading) { restoreButton([item]).tint(.blue) }
                .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                    // Not a destructive role: that removes the row before the user confirmed.
                    if canDelete([item]) { deleteButton([item]).tint(.red) }
                }
            }
        }
        .contextMenu(forSelectionType: String.self) { ids in
            let chosen = items.filter { ids.contains($0.id) }
            if !chosen.isEmpty { actions(for: chosen) }
        }
        .refreshable { await load() }
        #if os(iOS)
        .environment(\.editMode, $editMode)
        #endif
        .disabled(isWorking)
    }

    private func restoreButton(_ chosen: [TrashedEntry]) -> some View {
        Button("Restore", systemImage: "arrow.uturn.backward") {
            perform(on: chosen) { try await $0.restore(ids: $1) }
        }
    }

    private func deleteButton(_ chosen: [TrashedEntry], role: ButtonRole? = nil) -> some View {
        Button("Delete Forever…", systemImage: "trash.slash", role: role) { deleting = chosen }
    }

    /// Only some roles may delete for good. The rest can still restore.
    private func canDelete(_ chosen: [TrashedEntry]) -> Bool {
        chosen.allSatisfy { $0.entry.capabilities.can(Capability.delete) }
    }

    // MARK: - Actions

    private func load() async {
        guard let service, let driveId else {
            // The list of drives may still be on its way.
            isLoading = drives.isLoading
            return
        }
        do {
            let loaded = try await service.trash(inDrive: driveId)
            guard driveId == self.driveId, !Task.isCancelled else { return }
            items = loaded
            selection.formIntersection(loaded.map(\.id))
            if loaded.isEmpty { stopSelecting() }
            loadError = nil
        } catch {
            guard driveId == self.driveId, !Task.isCancelled else { return }
            loadError = error.localizedDescription
        }
        shownDrive = driveId
        isLoading = false
    }

    private func perform(on chosen: [TrashedEntry], _ action: @escaping (DriveService, [String]) async throws -> Void) {
        guard let service, !isWorking else { return }
        isWorking = true
        Task {
            defer { isWorking = false }
            var failed: Error?
            do { try await action(service, chosen.map(\.id)) } catch { failed = error }
            actionError = failed?.localizedDescription
            store.filesChanged()
            stopSelecting()
            await load()
        }
    }
}

#if os(iOS)
private struct Subtitle: ViewModifier {
    let text: String?

    func body(content: Content) -> some View {
        if #available(iOS 26, *) {
            content.navigationSubtitle(text ?? "")
        } else {
            content
        }
    }
}
#endif

private struct TrashRow: View {
    let item: TrashedEntry
    /// Increased on the accent color of a selected row, where red can't be read.
    @Environment(\.backgroundProminence) private var prominence

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: item.entry.systemImage)
                .font(.title2)
                .foregroundStyle(item.entry.tint)
                .frame(width: 30)
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(item.entry.name).lineLimit(1)
                    TagBadge(tag: item.entry.confidentiality).layoutPriority(1)
                }
                HStack(spacing: 4) {
                    if let trashedAt = item.trashedAt {
                        Text("Deleted \(trashedAt.formatted(date: .abbreviated, time: .omitted)) •")
                    }
                    if let timeLeft = item.timeLeft() {
                        Text(timeLeft)
                            .foregroundStyle(prominence == .increased ? AnyShapeStyle(.secondary) : AnyShapeStyle(.red))
                    }
                }
                .font(.caption)
                .foregroundStyle(.secondary)
                .lineLimit(1)
            }
        }
    }
}
