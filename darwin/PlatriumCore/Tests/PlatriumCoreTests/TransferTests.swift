import AVFoundation
import PlatriumSDK
import XCTest
@testable import PlatriumCore

final class CopyNameTests: XCTestCase {
    func testNames() {
        XCTAssertEqual(DriveName.copy(of: "Report.pdf", avoiding: []), "Report copy.pdf")
        XCTAssertEqual(DriveName.copy(of: "Report.pdf", avoiding: ["Report copy.pdf", "Report copy 2.pdf"]), "Report copy 3.pdf")
        XCTAssertEqual(DriveName.copy(of: ".gitignore", avoiding: []), ".gitignore copy")
        XCTAssertEqual(DriveName.copy(of: "v1.2 notes", avoiding: []), "v1.2 notes copy")
        XCTAssertEqual(DriveName.unique("a.txt", avoiding: []), "a.txt")
        XCTAssertEqual(DriveName.unique("a.txt", avoiding: ["a.txt", "a 2.txt"]), "a 3.txt")
    }
}

class ScratchTestCase: XCTestCase {
    let scratch = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
    override func setUpWithError() throws { try FileManager.default.createDirectory(at: scratch, withIntermediateDirectories: true) }
    override func tearDown() { try? FileManager.default.removeItem(at: scratch) }

    @discardableResult
    func write(_ path: String, _ text: String = "x") throws -> URL {
        let url = scratch.appending(path: path)
        try FileManager.default.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        try Data(text.utf8).write(to: url)
        return url
    }
    func read(_ path: String) -> String? { try? String(contentsOf: scratch.appending(path: path), encoding: .utf8) }
}

final class LocalTreeTests: ScratchTestCase {
    func testWalksFoldersAndSkipsWhatIsNotAFile() throws {
        try write("src/Trip/a.txt", "12345")
        try write("src/Trip/.DS_Store")
        try FileManager.default.createDirectory(at: scratch.appending(path: "src/Trip/Empty"), withIntermediateDirectories: true)
        try FileManager.default.createSymbolicLink(at: scratch.appending(path: "src/Trip/link"), withDestinationURL: URL(filePath: "/etc/hosts"))
        let one = try write("one/same.txt"), two = try write("two/same.txt")

        let tree = try LocalTree([scratch.appending(path: "src/Trip"), one, two])
        XCTAssertEqual(tree.files.map(\.path), ["Trip/a.txt", "same.txt", "same 2.txt"])
        XCTAssertEqual(tree.files[0].size, 5)
        XCTAssertEqual(tree.folders, ["Trip", "Trip/Empty"])
    }

    func testTryingAgainOnlyCoversWhatFailedAndReusesTheFolders() throws {
        for path in ["Trip/a.txt", "Trip/Day 1/b.txt", "Trip/Day 1/c.txt", "Trip/Day 2/d.txt"] { try write(path) }
        let tree = try LocalTree([scratch.appending(path: "Trip")])
        let jobs = tree.leftover(
            failed: ["Trip/a.txt", "Trip/Day 1/c.txt", "Trip/Day 2", "Trip/Day 2/d.txt"],
            created: ["Trip": "T", "Trip/Day 1": "D1"], in: "ROOT"
        )
        XCTAssertEqual(jobs.map(\.parentId), ["T", "D1"])
        XCTAssertEqual(jobs[0].tree.folders, ["Day 2"])
        XCTAssertEqual(jobs[0].tree.files.map(\.path), ["Day 2/d.txt", "a.txt"])
        XCTAssertEqual(jobs[1].tree.files.map(\.path), ["c.txt"])
        XCTAssertTrue(tree.leftover(failed: [], created: [:], in: "ROOT").isEmpty)
    }
}

final class FolderSinkTests: ScratchTestCase {
    private func put(_ sink: FolderSink, _ path: String, _ text: String, ok: Bool = true) -> Bool {
        let fd = sink.openForWrite(path: path, size: 0)
        guard fd >= 0 else { return false }
        let handle = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        handle.write(Data(text.utf8))
        sink.finished(path: path, ok: ok)
        return true
    }

    func testNeverReplacesWhatIsThere() throws {
        try write("a.txt", "mine")
        try write("Trip/b.txt", "mine")
        let sink = FolderSink(scratch)
        XCTAssertTrue(put(sink, "a.txt", "theirs"))
        XCTAssertTrue(sink.createDir(path: "Trip"))
        XCTAssertTrue(put(sink, "Trip/b.txt", "theirs"))
        XCTAssertTrue(put(sink, "Trip/Deep/c.txt", "theirs"))
        XCTAssertEqual([read("a.txt"), read("a 2.txt"), read("Trip/b.txt"), read("Trip 2/b.txt"), read("Trip 2/Deep/c.txt")],
                       ["mine", "theirs", "mine", "theirs", "theirs"])
    }

