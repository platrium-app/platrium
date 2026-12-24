import FileProvider
import Foundation
import GRDB

/// What the system was told about an account's files, in an SQLite file of its own. Only
/// the extension writes it. The app reads what went wrong.
///
/// Every change gets the next number, and the number is the system's sync anchor. So the
/// system can ask from any anchor it still has, however long ago it got it.
public struct SyncStore: Sendable {
    /// The parent of what is in the trash.
    static let trash = NSFileProviderItemIdentifier.trashContainer.rawValue

    private let database: any DatabaseWriter

    /// In a folder of its own, because SQLite keeps files next to it.
    public init(directory: URL) throws {
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        var config = Configuration()
        config.busyMode = .timeout(5)
        database = try DatabasePool(path: directory.appending(path: "sync.sqlite").path, configuration: config)
        try Self.migrator.migrate(database)
    }

    private static var migrator: DatabaseMigrator {
        var migrator = DatabaseMigrator()
        migrator.registerMigration("v1") { db in
            try db.execute(sql: """
                -- One row. The id tells anchors of a lost database from ours.
                CREATE TABLE state (id TEXT NOT NULL, seq INTEGER NOT NULL);
                -- The drives, and how far their feeds were read.
                CREATE TABLE drive (id TEXT PRIMARY KEY, token TEXT NOT NULL);
                -- Files and folders. listed is set once the system has a folder's contents, and
                -- stays, because the system never asks for them again.
                CREATE TABLE item (
                    id TEXT PRIMARY KEY, parent TEXT, drive TEXT NOT NULL, listed INTEGER NOT NULL DEFAULT 0,
                    seq INTEGER NOT NULL, entry TEXT NOT NULL
                );
                CREATE INDEX item_parent ON item (parent);
                CREATE INDEX item_seq ON item (seq);
                -- What the system has to delete. If it comes back before the system heard of it,
                -- the system still has it, so listed is kept too.
                CREATE TABLE gone (id TEXT PRIMARY KEY, seq INTEGER NOT NULL, listed INTEGER NOT NULL);
                CREATE INDEX gone_seq ON gone (seq);
                -- Items that were being created, by the name the system has for each until it is done.
                CREATE TABLE creation (key TEXT PRIMARY KEY, name TEXT NOT NULL, item TEXT, tried DATETIME NOT NULL);
                CREATE TABLE problem (item TEXT PRIMARY KEY, name TEXT NOT NULL, message TEXT NOT NULL, at DATETIME NOT NULL);
                """)
            try db.execute(sql: "INSERT INTO state VALUES (?, 0)", arguments: [UUID().uuidString])
        }
        return migrator
    }

    // MARK: Anchors

    struct Changes {
        var updated: [DriveEntry] = []
        var deleted: [String] = []
        var anchor: Data
        var more = false
    }

    func anchor() throws -> Data {
        try database.read { db in
            let state = try Row.fetchOne(db, sql: "SELECT id, seq FROM state")!
            return Self.anchor(state["id"], state["seq"])
        }
    }

    private static func anchor(_ id: String, _ seq: Int64) -> Data { Data("\(id):\(seq)".utf8) }

    /// The next changes after an anchor, or nil if it isn't one of ours.
    func changes(since anchor: Data, limit: Int) throws -> Changes? {
        try database.read { db in
            let state = try Row.fetchOne(db, sql: "SELECT id, seq FROM state")!
            let id: String = state["id"], latest: Int64 = state["seq"]
            let parts = String(decoding: anchor, as: UTF8.self).split(separator: ":")
            guard parts.count == 2, parts[0] == id, let since = Int64(parts[1]), since <= latest else { return nil }
            let rows = try Row.fetchAll(db, sql: """
                SELECT seq, id, entry FROM item WHERE seq > ?1 UNION ALL SELECT seq, id, NULL FROM gone WHERE seq > ?1
                ORDER BY seq LIMIT ?2
                """, arguments: [since, limit])
            var result = Changes(anchor: Self.anchor(id, latest))
            for row in rows {
                if let entry: String = row["entry"] { result.updated.append(try Self.decode(entry)) } else { result.deleted.append(row["id"]) }
            }
            if rows.count == limit, let last = rows.last {
                result.anchor = Self.anchor(id, last["seq"])
                result.more = true
            }
            return result
        }
    }

    // MARK: Reading

