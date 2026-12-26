import PlatriumCore
import SwiftUI

/// What the server knows about a file, folder or drive.
struct ItemInfoSheet: View {
    @Environment(\.dismiss) private var dismiss

    /// Shown right away, while the details load.
    let entry: DriveEntry
    let service: DriveService

    @State private var details: DriveEntryDetails?
    @State private var errorMessage: String?

    private var current: DriveEntry { details?.entry ?? entry }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    header
                }

                Section("General") {
                    row("Kind", current.kindText)
                    if let mimeType = current.mimeType { row("MIME Type", mimeType) }
                    if let size = current.size { row("Size", Self.sizeText(size)) }
                    if current.isProcessing { LabeledContent("Status") { ProcessingText(entry: current) {} } }
                    if let path = details?.path, !path.isEmpty { row("Where", path.map(\.name).joined(separator: " › ")) }
                    if let tag = current.confidentiality { LabeledContent("Confidentiality") { TagBadge(tag: tag) } }
                    if let role = entry.sharedRole { row("Shared as", SharingFormat.humanizeRole(role)) }
                }

                if let drive = details?.drive {
                    Section {
                        row("Drive Type", drive.isShared ? "Shared Drive" : "Private Drive")
                        row("Files, with the Trash", DriveStorage.size(drive.storage.files))
                        row("Old Versions", DriveStorage.size(drive.storage.versions))
                        LabeledContent("Limit") {
                            HStack(spacing: 8) {
                                Text(limitText(drive.storage)).textSelection(.enabled)
                                StorageRing(storage: drive.storage).accessibilityHidden(true)
                            }
                        }
                    } header: {
                        Text("Storage")
                    } footer: {
                        if drive.storage.limit != nil, !drive.storage.countsVersions { Text("Old versions don't count toward the limit.") }
                    }
                }

                Section("Dates") {
                    row("Created", Self.dateText(current.createdAt))
                    row("Modified", Self.dateText(current.updatedAt))
                }

                if let count = details?.versionCount {
                    Section("Versions") {
                        row("Saved Versions", count.formatted())
                        if let name = details?.versionName { row("Current Version", name) }
                    }
                }

                if !current.capabilities.isEmpty {
                    Section("You Can") {
                        Text(current.capabilities.map(SharingFormat.humanizeRole).formatted(.list(type: .and)))
                            .foregroundStyle(.secondary)
                    }
                }

                if let errorMessage {
                    Label(errorMessage, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
                }
            }
            .formStyle(.grouped)
            .navigationTitle("Info")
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
        .task {
            do {
                details = try await service.details(id: entry.id)
            } catch {
                errorMessage = error.localizedDescription
            }
        }
    }

    private var header: some View {
        HStack(spacing: 12) {
            Image(systemName: current.systemImage)
                .font(.largeTitle)
                .foregroundStyle(current.tint)
                .frame(width: 44)
                .accessibilityHidden(true)
            Text(current.name)
                .font(.headline)
                .lineLimit(3)
                .textSelection(.enabled)
        }
    }

    private func row(_ title: String, _ value: String) -> some View {
        LabeledContent(title) {
            Text(value).textSelection(.enabled).multilineTextAlignment(.trailing)
        }
    }

    private func limitText(_ storage: DriveStorage) -> String {
        guard let limit = storage.limit, let percent = storage.percent else { return "Unlimited" }
        return "\(DriveStorage.size(limit)), \(percent)% used"
    }

    private static func dateText(_ date: Date?) -> String {
        date?.formatted(date: .abbreviated, time: .shortened) ?? "Unknown"
    }

    /// "1.2 MB (1,234,567 bytes)"; small files need no second number.
    private static func sizeText(_ bytes: Int64) -> String {
        let short = bytes.formatted(.byteCount(style: .file))
        return bytes < 1000 ? short : "\(short) (\(bytes.formatted()) bytes)"
    }
}
