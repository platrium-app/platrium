import Foundation

/// The colors folders and confidentiality tags can have, in the order they are offered.
public enum ItemColor: String, CaseIterable, Codable, Identifiable, Sendable {
    case red = "RED", orange = "ORANGE", yellow = "YELLOW", green = "GREEN", teal = "TEAL"
    case blue = "BLUE", purple = "PURPLE", pink = "PINK", gray = "GRAY"

    public var id: Self { self }
    public var name: String { rawValue.capitalized }
}

/// How confidential something is, in the words of the organization. It informs and blocks nothing.
public struct ConfidentialityTag: Identifiable, Hashable, Codable, Sendable {
    public var id: String
    public var name: String
    public var details: String
    /// Nil for a color this version of the app doesn't know.
    public var color: ItemColor?

    public init(id: String, name: String, details: String = "", color: ItemColor? = nil) {
        self.id = id
        self.name = name
        self.details = details
        self.color = color
    }
}

public extension [ConfidentialityTag] {
    /// How confidential a tag is among these, which are sorted. No tag comes before all of them.
    func level(_ id: String?) -> Int { firstIndex { $0.id == id } ?? -1 }

    /// Whether somebody with these capabilities may replace the tag `old` on an item with `new`.
    /// Making it less confidential takes more than editing.
    func mayChange(from old: String?, to new: String?, with capabilities: [String]) -> Bool {
        capabilities.can(level(new) < level(old) ? Capability.manage : Capability.edit)
    }
}
