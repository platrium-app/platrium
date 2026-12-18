import PhotosUI
import PlatriumCore
import SwiftUI
import UniformTypeIdentifiers

/// Which picker is open for an upload into the folder on screen.
enum UploadPicker { case files, folder, photos }

extension View {
    /// Shows the system's pickers and uploads what was picked. On the Mac, files can also be dropped here.
    func uploads(into folderId: String?, picker: Binding<UploadPicker?>) -> some View {
        modifier(UploadPickers(folderId: folderId, picker: picker))
    }
}

private struct UploadPickers: ViewModifier {
    @Environment(AccountStore.self) private var store
    /// Nil when nothing can be uploaded here.
    let folderId: String?
    @Binding var picker: UploadPicker?

    @State private var photos: [PhotosPickerItem] = []
    @State private var errorMessage: String?
    @State private var isDropTarget = false

    private func isShowing(_ pickers: UploadPicker...) -> Binding<Bool> {
        Binding(
            get: { picker.map(pickers.contains) ?? false },
            set: { if !$0, picker.map(pickers.contains) ?? false { picker = nil } }
        )
    }

    func body(content: Content) -> some View {
        content
            .fileImporter(
                isPresented: isShowing(.files, .folder),
                allowedContentTypes: picker == .folder ? [.folder] : [.item],
                allowsMultipleSelection: true
            ) { result in
                switch result {
                case .success(let urls): upload(urls)
                case .failure(let error): errorMessage = error.localizedDescription
                }
            }
            .alert("Couldn't Open the Files", isPresented: Binding(get: { errorMessage != nil }, set: { if !$0 { errorMessage = nil } })) {
            } message: {
                Text(errorMessage ?? "")
            }
            #if os(iOS)
            .photosPicker(isPresented: isShowing(.photos), selection: $photos, matching: .any(of: [.images, .videos]))
            .onChange(of: photos) { _, items in
                guard !items.isEmpty else { return }
                photos = []
                uploadPhotos(items)
            }
            #else
            .dropDestination(for: URL.self) { urls, _ in
                let files = urls.filter(\.isFileURL)
                guard folderId != nil, !files.isEmpty else { return false }
                upload(files)
                return true
            } isTargeted: { isDropTarget = $0 && folderId != nil }
            .overlay {
                if isDropTarget {
                    RoundedRectangle(cornerRadius: 8).strokeBorder(.tint, lineWidth: 3).allowsHitTesting(false)
                }
            }
            #endif
    }

    private func upload(_ urls: [URL]) {
        guard let folderId, let context = store.transferContext, !urls.isEmpty else { return }
        // Access has to be claimed now, while the system still offers it.
        let files = ScopedFiles(urls)
        store.transfers.upload(TransferStore.title(urls.map(\.lastPathComponent)), to: folderId, in: context) { files }
    }

    #if os(iOS)
    private func uploadPhotos(_ items: [PhotosPickerItem]) {
        guard let folderId, let context = store.transferContext else { return }
        store.transfers.upload(items.count == 1 ? "1 photo or video" : "\(items.count) photos and videos", to: folderId, in: context) {
            let folder = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
            do {
                var urls: [URL] = []
                for item in items {
                    try Task.checkCancellation()
                    guard let picked = try await item.loadTransferable(type: PickedMedia.self) else { throw CocoaError(.fileReadUnknown) }
                    // Each in a folder of its own: two photos can have the same name.
                    let own = folder.appending(path: "\(urls.count)")
                    try FileManager.default.createDirectory(at: own, withIntermediateDirectories: true)
                    let url = own.appending(path: picked.url.lastPathComponent)
                    try FileManager.default.moveItem(at: picked.url, to: url)
                    try? FileManager.default.removeItem(at: picked.url.deletingLastPathComponent())
                    urls.append(url)
                }
                return ScopedFiles(urls, temporary: folder)
            } catch {
                try? FileManager.default.removeItem(at: folder)
                throw error
            }
        }
    }
    #endif
}

#if os(iOS)
/// A photo or video as the file the library hands out. That file is gone once the import returns, so it is copied.
private nonisolated struct PickedMedia: Transferable {
    let url: URL

    static var transferRepresentation: some TransferRepresentation {
        FileRepresentation(importedContentType: .movie, importing: copy)
        FileRepresentation(importedContentType: .image, importing: copy)
    }

    private static func copy(_ received: ReceivedTransferredFile) throws -> PickedMedia {
        let folder = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
        let url = folder.appending(path: received.file.lastPathComponent)
        try FileManager.default.copyItem(at: received.file, to: url)
        return PickedMedia(url: url)
    }
}
#endif
