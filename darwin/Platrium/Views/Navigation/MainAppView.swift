import Combine
import PlatriumCore
import PlatriumGraphQL
import SwiftUI

struct MainAppView: View {
    @Environment(AccountStore.self) private var store
    @State private var navigator = Navigator()
    @State private var drives = DrivesViewModel()

    var body: some View {
        @Bindable var store = store

        Group {
            if let storageError = store.storageError {
                ContentUnavailableView(
                    "Can't Open Your Accounts",
                    systemImage: "externaldrive.badge.exclamationmark",
                    description: Text(storageError)
                )
            } else if store.accounts.isEmpty {
                // First run, or a server was added but nobody signed in yet.
                ServerSetupView()
            } else if let account = store.activeAccount, let server = store.activeServer, account.status == .needsReauth {
                SignedOutView(account: account, server: server)
            } else {
                content
            }
        }
        .sheet(isPresented: $store.isShowingAccountSwitcher) {
            AccountSwitcherSheet()
        }
        // Another account's drive and folder ids mean nothing here.
        .onChange(of: store.activeAccount?.id) { _, _ in
            navigator.go(to: .home)
        }
    }

    @ViewBuilder
    private var content: some View {
        Group {
            #if os(iOS)
            if UIDevice.current.userInterfaceIdiom == .phone {
                AppTabBar()
            } else {
                macOSOrPadSplitView
            }
            #else
            macOSOrPadSplitView
            #endif
        }
        .environment(drives)
        .onReceive(store.changes) { changes in
            // A drive has another name, or there are others.
            guard changes.touch(drives.ids), let apollo = store.apollo else { return }
            Task { await drives.refresh(apollo: apollo) }
        }
        // Any change can be one of how full a drive is. A big upload is many changes.
        .onReceive(store.changes.debounce(for: .seconds(1), scheduler: RunLoop.main)) { _ in
            guard let apollo = store.apollo else { return }
            Task { await drives.refreshStorage(apollo: apollo) }
        }
        .onChange(of: drives.storageFreed) { store.storageFreed() }
        .task(id: store.activeAccount?.id) {
            if let apollo = store.apollo { await drives.load(apollo: apollo) }
        }
        .onChange(of: drives.me) { _, me in
            if let me { store.setNames(displayName: me.displayName, organization: me.tenantName) }
        }
        .sheet(isPresented: $drives.isCreatingSharedDrive) {
            NamePromptSheet(
                title: "New Shared Drive", actionTitle: "Create",
                message: "A shared drive belongs to your organization. You can add people to it after creating it."
            ) { name in
                guard let apollo = store.apollo else { return }
                let id = try await DriveService(apollo: apollo).createSharedDrive(name: name)
                await drives.refresh(apollo: apollo)
                store.filesChanged()
                navigator.go(to: .sharedDrive(id: id))
            }
        }
    }

    private var macOSOrPadSplitView: some View {
        NavigationSplitView {
            AppSidebar(selection: $navigator.selection)
                .navigationSplitViewColumnWidth(min: 180, ideal: 200, max: 280)
        } detail: {
            NavigationStack(path: $navigator.path) {
                if let selection = navigator.selection {
                    DetailView(selection: selection)
                        .navigationDestination(for: SidebarSelection.self) { sel in
                            DetailView(selection: sel)
                        }
                } else {
                    ContentUnavailableView(
                        "Select a Drive",
                        systemImage: "sidebar.left",
                        description: Text("Choose an item from the sidebar to view details.")
                    )
                }
            }
        }
        #if os(macOS)
        .toolbar { AccountToolbar() }
        #endif
        // For the menu bar.
        .focusedSceneValue(navigator)
        .focusedSceneValue(drives)
    }
}

#Preview {
    MainAppView()
        .environment(AccountStore())
}
