//
//  SimilarMusicTests.swift
//  myTunesTests
//
//  Music like what you play (docs/API.md §21): the three Home keys decoded as
//  leniently as the rest of Home, an older server that sends none of them, the
//  mix page and its pending state, Want all, and — the one rule that is easy
//  to break — a mix of kind `similar` never being opened with `GET /mixes`.
//

import Foundation
import Testing
@testable import myTunes

struct SimilarDecodingTests {

    private func decode<T: Decodable>(_ type: T.Type, _ json: String) throws -> T {
        try APIClient.decoder.decode(type, from: Data(json.utf8))
    }

    @Test("Home's similar rows, songs and status decode")
    func fullHome() throws {
        let json = """
        {
          "top_artists": [{"id":12,"name":"Juniper Atlas"}],
          "similar": [
            {"because": {"id":12,"name":"Juniper Atlas","art_url":"/api/v1/artists/12/art"},
             "artists": [
               {"ref":"catalog:one:artist:7","name":"Hollow Pines","image_url":"https://img.example/p.jpg",
                "library_artist_id":null,"wanted":null},
               {"ref":"","name":"Lumen Drift","image_url":"/api/v1/artists/6/art","library_artist_id":6,"wanted":null},
               {"ref":"catalog:two:artist:9","name":"Glass Coast","library_artist_id":3}
             ],
             "mix": {"id":"similar-12","kind":"similar","title":"Similar to Juniper Atlas",
                     "subtitle":"Hollow Pines, Lumen Drift and more",
                     "art_urls":["https://img.example/a.jpg"],"track_count":31}}
          ],
          "similar_songs": [
            {"title":"Undertow","artist":"Hollow Pines","album":"Low Tide","library_track_id":null,
             "library_album_id":null,"wanted":{"id":41,"status":"downloading"}},
            {"title":"Snowline","artist":"Lumen Drift","album":"North","library_track_id":106,"library_album_id":4}
          ],
          "similar_status": "ready"
        }
        """
        let home = try decode(Home.self, json)
        #expect(home.similarStatus == .ready)
        let row = try #require(home.similar.first)
        #expect(row.because.id == 12)
        #expect(row.because.artURL == "/api/v1/artists/12/art")
        #expect(row.artists.map(\.name) == ["Hollow Pines", "Lumen Drift", "Glass Coast"])
        #expect(row.mix?.id == "similar-12")
        #expect(row.mix?.kind == .similar)
        #expect(row.mix?.page == .discover)
        #expect(home.similarSongs.count == 2)
        #expect(home.similarSongs[0].wanted == CatalogWanted(id: 41, status: .downloading))
        #expect(home.similarSongs[1].libraryTrackID == 106)
        #expect(HomeViewModel.similarRows(home).count == 1)
        #expect(HomeViewModel.showsSimilarSongs(home))
    }

