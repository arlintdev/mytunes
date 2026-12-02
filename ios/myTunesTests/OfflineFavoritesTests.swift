//
//  OfflineFavoritesTests.swift
//  myTunesTests
//
//  "the iphone app needs an offline for favorites optionally."
//
//  One switch, and then favouriting a track is what keeps it. The parts worth
//  testing are the ones that go wrong quietly: a track downloaded twice, a
//  download left running after the switch went off, a file deleted that was
//  still wanted, a stream token that expired between queueing and transferring,
//  and bytes written somewhere iOS is entitled to delete.
//

import Foundation
import XCTest
@testable import myTunes

// MARK: - Stubs

/// The three methods the offline store actually needs from the server.
final class StubOfflineSource: OfflineSource, @unchecked Sendable {
    private let lock = NSLock()
    private var _favorites: [Track] = []
    private var _tokenGeneration = 1
    private var _invalidateCount = 0
    private var _failNextURL = false
    private var _favoritesFail = false

    var favoritesRead: [Track] {
        get { lock.withLock { _favorites } }
        set { lock.withLock { _favorites = newValue } }
    }
    var invalidateCount: Int { lock.withLock { _invalidateCount } }
    var tokenGeneration: Int { lock.withLock { _tokenGeneration } }
    var failNextURL: Bool {
        get { lock.withLock { _failNextURL } }
        set { lock.withLock { _failNextURL = newValue } }
    }
    var favoritesFail: Bool {
        get { lock.withLock { _favoritesFail } }
        set { lock.withLock { _favoritesFail = newValue } }
    }

    func favorites(limit: Int, offset: Int) async throws -> Page<Track> {
        if lock.withLock({ _favoritesFail }) {
            throw APIError.transport("offline")
        }
        let all = lock.withLock { _favorites }
        return Page(items: Array(all.dropFirst(offset).prefix(limit)), total: all.count)
    }

    func downloadURL(for track: Track) async throws -> URL {
        let shouldFail = lock.withLock {
            let value = _failNextURL
            _failNextURL = false
            return value
        }
        if shouldFail { throw APIError.transport("no route to host") }
        let generation = lock.withLock { _tokenGeneration }
        return URL(string: "https://mytunes.invalid/api/v1/tracks/\(track.id)/stream?token=t\(generation)")!
    }

    func invalidateStreamToken() async {
        lock.withLock {
            _invalidateCount += 1
            _tokenGeneration += 1
        }
    }
}

/// A downloader that records instead of transferring, and that a test can
/// finish, fail or 401 at will.
final class FakeDownloader: OfflineDownloading, @unchecked Sendable {
    private let lock = NSLock()
    private var handler: (@Sendable (OfflineDownloadEvent) -> Void)?
    private var _started: [(trackID: Int, url: URL, format: String?)] = []
    private var _cancelled: [Int] = []
    private var _cancelAllCount = 0
    private var _active: Set<Int> = []

    var started: [(trackID: Int, url: URL, format: String?)] { lock.withLock { _started } }
    var startedIDs: [Int] { started.map(\.trackID) }
    var cancelled: [Int] { lock.withLock { _cancelled } }
    var cancelAllCount: Int { lock.withLock { _cancelAllCount } }

    func setEventHandler(_ handler: @escaping @Sendable (OfflineDownloadEvent) -> Void) {
        lock.withLock { self.handler = handler }
    }

    func start(trackID: Int, from url: URL, format: String?) {
        lock.withLock {
            _started.append((trackID, url, format))
            _active.insert(trackID)
        }
    }

    func cancel(trackID: Int) {
        lock.withLock {
            _cancelled.append(trackID)
            _active.remove(trackID)
        }
    }

    func cancelAll() {
        lock.withLock {
            _cancelAllCount += 1
            _active = []
        }
    }

    func activeTrackIDs() -> Set<Int> { lock.withLock { _active } }

    // MARK: Driving

    private func emit(_ event: OfflineDownloadEvent) {
        let handler = lock.withLock { self.handler }
        handler?(event)
    }