    func testAPathCannotLeaveTheFolder() throws {
        let inner = scratch.appending(path: "inner")
        try FileManager.default.createDirectory(at: inner, withIntermediateDirectories: true)
        let sink = FolderSink(inner)
        for path in ["../x", "a/../../x", "/etc/x", "", "a//b", "."] { XCTAssertFalse(put(sink, path, "no"), path) }
        XCTAssertFalse(sink.createDir(path: ".."))
        XCTAssertNil(read("x"))
    }

    func testFailedAndAbandonedFilesAreRemoved() {
        let sink = FolderSink(scratch)
        XCTAssertTrue(put(sink, "bad.txt", "half", ok: false))
        close(sink.openForWrite(path: "open.txt", size: 0))
        XCTAssertNil(read("bad.txt"))
        XCTAssertNotNil(read("open.txt"))
        sink.discardUnfinished()
        XCTAssertNil(read("open.txt"))
    }
}

/// Runs against a live engine; see `LiveConfig`.
final class TransferLiveTests: ScratchTestCase {
    private func retrying<T>(_ work: () async throws -> T) async throws -> T {
        // New chunks are checked in the background, and can't be downloaded until then.
        for _ in 0..<20 {
            do { return try await work() } catch { try await Task.sleep(for: .milliseconds(250)) }
        }
        return try await work()
    }

    func testUploadCopyMoveAndSaveAFolder() async throws {
        let session = try await LiveSession.signIn(try LiveConfig.load())
        let drives = DriveService(apollo: session.apollo)
        let transfers = FileTransfers(client: session.sdk)
        let root = try await drives.driveRoots()[0]
        let home = try await drives.createFolder(parentId: root.id, name: "Transfers \(UUID().uuidString.prefix(6))")

        try write("src/Trip/a.txt", "aaa")
        try write("src/Trip/Deep/b.txt", "bbb")
        let id = UUID().uuidString
        let job = UploadJob(parentId: home, tree: try LocalTree([scratch.appending(path: "src/Trip")]))
        let (failures, leftover) = try await transfers.upload(job, id: id)
        XCTAssertTrue(failures.isEmpty && leftover.isEmpty, "\(failures)")
        let trip = try await drives.allEntries(inFolder: home)[0]
        XCTAssertEqual(trip.name, "Trip")
        let a = try await XCTUnwrapAsync(try await drives.allEntries(inFolder: trip.id).first { $0.name == "a.txt" })

        try await drives.copyFile(id: a.id, to: trip.id, name: DriveName.copy(of: a.name, avoiding: ["a.txt"]))
        try await drives.copyFile(id: a.id, to: home, name: a.name)
        try await drives.move(id: a.id, to: home)
        let names = try await drives.allEntries(inFolder: trip.id).map(\.name)
        XCTAssertEqual(Set(names), ["Deep", "a copy.txt"])

        let out = scratch.appending(path: "out")
        try FileManager.default.createDirectory(at: out, withIntermediateDirectories: true)
        try await retrying {
            let failed = try await transfers.save([trip.id], into: out, id: UUID().uuidString)
            if !failed.isEmpty { throw URLError(.cannotOpenFile) }
        }
        let saved = try FileManager.default.contentsOfDirectory(atPath: out.path()).sorted().last!
        XCTAssertEqual(read("out/\(saved)/a copy.txt"), "aaa")
        XCTAssertEqual(read("out/\(saved)/Deep/b.txt"), "bbb")

        let details = try await drives.details(id: trip.id)
        XCTAssertEqual(details.path.map(\.id), [root.id, home])

        // A preview is downloaded once per version.
        let cache = PreviewCache(directory: scratch.appending(path: "cache"))
        let url = try await retrying { try await cache.download(a, with: transfers, progress: Progress(totalUnitCount: -1)) }
        XCTAssertEqual(try String(contentsOf: url, encoding: .utf8), "aaa")
        XCTAssertEqual(url.lastPathComponent, "a.txt")
        XCTAssertEqual(cache.file(for: a), url)
        cache.prune(olderThan: 3600)
        XCTAssertNotNil(cache.file(for: a))
        cache.prune(olderThan: 0)
        XCTAssertNil(cache.file(for: a))

        // What a player does.
        let stream = try await session.sdk.files().createDownloadSession(fileId: a.id, versionId: a.versionId)
        let piece = try await stream.readRange(start: 1, end: 100)
        XCTAssertEqual(piece, Data("aa".utf8))
    }

    private func XCTUnwrapAsync<T>(_ value: T?) async throws -> T { try XCTUnwrap(value) }

    func testDevicesAreListedAndRevoked() async throws {
        let cfg = try LiveConfig.load()
        let one = try await LiveSession.signIn(cfg)
        let two = try await LiveSession.signIn(cfg)
        let clients = try await one.sdk.auth().listClients()
        XCTAssertEqual(clients.filter(\.current).map(\.id), [one.account.tokenId])
        let other = try XCTUnwrap(clients.first { $0.id == two.account.tokenId })
        XCTAssertEqual(other.kind, .device)

        try await one.sdk.auth().revokeClient(id: other.id)
        do {
            _ = try await two.sdk.auth().me()
            XCTFail("a revoked device must be signed out")
        } catch PlatriumError.Unauthorized {}
    }
}

