import PlatriumCore
import SwiftUI

/// Every server and the accounts signed in on it. Pick one to switch to it.
struct AccountSwitcherSheet: View {
    @Environment(AccountStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    @State private var setup: SetupRequest?
    @State private var accountToRemove: Account?
    @State private var errorMessage: String?

    /// What the "add" sheet should start with.
    private struct SetupRequest: Identifiable {
        let id = UUID()
        let server: Server?
    }

    var body: some View {
        NavigationStack {
            List {
                ForEach(store.servers) { server in
                    Section {
                        ForEach(store.accounts(for: server)) { account in
                            HStack {
                                Button {
                                    store.selectAccount(account)
                                    dismiss()
                                } label: {
                                    accountRow(account)
                                }
                                .buttonStyle(.plain)
                                #if os(macOS)
                                Button {
                                    accountToRemove = account
                                } label: {
                                    Image(systemName: "trash")
                                }
                                .buttonStyle(.borderless)
                                .help("Remove this account")
                                .accessibilityLabel("Remove \(account.email)")
                                #endif
                            }
                            .swipeActions(edge: .trailing, allowsFullSwipe: false) { removeButton(account) }
                            .contextMenu { removeButton(account) }
                        }

                        Button {
                            setup = SetupRequest(server: server)
                        } label: {
                            Label("Add Account", systemImage: "person.badge.plus")
                        }
                    } header: {
                        Text(store.title(of: server))
                    } footer: {
                        Text(server.url)
                    }
                }
            }
            .navigationTitle("Accounts")
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Done") { dismiss() }
                }
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        setup = SetupRequest(server: nil)
                    } label: {
                        Label("Add Server", systemImage: "plus")
                    }
                }
            }
        }
        .alert(
            "Remove Account?", isPresented: Binding(get: { accountToRemove != nil }, set: { if !$0 { accountToRemove = nil } }),
            presenting: accountToRemove
        ) { account in
            Button("Remove", role: .destructive) { remove(account) }
            Button("Cancel", role: .cancel) {}
        } message: { account in
            Text("\(account.email) will be signed out on this device and its files will no longer appear in \(Self.filesApp). Nothing on the server is deleted.")
        }
        .alert("Couldn't Remove Account", isPresented: Binding(get: { errorMessage != nil }, set: { if !$0 { errorMessage = nil } })) {
            Button("OK") {}
        } message: {
            Text(errorMessage ?? "")
        }
        .sheet(item: $setup) { request in
            ServerSetupView(server: request.server, isModal: true)
        }
        #if os(macOS)
        .frame(minWidth: 420, minHeight: 380)
        #else
        .presentationDetents([.medium, .large])
        #endif
    }

    #if os(macOS)
    private static let filesApp = "Finder"
    #else
    private static let filesApp = "the Files app"
    #endif

    /// Not a destructive role: that would take the row away before the user confirms.
    private func removeButton(_ account: Account) -> some View {
        Button {
            accountToRemove = account
        } label: {
            Label("Remove", systemImage: "trash")
        }
        .tint(.red)
    }

    private func remove(_ account: Account) {
        Task {
            do {
                try await store.removeAccount(account)
                // The last one is gone: the setup screen is behind this sheet.
                if store.accounts.isEmpty { dismiss() }
            } catch {
                errorMessage = error.localizedDescription
            }
        }
    }

    private func accountRow(_ account: Account) -> some View {
        HStack {
            VStack(alignment: .leading, spacing: 2) {
                Text(account.email)
                if account.status == .needsReauth {
                    Text("Sign in again")
                        .font(.caption)
                        .foregroundStyle(.red)
                }
            }
            Spacer()
            if account.id == store.activeAccount?.id {
                Image(systemName: "checkmark")
                    .foregroundStyle(.tint)
                    .accessibilityLabel("Current account")
            }
        }
        .contentShape(Rectangle())
    }
}
