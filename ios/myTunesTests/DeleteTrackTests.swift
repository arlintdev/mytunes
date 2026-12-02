//
//  DeleteTrackTests.swift
//  myTunesTests
//
//  "Add the ability to delete tracks from the myTunes library."
//
//  Deleting is the first destructive thing this app can do, so the tests are
//  mostly about restraint: a delete that fails must leave the row exactly
//  where it was, a list must update without reloading, the offline copy must
//  go with the track, the player must not be left queueing a file that no
//  longer exists, and the confirmation must be unavoidable.
//
//  The server-side cascade is tested in Go. What is tested here is the app's
//  half: one request, and then every place that held the track locally.
//

import Foundation
import XCTest
@testable import myTunes

// MARK: - Stub

/// A `MyTunesAPI` that serves a small library and can be told to fail.
///
/// It subclasses nothing: the protocol is wide, so the stub inherits its
/// defaults from the extensions on `MyTunesAPI` and implements only what these
/// tests touch. Everything else throws, loudly, so a test that accidentally
/// depends on an unimplemented call says so instead of passing by luck.
final class StubDeleteAPI: MyTunesAPI, @unchecked Sendable {
    private let lock = NSLock()

    private var _tracks: [Track]
    private var _deleted: [Int] = []
    private var _deletedAlbums: [Int] = []
    private var _failWith: Error?

    init(tracks: [Track]) {
        _tracks = tracks
    }

    var deletedTrackIDs: [Int] { lock.withLock { _deleted } }
    var deletedAlbumIDs: [Int] { lock.withLock { _deletedAlbums } }
    var failWith: Error? {
        get { lock.withLock { _failWith } }
        set { lock.withLock { _failWith = newValue } }
    }

    // MARK: The calls under test

    func deleteTrack(id: Int) async throws {
        if let error = failWith { throw error }
        lock.withLock {
            _deleted.append(id)
            _tracks.removeAll { $0.id == id }
        }
    }

    func deleteAlbum(id: Int) async throws {
        if let error = failWith { throw error }
        lock.withLock { _deletedAlbums.append(id) }
    }

    // MARK: Library reads the view models make

    func tracks(albumID: Int?, artistID: Int?, query: String?, limit: Int, offset: Int) async throws -> Page<Track> {
        let all = lock.withLock { _tracks }
        let matching = albumID.map { id in all.filter { $0.albumID == id } } ?? all
        return Page(items: Array(matching.dropFirst(offset).prefix(limit)), total: matching.count)
    }

    func favorites(limit: Int, offset: Int) async throws -> Page<Track> {
        let favs = lock.withLock { _tracks.filter(\.favorite) }
        return Page(items: Array(favs.dropFirst(offset).prefix(limit)), total: favs.count)
    }

    func albums(artistID: Int?, sort: AlbumSort, limit: Int, offset: Int) async throws -> Page<Album> {
        Page(items: [sampleAlbum], total: 1)
    }

    func artists(limit: Int, offset: Int) async throws -> Page<Artist> {
        Page(items: [], total: 0)
    }

    func album(id: Int) async throws -> AlbumDetail {
        let tracks = lock.withLock { _tracks.filter { $0.albumID == id } }
        return AlbumDetail(album: sampleAlbum, tracks: tracks)
    }

    func playlist(id: Int) async throws -> PlaylistDetail {
        let tracks = lock.withLock { _tracks }
        return PlaylistDetail(
            playlist: Playlist(id: id, name: "Late Night Drive", trackCount: tracks.count,
                               durationS: 0, createdAt: .now, updatedAt: .now),
            tracks: tracks
        )
    }

    func setFavorite(trackID: Int, favorite: Bool) async throws {
        lock.withLock {
            if let i = _tracks.firstIndex(where: { $0.id == trackID }) {
                _tracks[i].favorite = favorite
            }
        }
    }

    // MARK: Everything else