    @Test("A library artist with an empty or missing ref opens the library; a catalog one its page")
    func libraryOnlyArtist() throws {
        let empty = try decode(CatalogArtist.self, #"{"ref":"","name":"Lumen Drift","library_artist_id":6}"#)
        #expect(empty.ref.isEmpty)
        #expect(empty.destination == .library(Artist(id: 6, name: "Lumen Drift", albumCount: 0, trackCount: 0)))
        #expect(empty.id == "library-artist:6")

        let missing = try decode(CatalogArtist.self, #"{"name":"Lumen Drift","library_artist_id":6}"#)
        #expect(missing.ref.isEmpty)
        #expect(missing.libraryArtistID == 6)

        let both = try decode(CatalogArtist.self, #"{"ref":"catalog:one:artist:3","name":"Glass Coast","library_artist_id":3}"#)
        #expect(both.destination == .library(Artist(id: 3, name: "Glass Coast", albumCount: 0, trackCount: 0)))
        #expect(both.id == "catalog:one:artist:3")

        let catalogOnly = try decode(CatalogArtist.self, #"{"ref":"catalog:one:artist:7","name":"Hollow Pines"}"#)
        #expect(catalogOnly.destination == .catalog(ref: "catalog:one:artist:7", name: "Hollow Pines"))

        let nowhere = try decode(CatalogArtist.self, #"{"ref":"","name":"Nobody"}"#)
        #expect(nowhere.destination == nil)
    }

    @Test("Two library-only artists in one row have different ids")
    func uniqueIDs() throws {
        let row = try decode(SimilarRow.self, """
        {"because":{"id":1,"name":"A"},
         "artists":[{"ref":"","name":"B","library_artist_id":2},{"ref":"","name":"C","library_artist_id":3}],
         "mix":null}
        """)
        #expect(Set(row.artists.map(\.id)).count == 2)
        #expect(row.mix == nil)
    }

    @Test("An older server without the §21 keys: no rows, and nothing to wait for")
    func olderServer() throws {
        let home = try decode(Home.self, #"{"favorites_count": 3, "suggestions_status": "ready"}"#)
        #expect(home.similar.isEmpty)
        #expect(home.similarSongs.isEmpty)
        #expect(home.similarStatus == .unavailable)
        #expect(HomeViewModel.similarRows(home).isEmpty)
        #expect(!HomeViewModel.showsSimilarSongs(home))
    }

    @Test("Pending, unavailable and unknown statuses; broken items cost only themselves")
    func statusesAndLossy() throws {
        let pending = try decode(Home.self, #"{"similar":[],"similar_songs":[],"similar_status":"pending"}"#)
        #expect(pending.similarStatus == .pending)
        #expect(try decode(Home.self, #"{"similar_status":"thinking"}"#).similarStatus == .ready)

        let lossy = try decode(Home.self, """
        {"similar":[{"artists":[]}, {"because":{"id":4,"name":"D"},"artists":[{"name":"E","ref":"x"}, 7]}],
         "similar_songs":[{"no_title":true},{"title":"Kept"}],
         "similar_status":"ready"}
        """)
        #expect(lossy.similar.map(\.because.id) == [4], "a row without its artist is dropped")
        #expect(lossy.similar.first?.artists.map(\.name) == ["E"])
        #expect(lossy.similarSongs.map(\.title) == ["Kept"])

        // Unavailable hides the rows even if the server sent some.
        let hidden = try decode(Home.self, """
        {"similar":[{"because":{"id":4,"name":"D"},"artists":[{"name":"E","ref":"x"}]}],
         "similar_songs":[{"title":"S"}],"similar_status":"unavailable"}
        """)
        #expect(HomeViewModel.similarRows(hidden).isEmpty)
        #expect(!HomeViewModel.showsSimilarSongs(hidden))

        // A row with no artists and no mix is no row.
        let bare = Home(similar: [SimilarRow(because: Artist(id: 1, name: "A", albumCount: 0, trackCount: 0))],
                        similarStatus: .ready)
        #expect(HomeViewModel.similarRows(bare).isEmpty)
        #expect(HomeViewModel.isEmpty(bare))
    }

    @Test("The mix page decodes, including pending with no mix")
    func discoverMix() throws {
        let ready = try decode(DiscoverMixDetail.self, """
        {"mix":{"id":"similar-12","kind":"similar","title":"Similar to Juniper Atlas","track_count":2},
         "tracks":[{"title":"One","artist":"A","library_track_id":5,"library_album_id":2},{"title":"Two","artist":"B"}],
         "status":"ready","can_want":true}
        """)
        #expect(ready.mix?.kind == .similar)
        #expect(ready.tracks.map(\.title) == ["One", "Two"])
        #expect(ready.canWant)
        #expect(!ready.isPending)

        let pending = try decode(DiscoverMixDetail.self, #"{"mix":null,"tracks":[],"status":"pending","can_want":true}"#)
        #expect(pending.mix == nil)
        #expect(pending.isPending)

        let sparse = try decode(DiscoverMixDetail.self, "{}")
        #expect(sparse.tracks.isEmpty)
        #expect(sparse.status == .ready)
        #expect(!sparse.canWant)
    }

    @Test("Want all sends the mix id")
    func wantAllBody() throws {
        let data = try JSONEncoder().encode(CatalogWantRequest.mix("similar-12"))
        let object = try #require(try JSONSerialization.jsonObject(with: data) as? [String: String])
        #expect(object == ["mix": "similar-12"])
        #expect(CatalogWantRequest.mix("similar-12").key != CatalogWantRequest.ref("similar-12").key)
    }
}

// MARK: - Routing

struct SimilarMixRoutingTests {

    @Test("A similar mix opens the discover page; every other kind, unknown included, the library one")
    func routing() throws {
        let decoder = APIClient.decoder
        func mix(_ kind: String) throws -> Mix {
            try decoder.decode(Mix.self, from: Data(#"{"id":"x","kind":"\#(kind)","title":"T"}"#.utf8))
        }
        #expect(try mix("similar").page == .discover)
        for kind in ["daily", "on_repeat", "forgotten", "fresh", "discover", "artist_radio", "track_radio", "mood"] {
            #expect(try mix(kind).page == .library, "\(kind)")
        }
    }

    @Test("Opening a similar mix asks GET /discover/mixes, never GET /mixes")
    @MainActor
    func endpoint() async throws {
        let server = StubSimilarServer(answers: [.ready])
        let model = SimilarMixViewModel(api: server, id: "similar-12")
        await model.load()
        #expect(await server.discoverCalls == ["similar-12"])
        #expect(await server.mixCalls.isEmpty)
        #expect(model.detail?.mix?.id == "similar-12")
    }
}

// MARK: - The mix page and Home against a stub

@MainActor
struct SimilarViewModelTests {

    @Test("A pending mix is asked for once more, and only once")
    func pendingRetry() async throws {
        let server = StubSimilarServer(answers: [.pending, .pending, .ready])
        let model = SimilarMixViewModel(api: server, id: "similar-12")
        model.pendingRetryDelay = .zero
        await model.load()
        #expect(model.isFinding)
        await model.settleRetry()
        #expect(await server.discoverCalls.count == 2)
        #expect(model.isFinding, "still pending after the one retry; pull to refresh asks again")
        await model.settleRetry()
        #expect(await server.discoverCalls.count == 2)
    }

    @Test("A pending mix that becomes ready on the retry shows its songs")
    func pendingThenReady() async throws {
        let server = StubSimilarServer(answers: [.pending, .ready])
        let model = SimilarMixViewModel(api: server, id: "similar-12")
        model.pendingRetryDelay = .zero
        await model.load()
        await model.settleRetry()
        #expect(!model.isFinding)
        #expect(model.tracks.count == 3)
        #expect(model.libraryCount == 1)
        #expect(model.hasWantable)
    }

    @Test("A 404 shows the server's own sentence")
    func notFound() async throws {
        let server = StubSimilarServer(answers: [.gone("There isn't enough music like Juniper Atlas for a mix yet.")])
        let model = SimilarMixViewModel(api: server, id: "similar-12")
        await model.load()
        #expect(model.errorMessage == "There isn't enough music like Juniper Atlas for a mix yet.")
        #expect(model.detail == nil)
    }

    @Test("Want all posts the mix, shows the message, and reloads")
    func wantAll() async throws {
        let server = StubSimilarServer(answers: [.ready, .ready])
        let model = SimilarMixViewModel(api: server, id: "similar-12")
        await model.load()
        let outcome = await model.want(.mix("similar-12"))
        #expect(outcome == .done("Added 2 songs from Similar to Juniper Atlas to Wanted."))
        #expect(await server.wants == [.mix("similar-12")])
        #expect(await server.discoverCalls.count == 2)
    }

    @Test("Play resolves the library's songs, in the mix's order")
    func playable() async throws {
        let server = StubSimilarServer(answers: [.ready])
        let songs = [
            CatalogTrack(title: "B", artist: "X", libraryTrackID: 12, libraryAlbumID: 1),
            CatalogTrack(title: "Not here", artist: "Y"),
            CatalogTrack(title: "A", artist: "X", libraryTrackID: 11, libraryAlbumID: 1),
            CatalogTrack(title: "Loose", artist: "Z", libraryTrackID: 30),
        ]
        let tracks = await SimilarMixViewModel.libraryTracks(in: songs, api: server)
        #expect(tracks.map(\.id) == [12, 11, 30])
    }

    @Test("Pending similar rows read Home once more, and only once")
    func homeRetry() async throws {
        let server = StubSimilarServer(answers: [], homes: [
            Home(similarStatus: .pending),
            Home(similarStatus: .pending),
            Home(similarStatus: .ready),
        ])
        let model = HomeViewModel(api: server)
        model.pendingRetryDelay = .zero
        await model.load()
        #expect(model.home?.similarStatus == .pending)
        await model.settleSimilarRetry()
        #expect(await server.homeCalls == 2)
        await model.settleSimilarRetry()
        #expect(await server.homeCalls == 2, "the retry does not schedule another")
    }

    @Test("Wanting a song posts the song and re-reads Home")
    func wantSong() async throws {
        let song = CatalogTrack(title: "Undertow", artist: "Hollow Pines", album: "Low Tide")
        let server = StubSimilarServer(answers: [], homes: [
            Home(similarSongs: [song], similarStatus: .ready),
            Home(similarSongs: [song], similarStatus: .ready),
        ])
        let model = HomeViewModel(api: server)
        await model.load()
        let outcome = await model.want(song: song)
        #expect(outcome == .done("Added 2 songs from Similar to Juniper Atlas to Wanted."))
        #expect(await server.wants == [.track(song)])
        #expect(await server.homeCalls == 2)
    }
}

// MARK: - Stub

private actor StubSimilarServer: MyTunesAPI {
    enum Answer {
        case pending, ready
        case gone(String)
    }

    private var answers: [Answer]
    private var homes: [Home]
    private(set) var discoverCalls: [String] = []
    private(set) var mixCalls: [String] = []
    private(set) var homeCalls = 0
    private(set) var wants: [CatalogWantRequest] = []

    init(answers: [Answer], homes: [Home] = []) {
        self.answers = answers
        self.homes = homes
    }

    func discoverMix(id: String) async throws -> DiscoverMixDetail {
        discoverCalls.append(id)
        let answer = answers.isEmpty ? .ready : answers.removeFirst()
        switch answer {
        case .pending:
            return DiscoverMixDetail(mix: nil, tracks: [], status: .pending, canWant: true)
        case .ready:
            let mix = Mix(id: id, kind: .similar, title: "Similar to Juniper Atlas", trackCount: 3)
            return DiscoverMixDetail(mix: mix, tracks: [
                CatalogTrack(title: "One", artist: "A", libraryTrackID: 11, libraryAlbumID: 1),
                CatalogTrack(title: "Two", artist: "B"),
                CatalogTrack(title: "Three", artist: "C", wanted: CatalogWanted(id: 1, status: .pending)),
            ], status: .ready, canWant: true)
        case .gone(let message):
            throw APIError.server(status: 404, code: .notFound, message: message)
        }
    }

    func mix(id: String) async throws -> MixDetail {
        mixCalls.append(id)
        throw APIError.server(status: 404, code: .notFound, message: "no such mix")
    }

    func home() async throws -> Home {
        homeCalls += 1
        return homes.isEmpty ? Home() : homes.count == 1 ? homes[0] : homes.removeFirst()
    }

    func catalogWant(_ request: CatalogWantRequest) async throws -> CatalogWantResult {
        wants.append(request)
        return CatalogWantResult(message: "Added 2 songs from Similar to Juniper Atlas to Wanted.")
    }

    func album(id: Int) async throws -> AlbumDetail {
        let album = Album(id: id, artistID: 1, artist: "X", title: "Album", trackCount: 2, durationS: 60)
        return AlbumDetail(album: album, tracks: [track(11, "A", album: id), track(12, "B", album: id)])
    }

    func tracks(albumID: Int?, artistID: Int?, query: String?, limit: Int, offset: Int) async throws -> Page<Track> {
        Page(items: [track(30, "Loose", album: 9)], total: 1)
    }

    private nonisolated func track(_ id: Int, _ title: String, album: Int) -> Track {
        Track(id: id, albumID: album, artist: "X", album: "Album", title: title, number: id, durationS: 30)
    }

    func suggestions(limit: Int, offset: Int) async throws -> SuggestionsPage {
        SuggestionsPage(items: [], total: 0, status: .ready)
    }

    // Everything else is unreachable from these pages.
    func login(username: String, password: String) async throws -> User { throw Unreachable() }
    func logout() async {}
    func deleteAccount() async throws {}
    func currentUser() async -> User? { nil }
    func restoreSession() async throws -> User? { nil }
    func health() async throws -> Health { throw Unreachable() }
    func providers() async throws -> [ProviderInfo] { [] }
    func search(query: String, scope: SearchScope, limit: Int, source: String?) async throws -> [SearchResult] { [] }
    func createRequest(ref: String, note: String?) async throws -> MusicRequest { throw Unreachable() }
    func requests(status: RequestStatus?, limit: Int, offset: Int) async throws -> Page<MusicRequest> { .empty }
    func cancelRequest(id: Int) async throws {}
    func artists(limit: Int, offset: Int) async throws -> Page<Artist> { .empty }
    func artist(id: Int) async throws -> ArtistDetail { throw Unreachable() }
    func albums(artistID: Int?, sort: AlbumSort, limit: Int, offset: Int) async throws -> Page<Album> { .empty }
    func favorites(limit: Int, offset: Int) async throws -> Page<Track> { .empty }
    func setFavorite(trackID: Int, favorite: Bool) async throws {}
    func deleteTrack(id: Int) async throws {}
    func deleteAlbum(id: Int) async throws {}
    func playlists(limit: Int, offset: Int) async throws -> Page<Playlist> { .empty }
    func playlist(id: Int) async throws -> PlaylistDetail { throw Unreachable() }
    func createPlaylist(name: String) async throws -> Playlist { throw Unreachable() }
    func renamePlaylist(id: Int, name: String) async throws -> Playlist { throw Unreachable() }
    func deletePlaylist(id: Int) async throws {}
    func addTracks(playlistID: Int, trackIDs: [Int], position: Int?) async throws {}
    func removeTrack(playlistID: Int, trackID: Int) async throws {}
    func reorderPlaylist(id: Int, trackIDs: [Int]) async throws {}
    func recordPlay(trackID: Int, playedAt: Date, msPlayed: Int) async {}
    func streamURL(for track: Track) async throws -> URL { throw Unreachable() }
    func artworkURL(albumID: Int, size: ArtSize) async -> URL? { nil }
    func artworkURL(path: String?, size: ArtSize) async -> URL? { nil }
    func invalidateStreamToken() async {}

    struct Unreachable: Error {}
}