    func report(progress fraction: Double, for trackID: Int) {
        emit(.progress(trackID: trackID, fraction: fraction))
    }

    /// Writes real bytes through the real library, so what the manager reports
    /// as used space is measured rather than asserted.
    func finish(trackID: Int, bytes: Int, into library: OfflineLibrary) throws {
        let temporary = FileManager.default.temporaryDirectory
            .appending(path: "fake-download-\(trackID)-\(UUID().uuidString)")
        try Data(repeating: 0x41, count: bytes).write(to: temporary)
        try library.install(
            downloadedFile: temporary, trackID: trackID,
            mimeType: "audio/mp4", format: nil
        )
        lock.withLock { _ = _active.remove(trackID) }
        emit(.finished(trackID: trackID, outcome: .installed(bytes: Int64(bytes))))
    }

    func finish(trackID: Int, outcome: OfflineDownloadOutcome) {
        lock.withLock { _ = _active.remove(trackID) }
        emit(.finished(trackID: trackID, outcome: outcome))
    }
}

// MARK: - Sample tracks

private func sampleTrack(_ id: Int, size: Int? = 3_000_000, favorite: Bool = true) -> Track {
    Track(
        id: id, albumID: 1, artist: "An Artist", album: "An Album",
        title: "Track \(id)", number: id, durationS: 180,
        format: "m4a", bitrate: 128, size: size, favorite: favorite
    )
}

// MARK: - Where the bytes live

final class OfflineLibraryTests: XCTestCase {

    private var library = OfflineLibrary(folderName: "LibraryTests-\(UUID().uuidString)")

    override func setUp() {
        super.setUp()
        library = OfflineLibrary(folderName: "LibraryTests-\(UUID().uuidString)")
    }

    override func tearDown() {
        library.removeAll()
        super.tearDown()
    }

    private func writeDownload(bytes: Int = 64) throws -> URL {
        let url = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
        try Data(repeating: 0x42, count: bytes).write(to: url)
        return url
    }

    /// The directory decision, as a test. iOS purges Caches under storage
    /// pressure, which would make the music vanish exactly when the phone is
    /// full — the moment the user is most glad to have it.
    func testFilesLiveInApplicationSupportAndNotInCaches() throws {
        let directory = try library.directory()
        let path = directory.path(percentEncoded: false)
        XCTAssertTrue(path.contains("Application Support"), path)
        XCTAssertFalse(path.contains("/Caches/"), path)
    }

    /// Re-downloadable audio has no business in an iCloud backup.
    func testTheFolderIsExcludedFromBackup() throws {
        let directory = try library.directory()
        let excluded = try directory.resourceValues(forKeys: [.isExcludedFromBackupKey])
            .isExcludedFromBackup
        XCTAssertEqual(excluded, true)
    }

    func testInstallingNamesTheFileFromTheContentType() throws {
        let source = try writeDownload()
        let installed = try library.install(
            downloadedFile: source, trackID: 101, mimeType: "audio/flac", format: "m4a"
        )

        XCTAssertEqual(installed.lastPathComponent, "track-101.flac")
        XCTAssertEqual(library.localURL(forTrackID: 101), installed)
        XCTAssertFalse(
            FileManager.default.fileExists(atPath: source.path(percentEncoded: false)),
            "the downloaded file is moved, not copied"
        )
    }

    /// Re-downloading a track that is already kept has to work, including when
    /// the new copy arrives under a different extension.
    func testReinstallingReplacesTheOldCopy() throws {
        try library.install(
            downloadedFile: try writeDownload(bytes: 16), trackID: 7,
            mimeType: "audio/mpeg", format: nil
        )
        try library.install(
            downloadedFile: try writeDownload(bytes: 32), trackID: 7,
            mimeType: "audio/mp4", format: nil
        )

        XCTAssertEqual(library.storedTrackIDs(), [7])
        XCTAssertEqual(library.localURL(forTrackID: 7)?.lastPathComponent, "track-7.m4a")
        XCTAssertEqual(library.totalBytes(), 32)
    }

