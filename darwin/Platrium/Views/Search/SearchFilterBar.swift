import PlatriumCore
import PlatriumGraphQL
import SwiftUI

extension SearchFilters.Kind {
    var name: String {
        switch self {
        case .folder: "Folders"
        case .document: "Documents"
        case .spreadsheet: "Spreadsheets"
        case .presentation: "Presentations"
        case .pdf: "PDFs"
        case .image: "Images"
        case .video: "Videos"
        case .audio: "Audio"
        }
    }
}

extension SearchFilters.Modified {
    var name: String {
        switch self {
        case .today: "Today"
        case .week: "Last 7 Days"
        case .month: "Last 30 Days"
        case .year: "This Year"
        case .lastYear: "Last Year"
        }
    }
}

/// The menus that limit a search. They scroll sideways where they don't fit.
struct SearchFilterBar: View {
    @Environment(AccountStore.self) private var store
    @Environment(DrivesViewModel.self) private var drives
    @Binding var filters: SearchFilters
    @State private var isPickingOwner = false

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                FilterMenu(name: "Type", any: "Any Type", chosen: filters.kind?.name, selection: $filters.kind) {
                    ForEach(SearchFilters.Kind.allCases) { Text($0.name).tag(Optional($0)) }
                }
                FilterMenu(name: "Modified", any: "Any Time", chosen: filters.modified?.name, selection: $filters.modified) {
                    ForEach(SearchFilters.Modified.allCases) { Text($0.name).tag(Optional($0)) }
                }
                FilterMenu(
                    name: "Where", any: "Everywhere", chosen: filters.location.map(drives.name), selection: $filters.location
                ) {
                    ForEach(locations, id: \.self) { Text(drives.name(of: $0)).tag(Optional($0)) }
                }
                ownerMenu
                if !filters.isEmpty {
                    Button("Clear") { filters = SearchFilters() }
                        .buttonStyle(.borderless)
                }
            }
            .padding(.horizontal)
            .padding(.vertical, 8)
        }
        .sheet(isPresented: $isPickingOwner) {
            if let apollo = store.apollo {
                OwnerPickerSheet(service: SharingService(apollo: apollo)) { filters.owner = $0 }
            }
        }
    }

    private var locations: [SearchFilters.Location] {
        [.myDrive, .sharedWithMe] + drives.sharedDrives.map { .drive(id: $0.id) }
    }

    private var ownerMenu: some View {
        let me = store.activeAccount?.remoteUserId
        return Menu {
            Toggle("Anyone", isOn: isOwner(nil))
            if let me { Toggle("Me", isOn: isOwner(.init(id: me, name: "Me"))) }
            if let owner = filters.owner, owner.id != me { Toggle(owner.name, isOn: isOwner(owner)) }
            Divider()
            Button("Someone Else…", systemImage: "magnifyingglass") { isPickingOwner = true }
        } label: {
            FilterLabel(name: "Owner", chosen: filters.owner?.name)
        }
        .filterStyle(isActive: filters.owner != nil)
    }

    private func isOwner(_ owner: SearchFilters.Owner?) -> Binding<Bool> {
        Binding(get: { filters.owner == owner }, set: { _ in filters.owner = owner })
    }
}

extension DrivesViewModel {
    func name(of location: SearchFilters.Location) -> String {
        switch location {
        case .myDrive: "My Drive"
        case .sharedWithMe: Place.sharedWithMe.title
        case .drive(let id): root(driveId: id)?.name ?? "Shared Drive"
        }
    }
}

private struct FilterMenu<Value: Hashable, Options: View>: View {
    let name: String
    let any: String
    let chosen: String?
    @Binding var selection: Value?
    @ViewBuilder let options: Options

    var body: some View {
        Menu {
            Picker(name, selection: $selection) {
                Text(any).tag(Value?.none)
                options
            }
            .pickerStyle(.inline)
            .labelsHidden()
        } label: {
            FilterLabel(name: name, chosen: chosen)
        }
        .filterStyle(isActive: chosen != nil)
    }
}

/// Says what was chosen.
private struct FilterLabel: View {
    let name: String
    let chosen: String?

    var body: some View {
        HStack(spacing: 4) {
            Text(chosen ?? name).lineLimit(1).frame(maxWidth: 180)
            #if os(iOS)
            // The Mac draws its own.
            Image(systemName: "chevron.down").imageScale(.small).accessibilityHidden(true)
            #endif
        }
        .fixedSize()
        .accessibilityLabel(chosen.map { "\(name): \($0)" } ?? name)
    }
}

private extension View {
    func filterStyle(isActive: Bool) -> some View {
        #if os(iOS)
        menuStyle(.button)
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .controlSize(.small)
            .tint(isActive ? .accentColor : .secondary)
            .foregroundStyle(isActive ? Color.accentColor : .primary)
        #else
        fixedSize().fontWeight(isActive ? .semibold : .regular)
        #endif
    }
}

/// Finds the person whose files to look for.
private struct OwnerPickerSheet: View {
    @Environment(\.dismiss) private var dismiss
    let service: SharingService
    let choose: (SearchFilters.Owner) -> Void

    @State private var query = ""
    @State private var people: [DirectoryPerson]?
    @State private var errorMessage: String?
    @FocusState private var isFocused: Bool

    private var text: String { query.trimmingCharacters(in: .whitespaces) }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("Name or email", text: $query, prompt: Text("Name or email"))
                        .labelsHidden()
                        .autocorrectionDisabled()
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        #endif
                        .focused($isFocused)
                }
                if let errorMessage {
                    Label(errorMessage, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
                } else if let people {
                    if people.isEmpty { Text("No one found").foregroundStyle(.secondary) }
                    ForEach(people) { person in
                        Button {
                            choose(.init(id: person.personId, name: person.name))
                            dismiss()
                        } label: {
                            PersonRow(name: person.name, detail: person.detailLine, isGroup: false)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                    }
                }
            }
            .formStyle(.grouped)
            .navigationTitle("Owner")
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
            }
        }
        #if os(macOS)
        .frame(width: 400, height: 380)
        #endif
        .onAppear { isFocused = true }
        .task(id: text) { await find() }
    }

    private func find() async {
        errorMessage = nil
        // The server wants two letters.
        guard text.count >= 2 else {
            people = nil
            return
        }
        try? await Task.sleep(for: .milliseconds(200))
        guard !Task.isCancelled else { return }
        do {
            let found = try await service.search(text)
            // Groups own nothing.
            if !Task.isCancelled { people = found.filter { !$0.isGroup } }
        } catch {
            if !Task.isCancelled { errorMessage = error.localizedDescription }
        }
    }
}
