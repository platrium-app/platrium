import PlatriumCore
import PlatriumGraphQL
import SwiftUI
import Apollo

typealias DriveNode = PlatriumGraphQL.GetDrivesListQuery.Data.DriveNode

extension DriveNode {
    var storage: DriveStorage? { (driveMetadata?.fragments.driveStorageFields).map(DriveStorage.init) }
}

// MARK: - ViewModel

@MainActor
@Observable
final class DrivesViewModel {
    private(set) var privateDrives: [DriveNode] = []
    private(set) var sharedDrives: [DriveNode] = []
    /// The names of the user and their organization.
    private(set) var me: PlatriumGraphQL.GetDrivesListQuery.Data.Me?
    private(set) var isLoading = true
    private(set) var errorMessage: String?
    private(set) var canCreateSharedDrive = false
    /// Whether the organization has confidentiality tags to choose from.
    private(set) var hasTags = false
    /// Goes up when a drive has more room than before.
    private(set) var storageFreed = 0
    /// Shows the "New Shared Drive" sheet, which several places can ask for.
    var isCreatingSharedDrive = false

    var ids: [String] { (privateDrives + sharedDrives).map(\.id) }
    func contains(driveId: String) -> Bool { ids.contains(driveId) }

    /// The top folder of a drive.
    func root(driveId: String) -> DriveEntry? {
        (privateDrives + sharedDrives).first { $0.id == driveId }.map {
            DriveEntry(id: $0.id, parentId: nil, name: $0.name, isFolder: true, capabilities: $0.myCapabilities)
        }
    }

    /// Bumped by every load, so another account's late answer is dropped.
    private var generation = 0

    /// Starts over for an account.
    func load(apollo: ApolloClient) async {
        privateDrives = []
        sharedDrives = []
        me = nil
        errorMessage = nil
        canCreateSharedDrive = false
        hasTags = false
        isLoading = true
        generation += 1
        let mine = generation
        // Show the last drives while the new ones are on their way.
        if let saved = try? await apollo.saved(PlatriumGraphQL.GetDrivesListQuery()), mine == generation {
            show(saved)
            isLoading = false
        }
        guard mine == generation else { return }
        await refresh(apollo: apollo)
    }

    private func show(_ data: PlatriumGraphQL.GetDrivesListQuery.Data) {
        let before = Dictionary(uniqueKeysWithValues: (privateDrives + sharedDrives).map { ($0.id, $0.storage) })
        if data.driveNodes.contains(where: { drive in
            guard let now = drive.storage, let old = before[drive.id] ?? nil else { return false }
            return now.hasMoreRoom(than: old)
        }) { storageFreed += 1 }
        me = data.me
        privateDrives = data.driveNodes.filter { $0.driveMetadata?.driveType.value == .private }
        sharedDrives = data.driveNodes.filter { $0.driveMetadata?.driveType.value == .shared }
    }

    /// Reads the drives again, keeping the old list on screen meanwhile.
    func refresh(apollo: ApolloClient) async {
        generation += 1
        let mine = generation
        async let mayCreate = try? DriveService(apollo: apollo).canCreateSharedDrive()
        async let tags = try? DriveService(apollo: apollo).confidentialityTags()
        do {
            let data = try await apollo.read(PlatriumGraphQL.GetDrivesListQuery())
            let allowed = await mayCreate ?? false
            let hasTags = await tags.map { !$0.isEmpty } ?? self.hasTags
            guard mine == generation else { return }
            canCreateSharedDrive = allowed
            self.hasTags = hasTags
            show(data)
            errorMessage = nil
        } catch {
            guard mine == generation, !(error is CancellationError) else { return }
            errorMessage = error.localizedDescription
        }
        isLoading = false
    }

    /// Reads only the drives again, for how full they are.
    func refreshStorage(apollo: ApolloClient) async {
        let mine = generation
        guard let data = try? await apollo.read(PlatriumGraphQL.GetDrivesListQuery()), mine == generation else { return }
        show(data)
    }

    /// Looks again whether there are tags, since an administrator can add the first one at any time.
    func refreshTags(apollo: ApolloClient) async {
        let mine = generation
        guard let tags = try? await DriveService(apollo: apollo).confidentialityTags(), mine == generation else { return }
        hasTags = !tags.isEmpty
    }
}

struct DrivesMenuListView: View {
    let viewModel: DrivesViewModel

    @State private var isSharedDrivesExpanded: Bool = true

    var body: some View {
        Group {
            if viewModel.isLoading {
                HStack(spacing: 8) {
                    ProgressView()
                        .controlSize(.small)
                    Text("Loading drives...")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                }
                .padding(.vertical, 4)
            } else if viewModel.errorMessage != nil, viewModel.privateDrives.isEmpty, viewModel.sharedDrives.isEmpty {
                HStack(spacing: 6) {
                    Image(systemName: "exclamationmark.triangle")
                        .foregroundStyle(.red)
                    Text("Failed to load drives")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            } else {
                // Private Drives (shown directly in the list)
                ForEach(viewModel.privatePlaces) { $0.link }

                // Shared Drives (collapsible, always shown)
                #if os(macOS)
                HStack {
                    Place.sharedDrives.label
                    Spacer()
                    Button {
                        withAnimation {
                            isSharedDrivesExpanded.toggle()
                        }
                    } label: {
                        Image(systemName: isSharedDrivesExpanded ? "chevron.down" : "chevron.right")
                            .font(.caption2)
                            .foregroundStyle(.tertiary)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                }
                // The row itself is the selection: a link nested in a row with
                // other views is highlighted when clicked but selects nothing.
                .tag(Place.sharedDrives.selection)

                if isSharedDrivesExpanded {
                    ForEach(viewModel.sharedPlaces) { $0.link.padding(.leading, 8) }
                }
                #else
                DisclosureGroup(isExpanded: $isSharedDrivesExpanded) {
                    ForEach(viewModel.sharedPlaces) { $0.link }
                } label: {
                    Place.sharedDrives.link
                }
                #endif
            }
        }
    }
}

// MARK: - Preview

#Preview {
    List {
        DrivesMenuListView(viewModel: DrivesViewModel())
    }
}