    /// What a download interrupted at the worst possible moment would leave.
    func testAZeroLengthFileCountsAsAbsent() throws {
        let directory = try library.directory()
        FileManager.default.createEmptyFile(at: directory.appending(path: "track-9.m4a"))

        XCTAssertNil(library.localURL(forTrackID: 9))
    }

    /// The half-written name is deliberately one nothing will try to play.
    func testStagingFilesAreNeitherPlayedNorCounted() throws {
        let directory = try library.directory()
        try Data(repeating: 0, count: 10).write(to: directory.appending(path: "incoming-5-abc.part"))

        XCTAssertNil(library.localURL(forTrackID: 5))
        XCTAssertEqual(library.storedTrackIDs(), [])

        library.removeStagingFiles()
        XCTAssertEqual(library.totalBytes(), 0)
    }

    /// `track-1.` must not be found by a lookup for track 12, or the other way
    /// round.
    func testIdsAreNotConfusedWithOneAnotherByPrefix() throws {
        try library.install(downloadedFile: try writeDownload(), trackID: 1, mimeType: "audio/mp4", format: nil)
        try library.install(downloadedFile: try writeDownload(), trackID: 12, mimeType: "audio/mp4", format: nil)

        XCTAssertEqual(library.localURL(forTrackID: 1)?.lastPathComponent, "track-1.m4a")
        XCTAssertEqual(library.localURL(forTrackID: 12)?.lastPathComponent, "track-12.m4a")

        library.remove(trackID: 1)
        XCTAssertNil(library.localURL(forTrackID: 1))
        XCTAssertNotNil(library.localURL(forTrackID: 12), "removing track 1 must not take track 12 with it")
    }

    func testAccountingAddsUpAndRemoveAllClearsIt() throws {
        try library.install(downloadedFile: try writeDownload(bytes: 100), trackID: 1, mimeType: "audio/mp4", format: nil)
        try library.install(downloadedFile: try writeDownload(bytes: 250), trackID: 2, mimeType: "audio/mp4", format: nil)

        XCTAssertEqual(library.storedTrackIDs(), [1, 2])
        XCTAssertEqual(library.totalBytes(), 350)

        library.removeAll()
        XCTAssertEqual(library.storedTrackIDs(), [])
        XCTAssertEqual(library.totalBytes(), 0)
        XCTAssertNil(library.existingDirectory())
    }

    /// `AVURLAsset` works out what a local file is from its extension, so the
    /// order here matters: the response first, the contract's `format` second,
    /// and AAC last because that is what this library holds.
    func testTheExtensionComesFromTheResponseThenTheFormat() {
        XCTAssertEqual(OfflineLibrary.fileExtension(mimeType: "audio/flac", format: "mp3"), "flac")
        XCTAssertEqual(
            OfflineLibrary.fileExtension(mimeType: "audio/mpeg; charset=binary", format: nil), "mp3"
        )
        XCTAssertEqual(OfflineLibrary.fileExtension(mimeType: nil, format: "FLAC"), "flac")
        XCTAssertEqual(OfflineLibrary.fileExtension(mimeType: "application/octet-stream", format: "m4a"), "m4a")
        XCTAssertEqual(OfflineLibrary.fileExtension(mimeType: nil, format: nil), "m4a")
        XCTAssertEqual(OfflineLibrary.fileExtension(mimeType: nil, format: "something-odd"), "m4a")
    }

    /// An unknown size is treated as fine: refusing to keep a track because
    /// the server did not say how big it was would be worse than trying.
    func testRoomIsAssumedWhenTheSizeIsUnknown() {
        XCTAssertTrue(library.hasRoom(forAdditional: 0))
    }

    func testThereIsNoRoomForAFileLargerThanTheDisk() {
        XCTAssertFalse(library.hasRoom(forAdditional: 900 * 1_024 * 1_024 * 1_024))
    }
}

private extension FileManager {
    func createEmptyFile(at url: URL) {
        _ = createFile(atPath: url.path(percentEncoded: false), contents: Data())
    }
}