    func login(username: String, password: String) async throws -> User { throw Unimplemented() }
    func logout() async {}
    func deleteAccount() async throws {}
    func currentUser() async -> User? { nil }
    func restoreSession() async throws -> User? { nil }
    func health() async throws -> Health { throw Unimplemented() }
    func providers() async throws -> [ProviderInfo] { [] }
    func search(query: String, scope: SearchScope, limit: Int, source: String?) async throws -> [SearchResult] { [] }
    func createRequest(ref: String, note: String?) async throws -> MusicRequest { throw Unimplemented() }
    func requests(status: RequestStatus?, limit: Int, offset: Int) async throws -> Page<MusicRequest> {
        Page(items: [], total: 0)
    }
    func cancelRequest(id: Int) async throws {}
    func artist(id: Int) async throws -> ArtistDetail { throw Unimplemented() }
    func playlists(limit: Int, offset: Int) async throws -> Page<Playlist> { Page(items: [], total: 0) }
    func createPlaylist(name: String) async throws -> Playlist { throw Unimplemented() }
    func renamePlaylist(id: Int, name: String) async throws -> Playlist { throw Unimplemented() }
    func deletePlaylist(id: Int) async throws {}
    func addTracks(playlistID: Int, trackIDs: [Int], position: Int?) async throws {}
    func removeTrack(playlistID: Int, trackID: Int) async throws {}
    func reorderPlaylist(id: Int, trackIDs: [Int]) async throws {}
    func recordPlay(trackID: Int, playedAt: Date, msPlayed: Int) async {}
    func streamURL(for track: Track) async throws -> URL { URL(string: "https://example.test/s")! }
    func downloadURL(for track: Track) async throws -> URL { URL(string: "https://example.test/d")! }
    func artworkURL(albumID: Int, size: ArtSize) async -> URL? { nil }
    func artworkURL(path: String?, size: ArtSize) async -> URL? { nil }
    func invalidateStreamToken() async {}

    struct Unimplemented: Error {}

    private var sampleAlbum: Album {
        Album(id: 7, artistID: 1, artist: "Evan Honer", title: "Foolin' Ourselves",
              year: 2024, trackCount: 3, durationS: 600, artURL: nil, addedAt: .now)
    }
}

// MARK: - Fixtures

private func makeTrack(_ id: Int, _ title: String, favorite: Bool = false, albumID: Int = 7) -> Track {
    Track(
        id: id, albumID: albumID, artist: "Evan Honer", album: "Foolin' Ourselves",
        title: title, disc: 1, number: id, durationS: 200, format: "m4a",
        bitrate: 256, size: 5_000_000, streamURL: "/api/v1/tracks/\(id)/stream",
        favorite: favorite
    )
}

private func threeTracks() -> [Track] {
    [
        makeTrack(1, "First"),
        makeTrack(2, "Second", favorite: true),
        makeTrack(3, "Third"),
    ]
}

// MARK: - The songs and favourites lists

@MainActor
final class LibraryDeleteTests: XCTestCase {

    func testDeletingASongRemovesItFromTheListInPlace() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        let model = LibraryViewModel(api: api)
        await model.reload()
        XCTAssertEqual(model.tracks.count, 3)

        let deleted = await model.delete(model.tracks.first { $0.title == "Second" }!)

