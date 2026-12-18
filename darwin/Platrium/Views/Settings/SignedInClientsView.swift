import PlatriumCore
import PlatriumSDK
import SwiftUI

/// The devices signed in to this account, or its app tokens. Both can be signed out from here.
struct SignedInClientsView: View {
    @Environment(AccountStore.self) private var store
    let kind: AuthKind

    @State private var clients: [SignedInClient]?
    @State private var errorMessage: String?
    @State private var revoking: SignedInClient?

    private var shown: [SignedInClient] {
        (clients ?? []).filter { $0.kind == kind }
            .sorted { $0.current != $1.current ? $0.current : $0.lastUsedAt > $1.lastUsedAt }
    }

    var body: some View {
        Form {
            if let errorMessage {
                Label(errorMessage, systemImage: "exclamationmark.triangle").foregroundStyle(.red)
            }
            Section {
                if clients == nil, errorMessage == nil {
                    ProgressView().frame(maxWidth: .infinity)
                } else if shown.isEmpty, errorMessage == nil {
                    Text(kind == .device ? "No devices" : "No app tokens").foregroundStyle(.secondary)
                }
                ForEach(shown, id: \.id) { row(for: $0) }
            } footer: {
                Text(kind == .device
                    ? "Phones and computers signed in to a Platrium app."
                    : "Tools and scripts that use Platrium as you.")
            }
            if kind == .app, let server = store.activeServer, let page = URL(string: server.url + "/settings/devices") {
                Section {
                    Link(destination: page) {
                        Label("Create a Token on the Web", systemImage: "safari")
                    }
                } footer: {
                    Text("New tokens can only be created in the browser.")
                }
            }
        }
        .formStyle(.grouped)
        .navigationTitle(kind == .device ? "Devices" : "App Tokens")
        .refreshable { await load() }
        .task(id: store.activeAccount?.id) {
            clients = nil
            await load()
        }
        .confirmationDialog(
            "Sign Out “\(revoking?.name ?? "")”?",
            isPresented: Binding(get: { revoking != nil }, set: { if !$0 { revoking = nil } }),
            titleVisibility: .visible, presenting: revoking
        ) { client in
            Button(actionTitle, role: .destructive) { revoke(client) }
        } message: { _ in
            Text("It stops working right away and has to be approved again to connect.")
        }
    }

    private var actionTitle: String { kind == .device ? "Sign Out" : "Revoke" }

    private func row(for client: SignedInClient) -> some View {
        HStack(spacing: 12) {
            Image(systemName: icon(for: client))
                .font(.title3)
                .foregroundStyle(.secondary)
                .frame(width: 28)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 2) {
                Text(client.name)
                Text(details(of: client)).font(.caption).foregroundStyle(.secondary)
            }
            Spacer()
            if client.current {
                // Signing this one out is what removing the account does.
                Text("This Device").font(.caption).foregroundStyle(.secondary)
            } else {
                Button(actionTitle, role: .destructive) { revoking = client }.buttonStyle(.borderless)
            }
        }
    }

    private func icon(for client: SignedInClient) -> String {
        guard client.kind == .device else { return "terminal" }
        return client.platform == "MACOS" ? "laptopcomputer" : "iphone"
    }

    private func details(of client: SignedInClient) -> String {
        let platform = client.platform.map { ["MACOS": "macOS", "IOS": "iOS", "ANDROID": "Android"][$0] ?? $0 }
        return [
            platform, client.appVersion.map { "Version \($0)" },
            "Last used \(client.lastUsedAt.formatted(.relative(presentation: .named)))",
            client.expiresAt.map { "Expires \($0.formatted(date: .abbreviated, time: .omitted))" },
        ].compactMap { $0 }.joined(separator: " • ")
    }

    private func load() async {
        guard let sdk = store.sdk else { return }
        do {
            clients = try await sdk.auth().listClients()
            errorMessage = nil
        } catch {
            errorMessage = userMessage(for: error)
        }
    }

    private func revoke(_ client: SignedInClient) {
        guard let sdk = store.sdk else { return }
        Task {
            do {
                try await sdk.auth().revokeClient(id: client.id)
            } catch PlatriumError.NotFound {
                // Already gone.
            } catch {
                errorMessage = userMessage(for: error)
                return
            }
            await load()
        }
    }
}