/// Runs against a live engine; see `LiveConfig`.
final class FileVersionLiveTests: ScratchTestCase {
    func testVersionsAreRestoredNamedAndDeleted() async throws {
        let session = try await LiveSession.signIn(try LiveConfig.load())
        let drives = DriveService(apollo: session.apollo)
        let transfers = FileTransfers(client: session.sdk)
        let root = try await drives.driveRoots()[0]
        let url = scratch.appending(path: "notes.txt")
        try Data("one".utf8).write(to: url)
        let id = try await transfers.upload(url, named: "notes.txt", to: root.id, progress: Progress(totalUnitCount: -1))
        try Data("second".utf8).write(to: url)
        let second = try await transfers.replaceContents(of: id, with: url, named: "notes.txt", progress: Progress(totalUnitCount: -1))

        var versions = try await drives.versions(ofFile: id)
        XCTAssertEqual(versions.map(\.size), [6, 3])
        XCTAssertEqual(versions.map(\.isCurrent), [true, false])
        XCTAssertNotNil(versions[0].createdAt)

        try await drives.restoreVersion(versions[1].id, ofFile: id)
        versions = try await drives.versions(ofFile: id)
        XCTAssertEqual(versions.map(\.size), [3, 6, 3])
        XCTAssertEqual(versions.map(\.isCurrent), [true, false, false])
        let entry = try await drives.entry(id: id)
        XCTAssertEqual(entry.versionId, versions[0].id)
        XCTAssertEqual(entry.size, 3)

        try await drives.renameVersion(second, ofFile: id, to: "Second")
        versions = try await drives.versions(ofFile: id)
        XCTAssertEqual(versions[1].name, "Second")
        try await drives.renameVersion(second, ofFile: id, to: "")
        versions = try await drives.versions(ofFile: id)
        XCTAssertNil(versions[1].name)

        do {
            try await drives.deleteVersion(versions[0].id, ofFile: id)
            XCTFail("the current version was deleted")
        } catch is SharingError {}
        try await drives.deleteVersion(second, ofFile: id)
        versions = try await drives.versions(ofFile: id)
        XCTAssertEqual(versions.map(\.size), [3, 3])
    }
}

/// Runs against a live engine; see `LiveConfig`.
final class MediaStreamLiveTests: ScratchTestCase {
    func testASoundPlaysWithoutBeingDownloaded() async throws {
        let session = try await LiveSession.signIn(try LiveConfig.load())
        let root = try await DriveService(apollo: session.apollo).driveRoots()[0]
        let url = scratch.appending(path: "tone.wav")
        let seconds = 60
        do {
            let format = try XCTUnwrap(AVAudioFormat(standardFormatWithSampleRate: 44100, channels: 2))
            let file = try AVAudioFile(forWriting: url, settings: format.settings)
            let buffer = try XCTUnwrap(AVAudioPCMBuffer(pcmFormat: format, frameCapacity: AVAudioFrameCount(44100)))
            buffer.frameLength = buffer.frameCapacity
            for _ in 0..<seconds { try file.write(from: buffer) }
        }
        let id = try await FileTransfers(client: session.sdk).upload(url, named: "tone.wav", to: root.id, progress: Progress(totalUnitCount: -1))
        try await Task.sleep(for: .seconds(2)) // the server checks new chunks in the background
        let entry = try await DriveService(apollo: session.apollo).entry(id: id)
        XCTAssertTrue(MediaStream.canPlay(entry))

        let stream = try await MediaStream.open(entry, client: session.sdk)
        let duration = try await stream.asset.load(.duration)
        XCTAssertEqual(duration.seconds, Double(seconds), accuracy: 0.1)

        // Read from the middle, as a player does after seeking.
        let track = try await XCTUnwrapFirst(stream.asset.loadTracks(withMediaType: .audio))
        let reader = try AVAssetReader(asset: stream.asset)
        reader.timeRange = CMTimeRange(start: CMTime(value: 30, timescale: 1), duration: CMTime(value: 1, timescale: 1))
        let output = AVAssetReaderTrackOutput(track: track, outputSettings: [AVFormatIDKey: kAudioFormatLinearPCM])
        reader.add(output)
        XCTAssertTrue(reader.startReading())
        var samples = 0
        while let sample = output.copyNextSampleBuffer() { samples += CMSampleBufferGetNumSamples(sample) }
        XCTAssertEqual(reader.status, .completed, "\(String(describing: reader.error))")
        XCTAssertEqual(samples, 44100, accuracy: 4096)
    }

    private func XCTUnwrapFirst<T>(_ values: [T]) async throws -> T { try XCTUnwrap(values.first) }
}
