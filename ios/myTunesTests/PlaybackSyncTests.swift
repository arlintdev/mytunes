//
//  PlaybackSyncTests.swift
//  myTunesTests
//
//  The bug these exist for: `PlaybackSync` captured the launch-time API client
//  and nothing pointed it at the one signing in creates. Every heartbeat then
//  went to the wrong place and failed — silently, by design — so the feature
//  was completely broken and looked exactly like a household with one device.
//
//  So the assertions are about the wiring rather than the loop: that replacing
//  the client is honoured, and that a failure is distinguishable from an empty
//  list.
//

import Foundation
import Testing
@testable import myTunes

/// Records what it was asked, and can be told to fail.
///
/// Conforms to the protocol rather than subclassing `MockAPIClient`, which is
/// an actor and cannot be inherited from. Everything it does not implement
/// comes from the extensions on `MyTunesAPI`, including the handoff defaults —
/// which is itself worth knowing: those defaults are what a stub and an older
/// server both fall back to.
private final class SpyAPI: MyTunesAPI, @unchecked Sendable {
    private let lock = NSLock()
    private var _reports: [PlaybackReport] = []

    var reports: [PlaybackReport] { lock.withLock { _reports } }
    var shouldFail = false
    var otherDevice: PlaybackDevice?

    func reportPlayback(_ report: PlaybackReport) async throws -> PlaybackState {
        lock.withLock { _reports.append(report) }
        if shouldFail {
            throw APIError.transport("no route to host")
        }
        if let otherDevice {
            return PlaybackState(
                isActive: false, devices: [otherDevice],
                activeDevice: otherDevice, resume: nil
            )
        }
        return PlaybackState(isActive: true, devices: [], activeDevice: nil, resume: nil)
    }

    // The rest of the protocol: never called by these tests.
    struct Unimplemented: Error {}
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
    func artists(limit: Int, offset: Int) async throws -> Page<Artist> { Page(items: [], total: 0) }
    func artist(id: Int) async throws -> ArtistDetail { throw Unimplemented() }
    func albums(artistID: Int?, sort: AlbumSort, limit: Int, offset: Int) async throws -> Page<Album> {
        Page(items: [], total: 0)
    }
    func album(id: Int) async throws -> AlbumDetail { throw Unimplemented() }
    func tracks(albumID: Int?, artistID: Int?, query: String?, limit: Int, offset: Int) async throws -> Page<Track> {
        Page(items: [], total: 0)
    }
    func favorites(limit: Int, offset: Int) async throws -> Page<Track> { Page(items: [], total: 0) }
    func setFavorite(trackID: Int, favorite: Bool) async throws {}
    func deleteTrack(id: Int) async throws {}
    func deleteAlbum(id: Int) async throws {}
    func playlists(limit: Int, offset: Int) async throws -> Page<Playlist> { Page(items: [], total: 0) }
    func playlist(id: Int) async throws -> PlaylistDetail { throw Unimplemented() }
    func createPlaylist(name: String) async throws -> Playlist { throw Unimplemented() }
    func renamePlaylist(id: Int, name: String) async throws -> Playlist { throw Unimplemented() }
    func deletePlaylist(id: Int) async throws {}
    func addTracks(playlistID: Int, trackIDs: [Int], position: Int?) async throws {}
    func removeTrack(playlistID: Int, trackID: Int) async throws {}
    func reorderPlaylist(id: Int, trackIDs: [Int]) async throws {}
    func recordPlay(trackID: Int, playedAt: Date, msPlayed: Int) async {}
    func streamURL(for track: Track) async throws -> URL { URL(string: "https://example.test/s")! }
    func artworkURL(albumID: Int, size: ArtSize) async -> URL? { nil }
    func artworkURL(path: String?, size: ArtSize) async -> URL? { nil }
    func invalidateStreamToken() async {}
}

@MainActor
struct PlaybackSyncTests {

    @Test("Replacing the client is what the heartbeat then uses")
    func replaceAPIIsHonoured() async {
        let first = SpyAPI()
        let second = SpyAPI()
        let player = PlayerEngine(api: first)
        let sync = PlaybackSync(api: first, player: player)

        // Signing in builds a fresh client. Before the fix nothing told the
        // sync about it, and it kept reporting to the launch-time one.
        sync.replaceAPI(second)
        await sync.beatForTesting()

        #expect(first.reports.isEmpty, "the old client was still being used")
        #expect(second.reports.count == 1, "the new client was not used")
    }

    @Test("A heartbeat carries this device's identity")
    func reportIdentifiesTheDevice() async {
        let api = SpyAPI()
        let player = PlayerEngine(api: api)
        let sync = PlaybackSync(api: api, player: player)

        await sync.beatForTesting()

        let report = api.reports.first
        #expect(report?.deviceID == DeviceIdentity.id)
        #expect(report?.deviceID.isEmpty == false)
        // Stable across calls: a device id that changed per heartbeat would
        // fill the user's list with one row per beat.
        await sync.beatForTesting()
        #expect(api.reports[0].deviceID == api.reports[1].deviceID)
    }

    @Test("Another device owning playback is reported as elsewhere")
    func elsewhereIsPopulated() async {
        let api = SpyAPI()
        api.otherDevice = PlaybackDevice(
            deviceID: "mac-1", name: "Mac mini", kind: "mac",
            isPlaying: true, isActive: true
        )
        let player = PlayerEngine(api: api)
        let sync = PlaybackSync(api: api, player: player)

        await sync.beatForTesting()

        #expect(sync.elsewhere?.name == "Mac mini")
        #expect(sync.isActive == false)
    }

    @Test("A failed heartbeat is recorded, not swallowed entirely")
    func failureIsVisible() async {
        // It must not banner — a stale device list is not worth interrupting
        // someone's music over — but it has to be *findable*, or a broken
        // feature is indistinguishable from one with nothing to show. That
        // ambiguity is exactly how the wiring bug survived a deploy.
        let api = SpyAPI()
        api.shouldFail = true
        let player = PlayerEngine(api: api)
        let sync = PlaybackSync(api: api, player: player)

        await sync.beatForTesting()

        #expect(sync.lastError != nil)
        #expect(sync.devices.isEmpty)
    }

    @Test("A successful heartbeat clears an earlier failure")
    func failureClears() async {
        let api = SpyAPI()
        api.shouldFail = true
        let player = PlayerEngine(api: api)
        let sync = PlaybackSync(api: api, player: player)
        await sync.beatForTesting()
        #expect(sync.lastError != nil)

        api.shouldFail = false
        await sync.beatForTesting()
        #expect(sync.lastError == nil)
    }

    @Test("Replacing the client forgets the previous server's devices")
    func replaceClearsState() async {
        let api = SpyAPI()
        api.otherDevice = PlaybackDevice(
            deviceID: "mac-1", name: "Mac mini", kind: "mac", isActive: true
        )
        let player = PlayerEngine(api: api)
        let sync = PlaybackSync(api: api, player: player)
        await sync.beatForTesting()
        #expect(sync.elsewhere != nil)

        // Signing in to a different server must not leave the old server's
        // devices on screen, offering a handoff that cannot work.
        sync.replaceAPI(SpyAPI())
        #expect(sync.elsewhere == nil)
        #expect(sync.devices.isEmpty)
    }
}
