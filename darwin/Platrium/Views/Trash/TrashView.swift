import PlatriumCore
import PlatriumGraphQL
import SwiftUI

/// What was deleted, one drive at a time, and the way to get it back.
struct TrashView: View {
    @Environment(AccountStore.self) private var store
    @Environment(DrivesViewModel.self) private var drives

    @State private var chosenDrive: String?
    @State private var items: [TrashedEntry] = []
    @State private var selection = Set<String>()
    @State private var isLoading = true
    @State private var loadError: String?
    @State private var actionError: String?
    /// What to delete for good once the user confirmed it.
    @State private var deleting: [TrashedEntry] = []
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
        Group {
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
            } else {
                list
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .navigationTitle("Trash")
        .toolbar {
            if places.count > 1 {
                ToolbarItem(placement: .primaryAction) {
                    Picker("Drive", selection: Binding(get: { driveId }, set: { chosenDrive = $0 })) {
                        ForEach(places, id: \.id) { Text($0.name).tag(Optional($0.id)) }
                    }
                    .pickerStyle(.menu)
                }
            }
        }
        .alert("Something Went Wrong", isPresented: Binding(get: { actionError != nil }, set: { if !$0 { actionError = nil } })) {
        } message: {
            Text(actionError ?? "")
        }
        .confirmationDialog(
            deleting.count == 1 ? "Delete “\(deleting[0].entry.name)” forever?" : "Delete \(deleting.count) items forever?",
            isPresented: Binding(get: { !deleting.isEmpty }, set: { if !$0 { deleting = [] } }),
            titleVisibility: .visible, presenting: deleting
        ) { chosen in
            Button("Delete Forever", role: .destructive) { perform(on: chosen) { try await $0.deleteForever(id: $1) } }
        } message: { _ in
            Text("This can't be undone. Everything inside a folder is deleted with it.")
        }
        .task(id: [driveId ?? "", store.activeAccount?.id ?? "", String(drives.isLoading)]) {
            if shownDrive != driveId {
                items = []
                selection = []
                isLoading = true
            }
            await load()
        }
    }

    private var list: some View {
        List(selection: $selection) {
            ForEach(items) { item in
                HStack(spacing: 12) {
                    Image(systemName: item.entry.systemImage)
                        .font(.title2)
                        .foregroundStyle(item.entry.tint)
                        .frame(width: 30)
                    VStack(alignment: .leading, spacing: 4) {
                        Text(item.entry.name).lineLimit(1)
                        Text(subtitle(for: item)).font(.caption).foregroundStyle(.secondary)
                    }
                }
                .swipeActions(edge: .leading) { restoreButton([item]).tint(.blue) }
                .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                    // Not a destructive role: that removes the row before the user confirmed.
                    if canDelete([item]) { deleteButton([item]).tint(.red) }
                }
            }
        }
        .contextMenu(forSelectionType: String.self) { ids in
            let chosen = items.filter { ids.contains($0.id) }
            if !chosen.isEmpty {
                restoreButton(chosen)
                if canDelete(chosen) { deleteButton(chosen) }
            }
        }
        .refreshable { await load() }
    }

    private func restoreButton(_ chosen: [TrashedEntry]) -> some View {
        Button("Restore", systemImage: "arrow.uturn.backward") {
            perform(on: chosen) { try await $0.restore(id: $1) }
        }
    }

    private func deleteButton(_ chosen: [TrashedEntry]) -> some View {
        Button("Delete Forever…", systemImage: "trash.slash") { deleting = chosen }
    }

    /// Only some roles may delete for good. The rest can still restore.
    private func canDelete(_ chosen: [TrashedEntry]) -> Bool {
        chosen.allSatisfy { $0.entry.capabilities.can(Capability.delete) }
    }

    private func subtitle(for item: TrashedEntry) -> String {
        [
            item.trashedAt.map { "Deleted \($0.formatted(date: .abbreviated, time: .omitted))" },
            item.purgeAfter.map { "Gone for good on \($0.formatted(date: .abbreviated, time: .omitted))" },
        ].compactMap { $0 }.joined(separator: " • ")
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
            loadError = nil
        } catch {
            guard driveId == self.driveId, !Task.isCancelled else { return }
            loadError = error.localizedDescription
        }
        shownDrive = driveId
        isLoading = false
    }

    private func perform(on chosen: [TrashedEntry], _ action: @escaping (DriveService, String) async throws -> Void) {
        guard let service else { return }
        Task {
            var failed: Error?
            for item in chosen {
                do { try await action(service, item.id) } catch { failed = failed ?? error }
            }
            actionError = failed?.localizedDescription
            store.filesChanged()
            await load()
        }
    }
}
