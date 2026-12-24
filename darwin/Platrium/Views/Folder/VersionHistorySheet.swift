import PlatriumCore
import SwiftUI

/// Every saved version of a file, and what can be done with each.
struct VersionHistorySheet: View {
    @Environment(\.dismiss) private var dismiss

    let file: DriveEntry
    let service: DriveService
    /// Runs after the file changed, as restoring a version does.
    let onChange: () async -> Void

    @State private var versions: [FileVersion]?
    @State private var loadError: String?
    @State private var actionError: String?
    @State private var renaming: FileVersion?
    /// What to delete once the user confirmed it.
    @State private var deleting: FileVersion?
    @State private var isWorking = false

    private var canEdit: Bool { file.capabilities.can(Capability.edit) }
    private var canDelete: Bool { file.capabilities.can(Capability.delete) }

    var body: some View {
        NavigationStack {
            Group {
                if let versions {
                    list(of: versions)
                } else if let loadError {
                    ContentUnavailableView {
                        Label("Couldn't Load the Versions", systemImage: "exclamationmark.triangle")
                    } description: {
                        Text(loadError)
                    } actions: {
                        Button("Try Again") { Task { await load() } }
                    }
                } else {
                    ProgressView("Loading…")
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .navigationTitle("Version History")
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
        }
        #if os(macOS)
        .frame(width: 440, height: 520)
        #else
        .presentationDetents([.medium, .large])
        #endif
        .task { await load() }
        .sheet(item: $renaming) { version in
            NamePromptSheet(
                title: "Rename Version", actionTitle: "Rename", placeholder: "Version Name",
                initialName: version.name ?? "", allowsEmpty: true
            ) { name in
                try await service.renameVersion(version.id, ofFile: file.id, to: name)
                await load()
            }
        }
        .confirmationDialog(
            "Delete This Version?", isPresented: Binding(get: { deleting != nil }, set: { if !$0 { deleting = nil } }),
            titleVisibility: .visible, presenting: deleting
        ) { version in
            Button("Delete", role: .destructive) {
                perform { try await service.deleteVersion(version.id, ofFile: file.id) }
            }
        } message: { version in
            Text("“\(version.title)” is deleted for good. The file and its other versions stay.")
        }
        .alert("Something Went Wrong", isPresented: Binding(get: { actionError != nil }, set: { if !$0 { actionError = nil } })) {
        } message: {
            Text(actionError ?? "")
        }
    }

    private func list(of versions: [FileVersion]) -> some View {
        List {
            Section(file.name) {
                ForEach(versions) { version in
                    row(for: version)
                }
            }
            .textCase(nil)
        }
        .refreshable { await load() }
        .disabled(isWorking)
    }

    private func row(for version: FileVersion) -> some View {
        HStack(spacing: 12) {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    Text(version.title).lineLimit(1)
                    if version.isCurrent {
                        Text("Current")
                            .font(.caption2.weight(.medium))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(.quaternary, in: .capsule)
                            .fixedSize()
                    }
                }
                Text(version.subtitle)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                if version.isReplacedUnseen {
                    Label("The next save didn't include these changes", systemImage: "exclamationmark.triangle")
                        .font(.caption)
                        .foregroundStyle(.orange)
                }
            }
            Spacer(minLength: 0)
            if canEdit || (canDelete && !version.isCurrent) {
                Menu {
                    actions(for: version)
                } label: {
                    Label("Options for \(version.title)", systemImage: "ellipsis")
                        .labelStyle(.iconOnly)
                        .frame(minWidth: 28, minHeight: 28)
                        .contentShape(Rectangle())
                }
                .menuIndicator(.hidden)
                .buttonStyle(.borderless)
                .fixedSize()
            }
        }
        .contextMenu { actions(for: version) }
    }

    @ViewBuilder
    private func actions(for version: FileVersion) -> some View {
        if canEdit {
            if !version.isCurrent {
                Button("Restore", systemImage: "arrow.uturn.backward") {
                    perform { try await service.restoreVersion(version.id, ofFile: file.id) }
                }
            }
            Button("Rename…", systemImage: "pencil") { renaming = version }
        }
        if canDelete, !version.isCurrent {
            Button("Delete…", systemImage: "trash", role: .destructive) { deleting = version }
        }
    }

    private func load() async {
        do {
            versions = try await service.versions(ofFile: file.id)
            loadError = nil
        } catch is CancellationError {
        } catch {
            // The list stays if it is there already.
            if versions == nil { loadError = error.localizedDescription } else { actionError = error.localizedDescription }
        }
    }

    private func perform(_ action: @escaping () async throws -> Void) {
        guard !isWorking else { return }
        isWorking = true
        Task {
            defer { isWorking = false }
            do {
                try await action()
            } catch {
                actionError = error.localizedDescription
                return
            }
            await load()
            await onChange()
        }
    }
}

private extension FileVersion {
    var dateText: String { createdAt?.formatted(date: .abbreviated, time: .shortened) ?? "Unknown Date" }
    var title: String { name ?? dateText }
    var subtitle: String {
        [name == nil ? nil : dateText, size.formatted(.byteCount(style: .file))].compactMap { $0 }.joined(separator: " • ")
    }
}
