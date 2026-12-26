import FileProvider
import PlatriumCore
import SwiftUI

/// Changes made in Finder or Files that are not on the server: the ones that still wait,
/// and the ones the server refused.
struct SyncStatusView: View {
    #if os(macOS)
    private static let place = "Finder"
    #else
    private static let place = "Files"
    #endif

    private struct Waiting: Identifiable {
        var id: String
        var name: String
        var detail: String
    }

    @Environment(AccountStore.self) private var store
    @State private var problems: [SyncStore.Problem] = []
    @State private var waiting: [Waiting] = []
    @State private var isLoading = true
    @State private var errorMessage: String?

    var body: some View {
        Group {
            if isLoading {
                ProgressView()
            } else if let errorMessage {
                ContentUnavailableView("Can't Tell", systemImage: "exclamationmark.triangle", description: Text(errorMessage))
            } else if problems.isEmpty, waiting.isEmpty {
                ContentUnavailableView(
                    "Everything Is Up to Date", systemImage: "checkmark.circle",
                    description: Text("All changes you made in \(Self.place) are on the server.")
                )
            } else {
                list
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .navigationTitle("Sync Status")
        .task(id: store.activeAccount?.id) {
            while !Task.isCancelled {
                await load()
                try? await Task.sleep(for: .seconds(3))
            }
        }
    }

    private var list: some View {
        List {
            if !problems.isEmpty {
                Section {
                    ForEach(problems) { row($0.name, $0.message, "exclamationmark.triangle.fill", .orange) }
                } header: {
                    Text("Refused")
                } footer: {
                    Text("New names and places were put back. New contents are still on this device.")
                }
            }
            if !waiting.isEmpty {
                Section("Waiting") {
                    ForEach(waiting) { row($0.name, $0.detail, "clock", .secondary) }
                }
            }
            Section {
                Button("Try Again", systemImage: "arrow.clockwise") { Task { await tryAgain() } }
            }
        }
    }

    private func row(_ name: String, _ detail: String, _ symbol: String, _ color: Color) -> some View {
        Label {
            VStack(alignment: .leading, spacing: 2) {
                Text(name).lineLimit(1)
                Text(detail).font(.caption).foregroundStyle(.secondary)
            }
        } icon: {
            Image(systemName: symbol).foregroundStyle(color)
        }
    }

    private func sync() throws -> SyncStore? {
        try store.activeAccount.map { try SyncStore(directory: AppDatabase.syncDirectory(forAccount: $0.id)) }
    }

    private func load() async {
        defer { isLoading = false }
        guard let account = store.activeAccount else { return }
        do {
            guard let manager = await FileProviderDomainManager.manager(forAccount: account.id) else { throw LocalFilesError.unavailable }
            let pending = try await manager.pendingItems()
            guard let sync = try sync() else { return }
            problems = try sync.problems()
            let refused = Set(problems.map(\.id))
            waiting = pending.filter { !refused.contains($0.id) }.map { Waiting(id: $0.id, name: $0.name, detail: $0.error ?? "Waiting for its turn") }
            waiting += try sync.waitingCreations().enumerated().map { number, new in
                Waiting(id: "new-\(number)", name: new.name, detail: "New, last tried \(new.tried.formatted(.relative(presentation: .named)))")
            }
            errorMessage = nil
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func tryAgain() async {
        guard let account = store.activeAccount, let manager = await FileProviderDomainManager.manager(forAccount: account.id) else { return }
        do {
            try sync()?.clearProblems()
            for error in [NSFileProviderError(.cannotSynchronize), NSFileProviderError(.insufficientQuota)] {
                try await manager.signalErrorResolved(error)
            }
        } catch {
            errorMessage = error.localizedDescription
        }
        await load()
    }
}

#Preview {
    NavigationStack { SyncStatusView().environment(AccountStore()) }
}
