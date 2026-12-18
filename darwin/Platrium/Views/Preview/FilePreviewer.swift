import AVKit
import Combine
import Observation
import PlatriumCore
import QuickLook
import SwiftUI

/// Opens files to look at them. A file that is already on this device is shown from there. Video
/// and sound play straight from the server. Anything else is fetched first.
@Observable
final class FilePreviewer {
    struct Media: Identifiable {
        let entry: DriveEntry
        let stream: MediaStream
        let downloadInstead: () -> Void
        var id: String { entry.id }
    }

    struct Opening {
        let entry: DriveEntry
        let progress = Progress(totalUnitCount: 0)
    }

    fileprivate(set) var opening: Opening?
    var media: Media?
    var errorMessage: String?
    /// The file QuickLook is showing.
    var quickLookURL: URL? {
        didSet { if quickLookURL == nil { shown = nil } }
    }

    /// Keeps access to the file while it is on screen.
    @ObservationIgnored private var shown: ScopedFiles?
    @ObservationIgnored private var task: Task<Void, Never>?

    /// `isInFinder` is whether the system knows the file. It only knows the user's drives, not what others shared.
    func open(_ entry: DriveEntry, isInFinder: Bool, localFiles: LocalFiles, context: TransferContext, streaming: Bool = true) {
        cancel()
        opening = Opening(entry: entry)
        let progress = opening?.progress ?? Progress()
        task = Task {
            do {
                let isHere = isInFinder && localFiles.downloaded.contains(entry.id)
                if streaming, !isHere, MediaStream.canPlay(entry) {
                    let stream = try await MediaStream.open(entry, client: context.client)
                    try Task.checkCancellation()
                    media = Media(entry: entry, stream: stream) { [weak self] in
                        self?.media = nil
                        self?.open(entry, isInFinder: isInFinder, localFiles: localFiles, context: context, streaming: false)
                    }
                } else {
                    let file = try await file(for: entry, isInFinder: isInFinder, localFiles: localFiles, context: context, progress: progress)
                    try Task.checkCancellation()
                    quickLookURL = file.urls[0]
                    shown = file
                }
                opening = nil
            } catch {
                guard !Task.isCancelled else { return } // `cancel` cleaned up
                opening = nil
                errorMessage = userMessage(for: error)
            }
        }
    }

    func cancel() {
        task?.cancel()
        task = nil
        opening = nil
    }

    /// The system's copy where there can be one, so a file is never stored twice. The cache
    /// is for what the system doesn't know, or when Platrium is turned off in Finder or Files.
    private func file(
        for entry: DriveEntry, isInFinder: Bool, localFiles: LocalFiles, context: TransferContext, progress: Progress
    ) async throws -> ScopedFiles {
        if isInFinder {
            do {
                return try await localFiles.download(id: entry.id, account: context.accountId)
            } catch {
                try Task.checkCancellation()
            }
        }
        let url = try await PreviewCache().download(entry, with: FileTransfers(client: context.client), progress: progress)
        return ScopedFiles([url])
    }
}

extension View {
    func filePreviews(_ previewer: FilePreviewer) -> some View {
        modifier(FilePreviews(previewer: previewer))
    }
}

private struct FilePreviews: ViewModifier {
    @Bindable var previewer: FilePreviewer

    func body(content: Content) -> some View {
        content
            .quickLookPreview($previewer.quickLookURL)
            .sheet(item: $previewer.media) { MediaPlayerSheet(media: $0) }
            .alert(
                "Couldn't Open the File",
                isPresented: Binding(get: { previewer.errorMessage != nil }, set: { if !$0 { previewer.errorMessage = nil } })
            ) {
            } message: {
                Text(previewer.errorMessage ?? "")
            }
            .overlay {
                if let opening = previewer.opening { OpeningCard(opening: opening) { previewer.cancel() } }
            }
            .onDisappear { previewer.cancel() }
    }
}

private struct OpeningCard: View {
    let opening: FilePreviewer.Opening
    let cancel: () -> Void
    @State private var isVisible = false

    var body: some View {
        VStack(spacing: 12) {
            Text("Opening “\(opening.entry.name)”").lineLimit(2).multilineTextAlignment(.center)
            ProgressView(opening.progress).progressViewStyle(.linear).labelsHidden()
            Button("Cancel", action: cancel)
        }
        .padding(20)
        .frame(width: 260)
        .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 14))
        .shadow(radius: 12)
        .opacity(isVisible ? 1 : 0)
        // A file that is already here opens right away; don't flash this.
        .task {
            try? await Task.sleep(for: .milliseconds(300))
            isVisible = true
        }
    }
}

private struct MediaPlayerSheet: View {
    @Environment(\.dismiss) private var dismiss
    let media: FilePreviewer.Media
    @State private var player: AVPlayer?
    @State private var failure: String?

    var body: some View {
        NavigationStack {
            Group {
                if let failure {
                    ContentUnavailableView {
                        Label("Can't Play This File", systemImage: "play.slash")
                    } description: {
                        Text(failure)
                    } actions: {
                        Button("Download and Open") { media.downloadInstead() }
                    }
                } else if let player, let item = player.currentItem {
                    VideoPlayer(player: player)
                        .onReceive(item.publisher(for: \.status).receive(on: DispatchQueue.main)) { status in
                            if status == .failed { failure = item.error?.localizedDescription ?? "The file may be damaged." }
                        }
                } else {
                    Color.clear
                }
            }
            .navigationTitle(media.entry.name)
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .confirmationAction) { Button("Done") { dismiss() } }
            }
        }
        #if os(macOS)
        .frame(minWidth: 640, minHeight: 400)
        #endif
        .onAppear {
            #if os(iOS)
            // Plays even with the ring switch on silent, as a video app should.
            try? AVAudioSession.sharedInstance().setCategory(.playback)
            #endif
            let player = AVPlayer(playerItem: AVPlayerItem(asset: media.stream.asset))
            self.player = player
            player.play()
        }
        .onDisappear {
            player?.pause()
            player = nil
        }
    }
}