// MARK: - The policy

@MainActor
final class OfflineManagerTests: XCTestCase {

    private var library = OfflineLibrary()
    private var source = StubOfflineSource()
    private var downloader = FakeDownloader()
    private var manager: OfflineManager!

    override func setUp() async throws {
        try await super.setUp()
        library = OfflineLibrary(folderName: "ManagerTests-\(UUID().uuidString)")
        source = StubOfflineSource()
        downloader = FakeDownloader()
        OfflineSettings.isEnabled = false
        manager = OfflineManager(api: source, library: library, downloader: downloader)
    }

    override func tearDown() async throws {
        library.removeAll()
        OfflineSettings.isEnabled = false
        manager = nil
        try await super.tearDown()
    }

    /// Long enough for anything already in flight to land. Used to assert
    /// that something does *not* happen, which cannot be done by polling for
    /// it.
    private func settle() async {
        try? await Task.sleep(for: .milliseconds(150))
    }

    /// Download events reach the manager through a hop to the main actor, so
    /// assertions poll rather than assume.
    private func waitUntil(
        _ description: String,
        timeout: TimeInterval = 2,
        _ condition: @MainActor () -> Bool
    ) async {
        let deadline = Date().addingTimeInterval(timeout)
        while Date() < deadline {
            if condition() { return }
            try? await Task.sleep(for: .milliseconds(5))
        }
        XCTFail("timed out waiting until \(description)")
    }

    // MARK: Off by default

    func testNothingIsDownloadedUntilTheSwitchIsOn() async {
        XCTAssertFalse(manager.isEnabled)

        manager.favoriteChanged(sampleTrack(1), isFavorite: true)
        await settle()

        XCTAssertEqual(downloader.startedIDs, [])
    }

    // MARK: Turning it on

    func testTurningItOnFetchesEveryFavouriteExactlyOnce() async {
        source.favoritesRead = [sampleTrack(1), sampleTrack(2), sampleTrack(3)]

        await manager.setEnabled(true)
        await waitUntil("all three are queued") { self.downloader.startedIDs.count == 3 }

        XCTAssertEqual(downloader.startedIDs.sorted(), [1, 2, 3])
        // A second sync must not re-fetch what is already on its way.
        await manager.synchronise()
        await settle()
        XCTAssertEqual(downloader.startedIDs.count, 3)
    }

    func testFavouritingTheSameTrackTwiceDownloadsItOnce() async {
        await manager.setEnabled(true)
        let track = sampleTrack(42)

        manager.favoriteChanged(track, isFavorite: true)
        manager.favoriteChanged(track, isFavorite: true)
        await waitUntil("the track is queued") { self.downloader.startedIDs.contains(42) }
        await settle()

        XCTAssertEqual(downloader.startedIDs, [42])
    }

    /// The relaunch case: the file is already there and still a favourite, so
    /// nothing is fetched a second time.
    func testATrackAlreadyOnDiskIsNotFetchedAgain() async throws {
        try downloader.finish(trackID: 77, bytes: 1_024, into: library)
        source.favoritesRead = [sampleTrack(77)]

        await manager.setEnabled(true)
        await waitUntil("the state reflects the file on disk") { self.manager.states[77] == .stored }

        manager.favoriteChanged(sampleTrack(77), isFavorite: true)
        await settle()

        XCTAssertEqual(downloader.startedIDs, [])
        XCTAssertEqual(library.storedTrackIDs(), [77])
    }

    // MARK: Progress and completion

    func testAFinishedDownloadIsCountedAndMeasured() async throws {
        await manager.setEnabled(true)
        manager.favoriteChanged(sampleTrack(5), isFavorite: true)
        await waitUntil("it is queued") { self.downloader.startedIDs == [5] }

        downloader.report(progress: 0.5, for: 5)
        await waitUntil("progress is shown") { self.manager.states[5] == .downloading(0.5) }

        try downloader.finish(trackID: 5, bytes: 2_048, into: library)
        await waitUntil("it is stored") { self.manager.states[5] == .stored }
        await waitUntil("the space is accounted for") { self.manager.usedBytes == 2_048 }

        XCTAssertEqual(manager.storedCount, 1)
        XCTAssertFalse(manager.isWorking)
    }

