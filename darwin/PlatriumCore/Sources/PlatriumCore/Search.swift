import ApolloAPI
import Foundation
import PlatriumGraphQL

/// What a search is limited to. Nothing is left out without a choice.
public struct SearchFilters: Hashable, Sendable {
    public enum Kind: String, CaseIterable, Identifiable, Sendable {
        case folder = "FOLDER", document = "DOCUMENT", spreadsheet = "SPREADSHEET", presentation = "PRESENTATION"
        case pdf = "PDF", image = "IMAGE", video = "VIDEO", audio = "AUDIO"

        public var id: Self { self }
    }

    public enum Modified: CaseIterable, Identifiable, Sendable {
        case today, week, month, year, lastYear

        public var id: Self { self }

        /// From the first date, and before the second one.
        func range(now: Date, calendar: Calendar) -> (from: Date?, before: Date?) {
            let today = calendar.startOfDay(for: now)
            let thisYear = calendar.dateInterval(of: .year, for: now)?.start ?? today
            return switch self {
            case .today: (today, nil)
            case .week: (calendar.date(byAdding: .day, value: -7, to: today), nil)
            case .month: (calendar.date(byAdding: .day, value: -30, to: today), nil)
            case .year: (thisYear, nil)
            case .lastYear: (calendar.date(byAdding: .year, value: -1, to: thisYear), thisYear)
            }
        }
    }

    public enum Location: Hashable, Sendable {
        case myDrive, sharedWithMe
        case drive(id: String)
    }

    public struct Owner: Hashable, Sendable {
        public var id: String
        public var name: String

        public init(id: String, name: String) {
            self.id = id
            self.name = name
        }
    }

    public var kind: Kind?
    public var modified: Modified?
    public var location: Location?
    public var owner: Owner?

    public init(kind: Kind? = nil, modified: Modified? = nil, location: Location? = nil, owner: Owner? = nil) {
        self.kind = kind
        self.modified = modified
        self.location = location
        self.owner = owner
    }

    public var isEmpty: Bool { self == SearchFilters() }

    func input(now: Date = .now, calendar: Calendar = .current) -> GraphQLNullable<SearchFilter> {
        if isEmpty { return .none }
        let range = modified?.range(now: now, calendar: calendar)
        let place: SearchPlace?
        var driveId: String?
        switch location {
        case .myDrive: place = .myDrive
        case .sharedWithMe: place = .sharedWithMe
        case .drive(let id): (place, driveId) = (nil, id)
        case nil: place = nil
        }
        func date(_ date: Date?) -> GraphQLNullable<DateTime> { date.map { .some($0.formatted(.iso8601)) } ?? .none }
        return .some(SearchFilter(
            types: kind.map { .some([.init(rawValue: $0.rawValue)]) } ?? .none,
            modifiedFrom: date(range?.from), modifiedBefore: date(range?.before),
            place: place.map { .some(.init($0)) } ?? .none,
            driveId: driveId.map { .some($0) } ?? .none,
            ownerId: owner.map { .some($0.id) } ?? .none
        ))
    }
}

/// Something a search found.
public struct SearchHit: Identifiable, Hashable, Sendable {
    public var entry: DriveEntry
    /// The folders it is in, the drive first. Empty for an item that was shared itself.
    public var location: [String]

    public var id: String { entry.id }
}

public struct SearchPage: Sendable {
    /// What was left out, because the words have only one or two letters.
    public enum Narrowing: Sendable {
        /// Every name that doesn't start with the text.
        case nameStart
        /// Everything outside the drive that is open, or the user's own.
        case currentDrive
    }

    public var hits: [SearchHit]
    /// Nil on the last page.
    public var nextCursor: String?
    public var narrowed: Narrowing?
}

public enum NameMatch {
    /// The parts of a name that a search for `text` found, in order. Where a word is there more
    /// than once, this is where a word of the name starts with it, if there is such a place.
    public static func ranges(of text: String, in name: String) -> [Range<String.Index>] {
        text.split(whereSeparator: \.isWhitespace).compactMap { word in
            var found: Range<String.Index>?
            var start = name.startIndex
            while let next = name.range(
                of: word, options: [.caseInsensitive, .diacriticInsensitive, .widthInsensitive], range: start..<name.endIndex
            ), !next.isEmpty {
                if next.lowerBound == name.startIndex { return next }
                let before = name[name.index(before: next.lowerBound)]
                if !before.isLetter, !before.isNumber { return next }
                found = found ?? next
                start = name.index(after: next.lowerBound)
            }
            return found
        }
    }
}
