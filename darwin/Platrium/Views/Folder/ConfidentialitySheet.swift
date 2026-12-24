import PlatriumCore
import SwiftUI

/// Chooses how confidential a file, folder or drive is.
struct ConfidentialitySheet: View {
    @Environment(\.dismiss) private var dismiss

    let entry: DriveEntry
    let service: DriveService
    let onDone: () async -> Void

    @State private var tags: [ConfidentialityTag] = []
    @State private var chosen: String?
    @State private var isLoading = true
    @State private var isSaving = false
    @State private var errorMessage: String?

    /// More than its own tag says, so it comes from a folder above.
    private var inherited: ConfidentialityTag? {
        tags.level(entry.confidentiality?.id) > tags.level(entry.ownTagId) ? entry.confidentiality : nil
    }

    var body: some View {
        NavigationStack {
            Form {
                if let inherited {
                    Section {
                        HStack {
                            Text("Counts as")
                            TagBadge(tag: inherited)
                            Text("because of the folder it is in.")
                        }
                        .foregroundStyle(.secondary)
                    }
                }
                Section {
                    if isLoading {
                        ProgressView()
                    } else {
                        row(nil)
                        ForEach(tags) { row($0) }
                    }
                } footer: {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(entry.isFolder ? "Everything inside is at least as confidential." : "Tells others how to treat this file.")
                        if entry.ownTagId != nil, !entry.capabilities.can(Capability.manage) {
                            Text("Only someone who manages this item can make it less confidential.")
                        }
                    }
                }
                if let errorMessage {
                    Label(errorMessage, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
                }
            }
            .formStyle(.grouped)
            .disabled(isSaving)
            .navigationTitle("Confidentiality")
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save", action: save).disabled(isSaving || chosen == entry.ownTagId)
                }
            }
        }
        #if os(macOS)
        .frame(width: 420, height: 400)
        #else
        .presentationDetents([.medium, .large])
        #endif
        .task {
            chosen = entry.ownTagId
            do { tags = try await service.confidentialityTags() } catch { errorMessage = error.localizedDescription }
            isLoading = false
        }
    }

    private func row(_ tag: ConfidentialityTag?) -> some View {
        Button {
            chosen = tag?.id
        } label: {
            HStack {
                VStack(alignment: .leading, spacing: 4) {
                    if let tag {
                        TagBadge(tag: tag)
                        if !tag.details.isEmpty {
                            Text(tag.details).font(.caption).foregroundStyle(.secondary)
                        }
                    } else {
                        Text("None")
                    }
                }
                Spacer()
                if chosen == tag?.id {
                    Image(systemName: "checkmark").foregroundStyle(.tint)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(chosen == tag?.id ? .isSelected : [])
        .disabled(tag?.id != entry.ownTagId && !tags.mayChange(from: entry.ownTagId, to: tag?.id, with: entry.capabilities))
    }

    private func save() {
        isSaving = true
        errorMessage = nil
        Task {
            do {
                try await service.setConfidentiality(chosen, of: entry.id)
                dismiss()
                await onDone()
            } catch {
                errorMessage = error.localizedDescription
            }
            isSaving = false
        }
    }
}