    // MARK: Unfavouriting

    func testUnfavouritingCancelsTheDownloadAndReclaimsTheSpace() async throws {
        await manager.setEnabled(true)
        manager.favoriteChanged(sampleTrack(9), isFavorite: true)
        await waitUntil("it is queued") { self.downloader.startedIDs == [9] }
        try downloader.finish(trackID: 9, bytes: 4_096, into: library)
        await waitUntil("it is stored") { self.manager.states[9] == .stored }

        manager.favoriteChanged(sampleTrack(9, favorite: false), isFavorite: false)

        XCTAssertEqual(downloader.cancelled, [9])
        XCTAssertNil(library.localURL(forTrackID: 9))
        XCTAssertNil(manager.states[9])
        await waitUntil("the space is given back") { self.manager.usedBytes == 0 }
    }

    /// A favourite removed on another device, noticed at the next sync.
    func testSyncDeletesWhatIsNoLongerAFavourite() async throws {
        source.favoritesRead = [sampleTrack(1), sampleTrack(2)]
        await manager.setEnabled(true)
        await waitUntil("both are queued") { self.downloader.startedIDs.count == 2 }
        try downloader.finish(trackID: 1, bytes: 10, into: library)
        try downloader.finish(trackID: 2, bytes: 10, into: library)
        await waitUntil("both are stored") { self.library.storedTrackIDs() == [1, 2] }

        source.favoritesRead = [sampleTrack(1)]
        await manager.synchronise()

        XCTAssertEqual(library.storedTrackIDs(), [1])
        XCTAssertTrue(downloader.cancelled.contains(2))
    }

    // MARK: Turning it off

    func testTurningItOffCancelsRunningDownloadsAndDeletesEverything() async throws {
        source.favoritesRead = [sampleTrack(1), sampleTrack(2)]
        await manager.setEnabled(true)
        await waitUntil("both are queued") { self.downloader.startedIDs.count == 2 }
        try downloader.finish(trackID: 1, bytes: 512, into: library)
        await waitUntil("the first is stored") { self.manager.states[1] == .stored }

        // Track 2 is still in flight when the switch goes off.
        await manager.setEnabled(false)

        XCTAssertEqual(downloader.cancelAllCount, 1)
        XCTAssertEqual(library.storedTrackIDs(), [])
        XCTAssertTrue(manager.states.isEmpty)
        XCTAssertFalse(OfflineSettings.isEnabled, "the choice has to survive a relaunch")
        await waitUntil("the space is given back") { self.manager.usedBytes == 0 }
    }

    /// A download that reports in after the switch went off must not resurrect
    /// the folder.
    func testAnEventArrivingAfterTheSwitchWentOffIsHarmless() async throws {
        await manager.setEnabled(true)
        manager.favoriteChanged(sampleTrack(3), isFavorite: true)
        await waitUntil("it is queued") { self.downloader.startedIDs == [3] }

        await manager.setEnabled(false)
        downloader.finish(trackID: 3, outcome: .cancelled)
        await settle()

        XCTAssertNil(manager.states[3])
        XCTAssertEqual(library.storedTrackIDs(), [])
    }

    // MARK: The expired-token trap

    /// A media URL's `?token=` expires after an hour, so a background download
    /// queued near the edge comes back 401 with the file half written. It must
    /// be retried against a fresh token, not left as a silent failure.
    func testA401IsRetriedOnceWithAFreshToken() async throws {
        await manager.setEnabled(true)
        manager.favoriteChanged(sampleTrack(11), isFavorite: true)
        await waitUntil("it is queued") { self.downloader.startedIDs == [11] }
        XCTAssertTrue(downloader.started[0].url.absoluteString.contains("token=t1"))

        downloader.finish(trackID: 11, outcome: .unauthorized)
        await waitUntil("it is queued a second time") { self.downloader.startedIDs.count == 2 }

        XCTAssertEqual(source.invalidateCount, 1, "the stale token has to be thrown away")
        XCTAssertTrue(
            downloader.started[1].url.absoluteString.contains("token=t2"),
            "the retry has to carry a new token, not the one that just failed"
        )
    }

