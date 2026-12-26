import Foundation

/// How much a drive holds, and how much it may.
public struct DriveStorage: Hashable, Sendable {
    public enum Level: Sendable { case low, medium, high }

    /// The current versions of its files, with those in the trash.
    public var files: Int64
    /// The older ones.
    public var versions: Int64
    /// Nil means unlimited.
    public var limit: Int64?
    /// Whether the older ones count toward the limit.
    public var countsVersions: Bool

    public init(files: Int64, versions: Int64, limit: Int64?, countsVersions: Bool) {
        self.files = files
        self.versions = versions
        self.limit = limit
        self.countsVersions = countsVersions
    }

    /// What counts toward the limit.
    private var counted: Int64 { files + (countsVersions ? versions : 0) }

    /// How full it is. Nil without a limit.
    public var percent: Int? { limit.map { Int((Double(counted) / Double($0) * 100).rounded()) } }

    /// The same colors as on the web.
    public var level: Level {
        switch percent ?? 0 {
        case ...50: .low
        case ...75: .medium
        default: .high
        }
    }

    /// "6 GB of 10 GB used (60%), and 1 GB in old versions".
    public var text: String {
        var text = "\(Self.size(counted)) used"
        if let limit, let percent { text = "\(Self.size(counted)) of \(Self.size(limit)) used (\(percent)%)" }
        return countsVersions || versions == 0 ? text : text + ", and \(Self.size(versions)) in old versions"
    }

    /// Whether something fits now that may not have before.
    public func hasMoreRoom(than before: DriveStorage) -> Bool {
        guard let old = before.limit else { return false }
        guard let limit else { return true }
        return limit - counted > old - before.counted
    }

    public static func size(_ bytes: Int64) -> String { bytes.formatted(.byteCount(style: .file, spellsOutZero: false)) }
}