    func entry(_ id: String) throws -> DriveEntry? {
        try database.read { db in
            try String.fetchOne(db, sql: "SELECT entry FROM item WHERE id = ?", arguments: [id]).map(Self.decode)
        }
    }

    func everything() throws -> [DriveEntry] {
        try database.read { try String.fetchAll($0, sql: "SELECT entry FROM item").map(Self.decode) }
    }

    func drives() throws -> [String: String] {
        try database.read { db in
            Dictionary(uniqueKeysWithValues: try Row.fetchAll(db, sql: "SELECT id, token FROM drive").map { ($0["id"], $0["token"]) })
        }
    }

    func drive(of id: String) throws -> String? {
        try database.read { try String.fetchOne($0, sql: "SELECT drive FROM item WHERE id = ?", arguments: [id]) }
    }

    func children(of parent: String?, drive: String? = nil) throws -> [String] {
        try database.read {
            try String.fetchAll($0, sql: "SELECT id FROM item WHERE parent IS ?1 AND (?2 IS NULL OR drive = ?2)", arguments: [parent, drive])
        }
    }

    func isListed(_ folder: String) throws -> Bool {
        try database.read { try Bool.fetchOne($0, sql: "SELECT listed FROM item WHERE id = ?", arguments: [folder]) ?? false }
    }

    /// The folder and those in it, at any depth, whose contents the system has.
    func listedFolders(in folder: String) throws -> [String] {
        try database.read {
            try String.fetchAll($0, sql: Self.inside + "SELECT id FROM item WHERE listed AND id IN (SELECT id FROM inside)", arguments: [folder])
        }
    }

    /// What is in the folder, at any depth, that no listing would show.
    func unlisted(in folder: String) throws -> [String] {
        try database.read {
            try String.fetchAll($0, sql: Self.inside + """
                SELECT id FROM item WHERE id IN (SELECT id FROM inside) AND id <> ?
                AND parent NOT IN (SELECT id FROM item WHERE listed)
                """, arguments: [folder, folder])
        }
    }

    /// The folder and everything in it.
    private static let inside = """
        WITH RECURSIVE inside(id) AS (SELECT ? UNION SELECT item.id FROM item JOIN inside ON item.parent = inside.id)

        """

    // MARK: Writing

    /// Remembers an item. The system hears of it if anything is different.
    func put(_ entry: DriveEntry, drive: String) throws {
        try database.write { db in
            let old = try String.fetchOne(db, sql: "SELECT entry FROM item WHERE id = ?", arguments: [entry.id]).map(Self.decode)
            if let old, old.syncFingerprint == entry.syncFingerprint { return }
            let listed = try Bool.fetchOne(db, sql: "DELETE FROM gone WHERE id = ? RETURNING listed", arguments: [entry.id]) ?? false
            try db.execute(sql: """
                INSERT INTO item (id, parent, drive, listed, seq, entry) VALUES (?, ?, ?, ?, ?, ?)
                ON CONFLICT (id) DO UPDATE SET parent = excluded.parent, drive = excluded.drive, seq = excluded.seq, entry = excluded.entry
                """, arguments: [entry.id, entry.parentId, drive, listed, try Self.next(db), try Self.encode(entry)])
        }
    }

    /// Forgets items with everything in them, and has the system delete them.
    func remove(_ ids: some Sequence<String>) throws {
        try database.write { db in
            for id in ids {
                try Self.remove(db, try String.fetchAll(db, sql: Self.inside + "SELECT id FROM item WHERE id IN (SELECT id FROM inside)", arguments: [id]))
            }
        }
    }

    /// Forgets everything in a folder, but not the folder.
    func empty(_ folder: String) throws {
        try database.write { db in
            let all = try String.fetchAll(db, sql: Self.inside + "SELECT id FROM item WHERE id IN (SELECT id FROM inside)", arguments: [folder])
            try Self.remove(db, all.filter { $0 != folder })
        }
    }

    /// Forgets what no longer leads to a drive or to the trash.
    func removeUnreachable() throws {
        try database.write { db in
            try Self.remove(db, try String.fetchAll(db, sql: """
                WITH RECURSIVE reachable(id) AS (
                    SELECT id FROM item WHERE parent IS NULL OR parent = ?
                    UNION SELECT item.id FROM item JOIN reachable ON item.parent = reachable.id
                ) SELECT id FROM item WHERE id NOT IN (SELECT id FROM reachable)
                """, arguments: [Self.trash]))
        }
    }