    /// A second refusal is a refusal, not an expiry. Retrying it forever would
    /// be a loop that empties the battery.
    func testASecondRefusalIsReportedRatherThanRetriedForever() async throws {
        await manager.setEnabled(true)
        manager.favoriteChanged(sampleTrack(12), isFavorite: true)
        await waitUntil("it is queued") { self.downloader.startedIDs.count == 1 }

        downloader.finish(trackID: 12, outcome: .unauthorized)
        await waitUntil("the retry goes out") { self.downloader.startedIDs.count == 2 }
        downloader.finish(trackID: 12, outcome: .unauthorized)
        await waitUntil("the second refusal is recorded") { self.manager.states[12] != .waiting }

        XCTAssertEqual(downloader.startedIDs.count, 2, "exactly one retry")
        XCTAssertEqual(manager.states[12], .failed("The server refused the download."))
        XCTAssertNotNil(manager.lastError, "a failure the user cannot see is worse than one they can")
    }

    // MARK: The other things that go wrong

    func testATrackTooBigForTheDiskIsNotEvenStarted() async {
        await manager.setEnabled(true)

        manager.favoriteChanged(sampleTrack(13, size: 900 * 1_024 * 1_024 * 1_024), isFavorite: true)

        XCTAssertEqual(downloader.startedIDs, [])
        XCTAssertEqual(manager.states[13], .failed("Not enough space"))
        XCTAssertNotNil(manager.lastError)
    }

    func testAnUnreachableServerLeavesTheKeptFilesAlone() async throws {
        source.favoritesRead = [sampleTrack(1)]
        await manager.setEnabled(true)
        await waitUntil("it is queued") { self.downloader.startedIDs == [1] }
        try downloader.finish(trackID: 1, bytes: 128, into: library)
        await waitUntil("it is stored") { self.manager.states[1] == .stored }

        source.favoritesFail = true
        await manager.synchronise()

        XCTAssertEqual(
            library.storedTrackIDs(), [1],
            "a sync that cannot read the favourites must not conclude that there are none"
        )
        XCTAssertEqual(manager.states[1], .stored)
    }

    func testAFailedURLIsReportedAgainstTheTrack() async {
        await manager.setEnabled(true)
        source.failNextURL = true

        manager.favoriteChanged(sampleTrack(14), isFavorite: true)
        await waitUntil("the failure lands") { self.manager.states[14] != .waiting }

        XCTAssertEqual(downloader.startedIDs, [])
        XCTAssertNotNil(manager.lastError)
    }

    // MARK: Sign-out

    func testSigningOutTakesTheBytesButNotThePreference() async throws {
        await manager.setEnabled(true)
        manager.favoriteChanged(sampleTrack(21), isFavorite: true)
        await waitUntil("it is queued") { self.downloader.startedIDs == [21] }
        try downloader.finish(trackID: 21, bytes: 64, into: library)
        await waitUntil("it is stored") { self.manager.states[21] == .stored }

        manager.purge()

        XCTAssertEqual(library.storedTrackIDs(), [], "ids and bytes belong to the server being left")
        XCTAssertTrue(manager.states.isEmpty)
        XCTAssertTrue(manager.isEnabled, "the user's choice is theirs; only the files go")
    }

    // MARK: Relaunch

    func testFilesFoundOnDiskAtLaunchAreAlreadyAccountedFor() async throws {
        try downloader.finish(trackID: 31, bytes: 777, into: library)

        let fresh = OfflineManager(api: source, library: library, downloader: downloader)

        XCTAssertEqual(fresh.states[31], .stored)
        await waitUntil("the usage is read") { fresh.usedBytes == 777 }
        XCTAssertEqual(fresh.storedCount, 1)
    }