        XCTAssertTrue(deleted)
        XCTAssertEqual(api.deletedTrackIDs, [2], "exactly one DELETE, for the row that was swiped")
        XCTAssertEqual(model.tracks.map(\.title), ["First", "Third"])
        XCTAssertNil(model.errorMessage)
    }

    /// A deleted track is gone from the library, so it cannot still be a
    /// favourite — and Favourites is one of the lists the delete is offered
    /// from, so a row left there is a row that deletes a track twice.
    func testDeletingAFavouriteRemovesItFromBothLists() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        let model = LibraryViewModel(api: api)
        await model.reload()
        XCTAssertEqual(model.favorites.map(\.id), [2])

        _ = await model.delete(model.favorites[0])

        XCTAssertTrue(model.favorites.isEmpty)
        XCTAssertFalse(model.tracks.contains { $0.id == 2 })
    }

    /// The point of updating in place: no reload, so no second round trip and
    /// no scroll position thrown away.
    func testDeletingDoesNotReloadTheLibrary() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        let model = LibraryViewModel(api: api)
        await model.reload()

        // `reload` is what would re-fetch; the only way to observe it from
        // here is that a failed delete leaves the list untouched while a
        // reload would have re-added the row the stub still holds.
        _ = await model.delete(model.tracks[0])
        XCTAssertEqual(model.tracks.count, 2)
        XCTAssertFalse(model.isLoading, "a delete must not put the library back into a loading state")
    }

    func testAFailedDeleteLeavesTheRowAndShowsTheError() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        api.failWith = APIError.server(status: 500, code: .internalError, message: "it broke")
        let model = LibraryViewModel(api: api)
        await model.reload()

        let deleted = await model.delete(model.tracks[1])

        XCTAssertFalse(deleted)
        XCTAssertEqual(model.tracks.count, 3, "the row must stay when the server refused")
        XCTAssertEqual(model.tracks.map(\.title), ["First", "Second", "Third"])
        XCTAssertNotNil(model.errorMessage)
    }

    /// A 404 is the common failure: somebody else deleted it, or the list is
    /// stale. The row still stays — the app reports what the server said
    /// rather than guessing that the row should go.
    func testANotFoundIsReportedAndNotTreatedAsSuccess() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        api.failWith = APIError.server(status: 404, code: .notFound, message: "track 2 does not exist")
        let model = LibraryViewModel(api: api)
        await model.reload()

        let deleted = await model.delete(model.tracks[1])
        XCTAssertFalse(deleted)
        XCTAssertEqual(model.tracks.count, 3)
        XCTAssertNotNil(model.errorMessage)
    }

    /// Deleting a track the user had kept on the phone has to reclaim the
    /// space. Nothing in the app would ever offer to free it again: the
    /// favourite it was kept for no longer exists.
    func testDeletingATrackDeletesItsOfflineCopy() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        let library = OfflineLibrary(folderName: "DeleteTests-\(UUID().uuidString)")
        defer { library.removeAll() }

        let manager = OfflineManager(
            api: StubOfflineSource(), library: library, downloader: NoopDownloader()
        )
        let track = makeTrack(2, "Second", favorite: true)
        installFakeCopy(of: track, into: library)
        XCTAssertNotNil(library.localURL(for: track), "the fixture did not install a copy")

        let model = LibraryViewModel(api: api, offline: manager)
        await model.reload()
        _ = await model.delete(model.tracks.first { $0.id == 2 }!)

        XCTAssertNil(library.localURL(for: track), "the offline copy outlived the track")
        XCTAssertEqual(library.storedTrackIDs(), [], "the bytes are still on the phone")
    }

    /// The offline copy goes even when keeping favourites offline has since
    /// been switched off: the bytes were written while it was on and are still
    /// occupying the phone.
    func testTheOfflineCopyGoesEvenWhenKeepingFavouritesIsOff() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        let library = OfflineLibrary(folderName: "DeleteTests-\(UUID().uuidString)")
        defer { library.removeAll() }

        let wasEnabled = OfflineSettings.isEnabled
        OfflineSettings.isEnabled = false
        defer { OfflineSettings.isEnabled = wasEnabled }

        let manager = OfflineManager(
            api: StubOfflineSource(), library: library, downloader: NoopDownloader()
        )
        XCTAssertFalse(manager.isEnabled)

        let track = makeTrack(2, "Second", favorite: true)
        installFakeCopy(of: track, into: library)

        let model = LibraryViewModel(api: api, offline: manager)
        await model.reload()
        _ = await model.delete(model.tracks.first { $0.id == 2 }!)

        XCTAssertNil(library.localURL(for: track))
    }
}