    private static func remove(_ db: Database, _ ids: [String]) throws {
        for id in ids {
            let listed = try Bool.fetchOne(db, sql: "DELETE FROM item WHERE id = ? RETURNING listed", arguments: [id]) ?? false
            try db.execute(sql: "INSERT OR REPLACE INTO gone VALUES (?, ?, ?)", arguments: [id, try next(db), listed])
        }
    }

    func setListed(_ folder: String) throws {
        try database.write { try $0.execute(sql: "UPDATE item SET listed = 1 WHERE id = ?", arguments: [folder]) }
    }

    func setToken(_ token: String, drive: String) throws {
        try database.write { try $0.execute(sql: "INSERT OR REPLACE INTO drive VALUES (?, ?)", arguments: [drive, token]) }
    }

    /// Forgets a drive that the user can't open any more.
    func removeDrive(_ id: String) throws {
        try remove(try children(of: Self.trash, drive: id) + [id])
        try database.write { try $0.execute(sql: "DELETE FROM drive WHERE id = ?", arguments: [id]) }
    }

    private static func next(_ db: Database) throws -> Int64 {
        try Int64.fetchOne(db, sql: "UPDATE state SET seq = seq + 1 RETURNING seq")!
    }

    private static func decode(_ json: String) throws -> DriveEntry { try JSONDecoder().decode(DriveEntry.self, from: Data(json.utf8)) }
    private static func encode(_ entry: DriveEntry) throws -> String { String(decoding: try JSONEncoder().encode(entry), as: UTF8.self) }

    // MARK: Creating items

    enum Creation: Equatable {
        case new
        /// It was started before, and nobody heard how that went.
        case unknown
        /// It worked.
        case made(String)
    }

    /// Notes that an item is about to be created, and says what became of an earlier try.
    func beginCreating(_ key: String, name: String) throws -> Creation {
        try database.write { db in
            // The system repeats a creation soon, or not at all.
            try db.execute(sql: "DELETE FROM creation WHERE tried < ?", arguments: [Date(timeIntervalSinceNow: -30 * 86_400)])
            if let row = try Row.fetchOne(db, sql: "SELECT item FROM creation WHERE key = ?", arguments: [key]) {
                try db.execute(sql: "UPDATE creation SET name = ?, tried = ? WHERE key = ?", arguments: [name, Date(), key])
                return (row["item"] as String?).map(Creation.made) ?? .unknown
            }
            try db.execute(sql: "INSERT INTO creation VALUES (?, ?, NULL, ?)", arguments: [key, name, Date()])
            return .new
        }
    }

    /// Notes which item it became, or with nil that it has to be created again.
    func setCreated(_ key: String, item: String?) throws {
        try database.write { try $0.execute(sql: "UPDATE creation SET item = ? WHERE key = ?", arguments: [item, key]) }
    }

    /// New files that didn't arrive yet, with when they were last tried. The system doesn't
    /// list them among its pending items, because the server doesn't know them. Nor does it
    /// say when one was deleted here before it arrived, so old tries are left out.
    public func waitingCreations() throws -> [(name: String, tried: Date)] {
        try database.read { db in
            try Row.fetchAll(db, sql: """
                SELECT name, tried FROM creation WHERE item IS NULL AND tried > ? AND key NOT IN (SELECT item FROM problem) ORDER BY tried DESC
                """, arguments: [Date(timeIntervalSinceNow: -86_400)]).map { ($0["name"], $0["tried"]) }
        }
    }

    // MARK: Problems

    /// A change that the server refused.
    public struct Problem: Identifiable, Hashable, Sendable {
        public var id: String
        public var name: String
        public var message: String
        public var date: Date
    }

    /// The newest first.
    public func problems() throws -> [Problem] {
        try database.read { db in
            try Row.fetchAll(db, sql: "SELECT * FROM problem ORDER BY at DESC").map {
                Problem(id: $0["item"], name: $0["name"], message: $0["message"], date: $0["at"])
            }
        }
    }

    func setProblem(_ message: String?, item: String, name: String) throws {
        try database.write { db in
            if let message {
                try db.execute(sql: "INSERT OR REPLACE INTO problem VALUES (?, ?, ?, ?)", arguments: [item, name, message, Date()])
            } else {
                try db.execute(sql: "DELETE FROM problem WHERE item = ?", arguments: [item])
            }
        }
    }

    /// The user has seen them.
    public func clearProblems() throws {
        try database.write { try $0.execute(sql: "DELETE FROM problem") }
    }
}
