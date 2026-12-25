import PlatriumCore
import SwiftUI

/// A file or folder that opens with a tap: a folder as the next page, and a file to look at.
/// It has to be inside a view that `opensEntries`.
struct EntryLink<Label: View>: View {
    @Environment(\.entryOpener) private var opener
    let entry: DriveEntry
    @ViewBuilder let label: Label

    var body: some View {
        Group {
            if entry.isFolder {
                NavigationLink(value: SidebarSelection.folder(entry)) { label }
            } else {
                Button {
                    opener?.open(entry)
                } label: {
                    label
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
        }
        .contextMenu {
            Button("Get Info", systemImage: "info.circle") { opener?.showInfo(entry) }
        }
    }
}

extension View {
    /// Shows the files that are opened with an `EntryLink`. `onOpen` runs once the server knows about it.
    func opensEntries(onOpen: @escaping () async -> Void = {}) -> some View {
        modifier(EntryOpening(onOpen: onOpen))
    }
}

struct EntryOpener {
    let open: (DriveEntry) -> Void
    let showInfo: (DriveEntry) -> Void
}

private extension EnvironmentValues {
    @Entry var entryOpener: EntryOpener?
}

private struct EntryOpening: ViewModifier {
    @Environment(AccountStore.self) private var store
    @State private var previewer = FilePreviewer()
    @State private var info: DriveEntry?
    let onOpen: () async -> Void

    private var service: DriveService? { store.apollo.map { DriveService(apollo: $0) } }

    func body(content: Content) -> some View {
        content
            .environment(\.entryOpener, EntryOpener(open: open, showInfo: { info = $0 }))
            .filePreviews(previewer)
            .sheet(item: $info) { entry in
                if let service { ItemInfoSheet(entry: entry, service: service) }
            }
    }

    private func open(_ entry: DriveEntry) {
        guard let context = store.transferContext, let service, entry.capabilities.can(Capability.download) else {
            info = entry
            return
        }
        // Only what is in Finder or Files can be downloaded there.
        let isHere = store.localFiles.downloaded.contains(entry.id)
        previewer.open(entry, isInFinder: isHere, localFiles: store.localFiles, context: context)
        Task {
            await service.noteOpened(fileId: entry.id)
            await onOpen()
        }
    }
}
