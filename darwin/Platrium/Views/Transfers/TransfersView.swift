import FileProvider
import PlatriumCore
import SwiftUI

/// The toolbar button that shows how transfers are going: a popover on the Mac, a sheet on iPhone.
struct TransfersToolbarItem: ToolbarContent {
    @Environment(AccountStore.self) private var store

    var body: some ToolbarContent {
        // Around the item, not in it: an item with nothing in it still gets a glass background.
        if !store.transfers.transfers.isEmpty {
            ToolbarItem(placement: .primaryAction) { TransfersButton() }
        }
    }
}

private struct TransfersButton: View {
    @Environment(AccountStore.self) private var store
    @State private var isShowing = false

    private var hasFailures: Bool {
        store.transfers.transfers.contains {
            switch $0.state {
            case .failed, .partlyFailed: true
            default: false
            }
        }
    }

    var body: some View {
        let isActive = !store.transfers.active.isEmpty
        Button {
            isShowing = true
        } label: {
            Label {
                Text("Transfers")
            } icon: {
                Image(systemName: hasFailures && !isActive ? "exclamationmark.arrow.triangle.2.circlepath" : "arrow.up.arrow.down")
                    .imageScale(isActive ? .small : .medium)
                    .padding(isActive ? 4 : 0)
                    .overlay {
                        if isActive {
                            Circle().stroke(.quaternary, lineWidth: 2)
                            Circle()
                                .trim(from: 0, to: store.transfers.fraction ?? 0.1)
                                .stroke(.tint, style: StrokeStyle(lineWidth: 2, lineCap: .round))
                                .rotationEffect(.degrees(-90))
                        }
                    }
            }
        }
        .help("Uploads and downloads")
        .accessibilityValue(isActive ? store.transfers.fraction?.formatted(.percent.precision(.fractionLength(0))) ?? "In progress" : "")
        .popover(isPresented: $isShowing) {
            TransfersView()
                #if os(macOS)
                .frame(width: 360, height: 380)
                #else
                .frame(idealWidth: 380, idealHeight: 480)
                .presentationDetents([.medium, .large])
                #endif
        }
    }
}

struct TransfersView: View {
    @Environment(AccountStore.self) private var store
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        let transfers = store.transfers
        VStack(spacing: 0) {
            HStack {
                Text("Transfers").font(.headline)
                Spacer()
                Button("Clear") { transfers.clearFinished() }
                    .disabled(transfers.transfers.allSatisfy(\.isActive))
                #if os(iOS)
                Button("Done") { dismiss() }.fontWeight(.semibold).padding(.leading, 8)
                #endif
            }
            .padding()
            Divider()
            if let account = store.activeAccount { SystemSyncRow(accountId: account.id) }
            List(transfers.transfers) { TransferRow(transfer: $0) }
            .listStyle(.plain)
            .overlay {
                if transfers.transfers.isEmpty {
                    ContentUnavailableView(
                        "No Transfers", systemImage: "arrow.up.arrow.down",
                        description: Text("Files you upload and download will appear here.")
                    )
                    .allowsHitTesting(false)
                }
            }
        }
    }
}