    /// A download the session was still running when the app was killed is
    /// adopted, not started again beside itself.
    func testADownloadAdoptedFromAPreviousLaunchIsNotStartedTwice() async {
        await manager.setEnabled(true)
        downloader.start(trackID: 41, from: URL(string: "https://mytunes.invalid/x")!, format: nil)
        XCTAssertEqual(downloader.startedIDs, [41])

        manager.favoriteChanged(sampleTrack(41), isFavorite: true)
        await settle()

        XCTAssertEqual(downloader.startedIDs, [41])
        XCTAssertEqual(manager.states[41], .waiting)
    }
}

// MARK: - The player's half

@MainActor
final class OfflinePlaybackTests: XCTestCase {

    private var library = OfflineLibrary()

    override func setUp() async throws {
        try await super.setUp()
        library = OfflineLibrary(folderName: "PlaybackTests-\(UUID().uuidString)")
    }

    override func tearDown() async throws {
        library.removeAll()
        try await super.tearDown()
    }

    /// A real, playable file, so this is not a test about a path string.
    private func installRealAudio(for track: Track) async throws {
        let generated = try await DemoAudioFactory.shared.url(for: track)
        let copy = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
        try FileManager.default.copyItem(at: generated, to: copy)
        try library.install(downloadedFile: copy, trackID: track.id, mimeType: "audio/wav", format: nil)
    }

    private func makeEngine() -> PlayerEngine {
        PlayerEngine(
            api: MockAPIClient(autoSignIn: false),
            session: FakeAudioSession(),
            offline: library
        )
    }

    /// The part that makes the feature worth having: a kept track plays from
    /// the disk, and needs no token and no network to do it.
    func testAKeptTrackPlaysFromTheDisk() async throws {
        let track = sampleTrack(90_001)
        try await installRealAudio(for: track)
        let engine = makeEngine()

        engine.play(track)

        XCTAssertTrue(engine.isPlayingLocalCopy)
        await engine.stopAndClear()
    }

    /// Mid-queue: each track is resolved on its own, so a queue that mixes kept
    /// and unkept tracks plays each one the best way it can without reloading
    /// the queue.
    func testAQueueMixingKeptAndUnkeptTracksSwitchesPerTrack() async throws {
        let kept = sampleTrack(90_002)
        let streamed = sampleTrack(90_003)
        try await installRealAudio(for: kept)
        let engine = makeEngine()

        engine.play([kept, streamed], startingAt: 0)
        XCTAssertTrue(engine.isPlayingLocalCopy, "the first track is kept")

        engine.next()
        XCTAssertFalse(engine.isPlayingLocalCopy, "the second is not, and has to stream")

        engine.previous()
        XCTAssertTrue(engine.isPlayingLocalCopy, "and back again, with no queue reload")
        await engine.stopAndClear()
    }

    /// The fallback that makes preferring local files safe. A copy that will
    /// not play — corrupt, truncated, or named for a format its bytes are not —
    /// is thrown away and the track is streamed instead.
    func testAnUnplayableCopyIsDeletedAndTheTrackStreamed() async throws {
        let track = sampleTrack(90_004)
        try await installRealAudio(for: track)
        let engine = makeEngine()
        engine.play(track)
        XCTAssertTrue(engine.isPlayingLocalCopy)

        // What AVFoundation reports for a file it cannot make sense of.
        engine.handleItemFailure(code: -11_829, underlyingCode: nil, description: "unplayable")

        XCTAssertFalse(engine.isPlayingLocalCopy)
        XCTAssertNil(library.localURL(forTrackID: track.id), "the bad copy is not left to fail again")
        await engine.stopAndClear()
    }

    /// A track with no local copy is streamed, which is the behaviour the app
    /// had before any of this existed.
    func testATrackWithNoCopyIsStreamed() {
        let engine = makeEngine()

        engine.play(sampleTrack(90_005))

        XCTAssertFalse(engine.isPlayingLocalCopy)
    }
}