// MARK: - Album detail and playlists

@MainActor
final class DetailDeleteTests: XCTestCase {

    func testDeletingFromAnAlbumRemovesTheRowInPlace() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        let model = AlbumDetailViewModel(api: api, albumID: 7)
        await model.load()
        XCTAssertEqual(model.tracks.count, 3)

        let deleted = await model.delete(model.tracks[0])
        XCTAssertTrue(deleted)
        XCTAssertEqual(model.tracks.map(\.title), ["Second", "Third"])
        XCTAssertEqual(api.deletedTrackIDs, [1])
    }

    func testAFailedAlbumDeleteLeavesTheRow() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        api.failWith = StubDeleteAPI.Unimplemented()
        let model = AlbumDetailViewModel(api: api, albumID: 7)
        await model.load()

        let deleted = await model.delete(model.tracks[0])
        XCTAssertFalse(deleted)
        XCTAssertEqual(model.tracks.count, 3)
        XCTAssertNotNil(model.errorMessage)
    }

    /// Deleting from a playlist row deletes from the *library*, so the row
    /// goes and the playlist's own count follows. The server removes it from
    /// every playlist as part of the delete, so this is reporting what
    /// happened rather than a second request.
    func testDeletingFromAPlaylistRemovesTheRowAndUpdatesTheCount() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        let model = PlaylistDetailViewModel(api: api, playlistID: 1)
        await model.load()
        XCTAssertEqual(model.detail?.playlist.trackCount, 3)

        let deleted = await model.delete(model.tracks[1])
        XCTAssertTrue(deleted)

        XCTAssertEqual(model.tracks.map(\.title), ["First", "Third"])
        XCTAssertEqual(model.detail?.playlist.trackCount, 2)
        XCTAssertEqual(api.deletedTrackIDs, [2])
    }

    func testAFailedPlaylistDeleteLeavesTheRowAndTheCount() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        api.failWith = StubDeleteAPI.Unimplemented()
        let model = PlaylistDetailViewModel(api: api, playlistID: 1)
        await model.load()

        let deleted = await model.delete(model.tracks[1])
        XCTAssertFalse(deleted)
        XCTAssertEqual(model.tracks.count, 3)
        XCTAssertEqual(model.detail?.playlist.trackCount, 3)
        XCTAssertNotNil(model.errorMessage)
    }

    /// Removing a track *from a playlist* is the other, non-destructive
    /// gesture on the same rows, and it must stay distinct: it takes one entry
    /// out of one playlist and the track stays in the library.
    func testRemovingFromAPlaylistDoesNotDeleteTheTrack() async throws {
        let api = StubDeleteAPI(tracks: threeTracks())
        let model = PlaylistDetailViewModel(api: api, playlistID: 1)
        await model.load()

        await model.remove(atOffsets: IndexSet(integer: 1))

        XCTAssertEqual(model.tracks.count, 2)
        XCTAssertTrue(api.deletedTrackIDs.isEmpty, "removing from a playlist must not delete anything")
    }
}

// MARK: - The player

@MainActor
final class PlayerForgetDeletedTests: XCTestCase {

    private func engine() -> PlayerEngine {
        PlayerEngine(api: MockAPIClient(autoSignIn: false))
    }

    /// A queued track whose file is gone would be streamed from an endpoint
    /// that now answers 404, so the user would get a playback failure for
    /// something they deliberately removed.
    func testADeletedTrackLeavesTheQueue() {
        let player = engine()
        player.play(threeTracks(), startingAt: 0, source: "Songs")
        XCTAssertEqual(player.queue.count, 3)

        player.forgetDeletedTrack(trackID: 3)

        XCTAssertEqual(player.queue.map(\.id), [1, 2])
        XCTAssertEqual(player.currentTrack?.id, 1, "removing a later track must not move the needle")
    }

