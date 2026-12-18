import PlatriumCore
import SwiftUI

/// Picks the folder to move or copy items into, then does it.
struct FolderPickerSheet: View {
    enum Purpose { case move, copy }
    typealias Folder = DriveEntryDetails.Folder

    let purpose: Purpose
    let items: [DriveEntry]
    let service: DriveService
    let onDone: () async -> Void
    @Environment(\.dismiss) private var dismiss
    /// Where to begin: the folders from the drive down to the one on screen. Moving can't leave
    /// the drive, so it can't go above the first. Empty starts at the list of drives.
    private let top: Folder?
    @State private var path: [Folder]

    init(purpose: Purpose, items: [DriveEntry], startingAt folders: [Folder], service: DriveService, onDone: @escaping () async -> Void) {
        self.purpose = purpose
        self.items = items
        self.service = service
        self.onDone = onDone
        top = purpose == .move ? folders.first : nil
        _path = State(initialValue: purpose == .move ? Array(folders.dropFirst()) : folders)
    }

    var body: some View {
        NavigationStack(path: $path) {
            level(top).navigationDestination(for: Folder.self) { level($0) }
        }
        #if os(macOS)
        .frame(width: 460, height: 440)
        #endif
    }

    private func level(_ folder: Folder?) -> some View {
        FolderPickerLevel(purpose: purpose, items: items, folder: folder, service: service, onDone: onDone, close: { dismiss() })
    }
}

/// The folders inside one folder, or the drives.
private struct FolderPickerLevel: View {
    let purpose: FolderPickerSheet.Purpose
    let items: [DriveEntry]
    let folder: DriveEntryDetails.Folder?
    let service: DriveService
    let onDone: () async -> Void
    /// Closes the sheet; `dismiss` in here would only go back one folder.
    let close: () -> Void

    @State private var entries: [DriveEntry]?
    @State private var canAdd = false
    @State private var isWorking = false
    @State private var isNamingFolder = false
    @State private var errorMessage: String?

    private var folders: [DriveEntry] {
        (entries ?? []).filter(\.isFolder).sorted { $0.name.localizedStandardCompare($1.name) == .orderedAscending }
    }
    private var movingIds: Set<String> { purpose == .move ? Set(items.map(\.id)) : [] }
    private var isAllowed: Bool {
        guard let folder, canAdd, entries != nil, !isWorking else { return false }
        // Moving something to where it already is does nothing.
        return purpose == .copy || !items.allSatisfy { $0.parentId == folder.id }
    }

    var body: some View {
        List {
            if let errorMessage {
                Label(errorMessage, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
            }
            ForEach(folders) { entry in
                NavigationLink(value: DriveEntryDetails.Folder(id: entry.id, name: entry.name)) {
                    Label(entry.name, systemImage: folder == nil ? "externaldrive" : "folder")
                }
                // A folder can't go into itself.
                .disabled(movingIds.contains(entry.id))
            }
        }
        .overlay {
            if entries == nil, errorMessage == nil {
                ProgressView()
            } else if folders.isEmpty, errorMessage == nil {
                ContentUnavailableView("No Folders Here", systemImage: "folder")
            }
        }
        .disabled(isWorking)
        .navigationTitle(folder?.name ?? "Choose a Drive")
        #if os(iOS)
        .navigationBarTitleDisplayMode(.inline)
        #endif
        .interactiveDismissDisabled(isWorking)
        .toolbar {
            ToolbarItem(placement: .cancellationAction) {
                Button("Cancel") { close() }.disabled(isWorking)
            }
            if canAdd {
                ToolbarItem(placement: .automatic) {
                    Button("New Folder", systemImage: "folder.badge.plus") { isNamingFolder = true }.disabled(isWorking)
                }
            }
            ToolbarItem(placement: .confirmationAction) {
                if isWorking {
                    ProgressView().controlSize(.small)
                } else {
                    Button(purpose == .move ? "Move Here" : "Copy Here", action: perform).disabled(!isAllowed)
                }
            }
        }
        .sheet(isPresented: $isNamingFolder) {
            NamePromptSheet(title: "New Folder", actionTitle: "Create") { name in
                guard let folder else { return }
                try await service.createFolder(parentId: folder.id, name: name)
                await load()
            }
        }
        .task { await load() }
    }

    private func load() async {
        do {
            if let folder {
                async let details = service.details(id: folder.id)
                let listed = try await service.allEntries(inFolder: folder.id)
                canAdd = try await details.entry.capabilities.can(Capability.create)
                entries = listed
            } else {
                entries = try await service.driveRoots()
            }
            errorMessage = nil
        } catch is CancellationError {
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func perform() {
        guard let folder, isAllowed else { return }
        isWorking = true
        errorMessage = nil
        Task {
            var taken = Set((entries ?? []).map(\.name))
            var failures: [String] = []
            for item in items where !(purpose == .move && item.parentId == folder.id) {
                do {
                    switch purpose {
                    case .move:
                        try await service.move(id: item.id, to: folder.id)
                    case .copy:
                        let name = taken.contains(item.name) ? DriveName.copy(of: item.name, avoiding: taken) : item.name
                        try await service.copyFile(id: item.id, to: folder.id, name: name)
                        taken.insert(name)
                    }
                } catch {
                    failures.append("\(item.name): \(error.localizedDescription)")
                }
            }
            await onDone()
            isWorking = false
            if failures.isEmpty { close() } else { errorMessage = failures.joined(separator: "\n") }
        }
    }
}