private struct TransferRow: View {
    @Environment(AccountStore.self) private var store
    let transfer: Transfer
    @State private var isShowingFailures = false

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 10) {
                Image(systemName: icon)
                    .foregroundStyle(tint)
                    .frame(width: 22)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 4) {
                    Text(transfer.title).lineLimit(1).truncationMode(.middle)
                    if transfer.isActive {
                        // No value while the size isn't known, which shows as busy.
                        ProgressView(value: transfer.fraction).progressViewStyle(.linear)
                    }
                    Text(status)
                        .font(.caption)
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                        .lineLimit(3)
                }
                Spacer(minLength: 0)
                if transfer.isActive {
                    Button("Cancel", systemImage: "xmark.circle.fill") { store.transfers.cancel(transfer.id) }
                } else if transfer.canRetry {
                    Button("Try Again", systemImage: "arrow.clockwise.circle.fill") { store.transfers.retry(transfer.id) }
                }
            }
            if case .partlyFailed(let failures) = transfer.state, !isSingleFile {
                DisclosureGroup("Details", isExpanded: $isShowingFailures) {
                    ForEach(failures.prefix(50), id: \.self) { failure in
                        VStack(alignment: .leading) {
                            Text(failure.path).lineLimit(1).truncationMode(.middle)
                            Text(failure.message).foregroundStyle(.secondary)
                        }
                    }
                    if failures.count > 50 { Text("And \(failures.count - 50) more") }
                }
                .font(.caption)
            }
        }
        .labelStyle(.iconOnly)
        .buttonStyle(.borderless)
        .padding(.vertical, 4)
    }

    private var isSingleFile: Bool { transfer.filesTotal <= 1 }

    private var icon: String {
        switch transfer.state {
        case .done: "checkmark.circle.fill"
        case .partlyFailed, .failed: "exclamationmark.triangle.fill"
        case .cancelled: "xmark.circle"
        default: transfer.kind == .upload ? "arrow.up.circle" : "arrow.down.circle"
        }
    }

    private var tint: Color {
        switch transfer.state {
        case .done: .green
        case .partlyFailed: .orange
        case .failed: .red
        case .cancelled: .secondary
        default: .accentColor
        }
    }

    private var status: String {
        switch transfer.state {
        case .preparing: return "Preparing…"
        case .running:
            var parts: [String] = []
            if transfer.totalBytes > 0 {
                let format = ByteCountFormatStyle(style: .file)
                parts.append("\(format.format(Swift.Int64(clamping: transfer.bytes))) of \(format.format(Swift.Int64(clamping: transfer.totalBytes)))")
            }
            if transfer.filesTotal > 1 { parts.append("\(transfer.filesDone) of \(transfer.filesTotal) files") }
            return parts.isEmpty ? "In progress" : parts.joined(separator: " • ")
        case .done:
            switch transfer.kind {
            case .upload: return "Uploaded"
            case .save: return "Saved"
            case .download: return "On this device"
            }
        case .partlyFailed(let failures):
            // With one file there is nothing to list, so say why right here.
            if isSingleFile, let failure = failures.first { return failure.message }
            let count = "\(failures.count) of \(max(transfer.filesTotal, failures.count)) didn't finish"
            // One reason for all of them, such as a full drive, needs no list either.
            let reasons = Set(failures.map(\.message))
            return reasons.count == 1 ? "\(count). \(reasons.first!)" : count
        case .failed(let message): return message
        case .cancelled: return "Cancelled"
        }
    }
}

/// What Finder or Files is moving by itself. That runs in our extension, so the app has no events for it.
private struct SystemSyncRow: View {
    let accountId: String
    @State private var progress: [(title: String, progress: Progress)] = []

    var body: some View {
        // Nothing announces that a new transfer began, so look every second while this is open.
        TimelineView(.periodic(from: .now, by: 1)) { _ in
            ForEach(progress.filter { $0.progress.totalUnitCount > 0 && !$0.progress.isFinished }, id: \.title) { item in
                HStack(spacing: 10) {
                    Image(systemName: "arrow.triangle.2.circlepath").foregroundStyle(.tint).frame(width: 22)
                    ProgressView(value: item.progress.fractionCompleted) { Text(item.title) }
                }
                .padding(.horizontal)
                .padding(.vertical, 8)
            }
        }
        .task(id: accountId) {
            guard let manager = await FileProviderDomainManager.manager(forAccount: accountId) else { return }
            #if os(macOS)
            let app = "Finder"
            #else
            let app = "Files"
            #endif
            progress = [
                ("Uploading from \(app)", manager.globalProgress(for: .uploading)),
                ("Downloading for \(app)", manager.globalProgress(for: .downloading)),
            ]
        }
    }
}
