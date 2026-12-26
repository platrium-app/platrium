import PlatriumCore
import SwiftUI

/// How full a drive is: its files, and lighter its old versions. Nothing for a drive without a limit.
struct StorageRing: View {
    let storage: DriveStorage?
    @ScaledMetric private var size = 15

    var body: some View {
        if let storage, let limit = storage.limit {
            let files = Double(storage.files) / Double(limit)
            ZStack {
                Circle().stroke(.quaternary, style: line)
                arc(to: files + Double(storage.versions) / Double(limit)).opacity(0.45)
                arc(to: files)
            }
            .foregroundStyle(color(storage.level))
            .padding(line.lineWidth / 2)
            .frame(width: size, height: size)
            .animation(.default, value: storage)
            .accessibilityElement()
            .accessibilityLabel(storage.text)
            .help(storage.text)
        }
    }

    private var line: StrokeStyle { StrokeStyle(lineWidth: size / 6, lineCap: .round) }

    @ViewBuilder
    private func arc(to end: Double) -> some View {
        // A round end would make a dot of nothing.
        if end > 0 { Circle().trim(from: 0, to: min(end, 1)).stroke(style: line).rotationEffect(.degrees(-90)) }
    }

    private func color(_ level: DriveStorage.Level) -> Color {
        switch level {
        case .low: .green
        case .medium: .yellow
        case .high: .red
        }
    }
}

#Preview {
    List([10, 45, 70, 100] as [Int64], id: \.self) { used in
        HStack {
            Text("\(used)%")
            Spacer()
            StorageRing(storage: DriveStorage(files: used, versions: 15, limit: 100, countsVersions: false))
        }
    }
}