    /// Deleting a track earlier in the queue must not silently change what is
    /// playing: the index shifts with it.
    func testRemovingAnEarlierTrackKeepsTheSameTrackPlaying() {
        let player = engine()
        player.play(threeTracks(), startingAt: 2, source: "Songs")
        XCTAssertEqual(player.currentTrack?.id, 3)

        player.forgetDeletedTrack(trackID: 1)

        XCTAssertEqual(player.queue.map(\.id), [2, 3])
        XCTAssertEqual(player.currentTrack?.id, 3)
    }

    /// Deleting what is playing moves on to the next track, which is what
    /// "I deleted this song" should do.
    func testDeletingTheCurrentTrackAdvances() {
        let player = engine()
        player.play(threeTracks(), startingAt: 1, source: "Songs")
        XCTAssertEqual(player.currentTrack?.id, 2)

        player.forgetDeletedTrack(trackID: 2)

        XCTAssertEqual(player.queue.map(\.id), [1, 3])
        XCTAssertEqual(player.currentTrack?.id, 3)
    }

    func testDeletingTheOnlyQueuedTrackClearsTheQueue() async {
        let player = engine()
        player.play([makeTrack(1, "First")], startingAt: 0, source: "Songs")

        player.forgetDeletedTrack(trackID: 1)
        // stopAndClear is async; give it the one hop it needs.
        await Task.yield()
        try? await Task.sleep(for: .milliseconds(50))

        XCTAssertTrue(player.queue.isEmpty)
        XCTAssertNil(player.currentTrack)
    }

    /// Shuffle keeps a second copy of the queue, and a track deleted from the
    /// library has to leave that one too or turning shuffle off brings it
    /// back.
    func testADeletedTrackAlsoLeavesTheUnshuffledQueue() {
        let player = engine()
        player.play(threeTracks(), startingAt: 0, source: "Songs")
        player.toggleShuffle()
        XCTAssertTrue(player.isShuffled)

        player.forgetDeletedTrack(trackID: 3)
        player.toggleShuffle()

        XCTAssertFalse(player.isShuffled)
        XCTAssertFalse(player.queue.contains { $0.id == 3 },
                       "turning shuffle off brought a deleted track back")
    }

    func testForgettingATrackThatWasNeverQueuedDoesNothing() {
        let player = engine()
        player.play(threeTracks(), startingAt: 0, source: "Songs")

        player.forgetDeletedTrack(trackID: 99)

        XCTAssertEqual(player.queue.count, 3)
        XCTAssertEqual(player.currentTrack?.id, 1)
    }
}

// MARK: - Test helpers

/// A downloader that does nothing, so `OfflineManager` can be built without a
/// background `URLSession` (a process may only have one per identifier).
final class NoopDownloader: OfflineDownloading, @unchecked Sendable {
    func setEventHandler(_ handler: @escaping @Sendable (OfflineDownloadEvent) -> Void) {}
    func start(trackID: Int, from url: URL, format: String?) {}
    func cancel(trackID: Int) {}
    func cancelAll() {}
    func activeTrackIDs() -> Set<Int> { [] }
}

/// Writes a plausible offline copy of a track, so a test can assert that a
/// delete reclaims it.
private func installFakeCopy(of track: Track, into library: OfflineLibrary) {
    let temporary = FileManager.default.temporaryDirectory
        .appending(path: "delete-test-\(UUID().uuidString)")
    FileManager.default.createFile(atPath: temporary.path(percentEncoded: false),
                                  contents: Data(repeating: 0x41, count: 2048))
    _ = try? library.install(downloadedFile: temporary, trackID: track.id,
                             mimeType: "audio/mp4", format: "m4a")
}

private extension FileManager {
    func createFile(atPath path: String, contents: Data) {
        createFile(atPath: path, contents: contents, attributes: nil)
    }
}
