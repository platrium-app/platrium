import PlatriumCore
import SwiftUI

/// Shows something with the thumbnail of a file, which is nil until it is there, or if there is none.
struct EntryPicture<Content: View>: View {
    @Environment(AccountStore.self) private var store
    @State private var loaded: (version: String, image: CGImage)?
    let entry: DriveEntry
    @ViewBuilder let content: (Image?) -> Content

    private var image: CGImage? {
        if let loaded, loaded.version == entry.thumbnailVersion { return loaded.image }
        return store.thumbnails?.shown(for: entry)
    }

    var body: some View {
        content(image.map { Image(decorative: $0, scale: 1).resizable() })
            .task(id: entry.thumbnailVersion) {
                guard image == nil, let version = entry.thumbnailVersion else { return }
                // Without a connection the icon stays.
                if let image = try? await store.thumbnails?.image(for: entry) { loaded = (version, image) }
            }
    }
}

/// The thumbnail or icon of a file or folder in a list.
struct EntryIcon: View {
    let entry: DriveEntry
    @ScaledMetric private var size: CGFloat

    init(entry: DriveEntry, size: CGFloat = 30) {
        self.entry = entry
        _size = ScaledMetric(wrappedValue: size)
    }

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: size / 6, style: .continuous)
        EntryPicture(entry: entry) { picture in
            if let picture {
                picture.scaledToFill()
                    .frame(width: size, height: size, alignment: entry.pictureAlignment)
                    .clipShape(shape)
                    // A white page has an edge too.
                    .overlay(shape.strokeBorder(.separator, lineWidth: 0.5))
            } else {
                Image(systemName: entry.systemImage)
                    .font(.system(size: size * 0.72))
                    .foregroundStyle(entry.tint)
                    .frame(width: size)
            }
        }
        .accessibilityHidden(true)
    }
}

extension DriveEntry {
    /// What to keep of a picture that is cut off: a document has its title at the top.
    var pictureAlignment: Alignment { mimeType == "application/pdf" ? .top : .center }
}
