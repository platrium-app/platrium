import PlatriumCore
import PlatriumGraphQL
import SwiftUI
import Apollo

typealias DriveNode = PlatriumGraphQL.GetDrivesListQuery.Data.DriveNode

// MARK: - ViewModel

@MainActor
@Observable
final class DrivesViewModel {
    private(set) var privateDrives: [DriveNode] = []
    private(set) var sharedDrives: [DriveNode] = []
    private(set) var isLoading = true
    private(set) var errorMessage: String?
    private(set) var canCreateSharedDrive = false
    /// Shows the "New Shared Drive" sheet, which several places can ask for.
    var isCreatingSharedDrive = false

    func contains(driveId: String) -> Bool {
        (privateDrives + sharedDrives).contains { $0.id == driveId }
    }

    /// Bumped by every load, so another account's late answer is dropped.
    private var generation = 0

    /// Starts over for an account.
    func load(apollo: ApolloClient) async {
        privateDrives = []
        sharedDrives = []
        errorMessage = nil
        canCreateSharedDrive = false
        isLoading = true
        await refresh(apollo: apollo)
    }

    /// Reads the drives again, keeping the old list on screen meanwhile.
    func refresh(apollo: ApolloClient) async {
        generation += 1
        let mine = generation
        async let mayCreate = try? DriveService(apollo: apollo).canCreateSharedDrive()
        do {
            let response = try await apollo.fetch(query: PlatriumGraphQL.GetDrivesListQuery(), cachePolicy: .networkOnly)
            let allowed = await mayCreate ?? false
            guard mine == generation else { return }
            canCreateSharedDrive = allowed
            if let drives = response.data?.driveNodes {
                privateDrives = drives.filter { $0.driveMetadata?.driveType.value == .private }
                sharedDrives = drives.filter { $0.driveMetadata?.driveType.value == .shared }
                errorMessage = nil
            } else {
                errorMessage = response.errors?.first?.message ?? "Something went wrong. Try again."
            }
        } catch {
            guard mine == generation, !(error is CancellationError) else { return }
            errorMessage = error.localizedDescription
        }
        isLoading = false
    }
}

struct DrivesMenuListView: View {
    let viewModel: DrivesViewModel
    @Binding var selection: SidebarSelection?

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
                ForEach(viewModel.privateDrives, id: \.id) { drive in
                    NavigationLink(value: SidebarSelection.myDrive(id: drive.id)) {
                        Label(drive.name, systemImage: "externaldrive")
                    }
                }

                // Shared Drives (collapsible, always shown)
                #if os(macOS)
                HStack {
                    Label("Shared Drives", systemImage: "externaldrive.badge.person.crop")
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
                .tag(SidebarSelection.sharedDrivesOverview)

                if isSharedDrivesExpanded {
                    ForEach(viewModel.sharedDrives, id: \.id) { drive in
                        NavigationLink(value: SidebarSelection.sharedDrive(id: drive.id)) {
                            Label(drive.name, systemImage: "externaldrive")
                        }
                        .padding(.leading, 8)
                    }
                }
                #else
                DisclosureGroup(isExpanded: $isSharedDrivesExpanded) {
                    ForEach(viewModel.sharedDrives, id: \.id) { drive in
                        NavigationLink(value: SidebarSelection.sharedDrive(id: drive.id)) {
                            Label(drive.name, systemImage: "externaldrive")
                        }
                    }
                } label: {
                    NavigationLink(value: SidebarSelection.sharedDrivesOverview) {
                        Label("Shared Drives", systemImage: "externaldrive.badge.person.crop")
                    }
                }
                #endif
            }
        }
    }
}

// MARK: - Preview

#Preview {
    List {
        DrivesMenuListView(
            viewModel: DrivesViewModel(),
            selection: .constant(.home)
        )
    }
}
