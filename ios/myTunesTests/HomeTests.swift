//
//  HomeTests.swift
//  myTunesTests
//
//  Home (docs/API.md §19): decoding as leniently as the contract asks, and the
//  few decisions the app makes on top of what the server sends.
//
//  The decoding cases are the ones the contract names — unknown keys ignored,
//  an unknown mix kind treated as `daily`, every list possibly empty — plus
//  the one it implies: Home is the first screen, so one bad item must cost
//  that item and not the screen.
//

import Foundation
import Testing
@testable import myTunes

struct HomeDecodingTests {

    private func decode<T: Decodable>(_ type: T.Type, _ json: String) throws -> T {
        try APIClient.decoder.decode(type, from: Data(json.utf8))
    }

    private let album = #"{"id":7,"artist_id":5,"artist":"Juniper Hale","title":"Small Hours","year":2015,"track_count":4,"duration_s":70,"art_url":"/api/v1/albums/7/art","added_at":"2026-12-08T05:33:04.737405Z"}"#

    @Test("A full home response decodes, and keys this build has never heard of are ignored")
    func fullHome() throws {
        let json = """
        {
          "generated_at": "2026-12-07T18:00:00Z",
          "favorites_count": 21,
          "recently_played": [\(album)],
          "jump_back_in": [],
          "mixes": [{"id":"daily-1","kind":"daily","title":"Daily Mix 1","subtitle":"A, B and more",
                     "art_urls":["/api/v1/albums/7/art","/api/v1/albums/19/art"],"track_count":31}],
          "top_artists": [{"id":5,"name":"Juniper Hale","album_count":2,"track_count":9}],
          "fans_also_like": {"artist":{"id":11,"name":"Radiohead"},"items":[{"id":10,"name":"Portishead"}]},
          "rediscover": [\(album.dropLast()),"reason":"You played this 38 times"}],
          "recently_added": [\(album)],
          "suggestions": [{"ref":"provider:fake:album:x","type":"album","title":"In Rainbows",
                           "artist":"Radiohead","art_url":"","because":"Radiohead"}],
          "suggestions_status": "ready",
          "wanted": [],
          "wanted_open": 0,
          "a_row_from_next_year": [1, 2, 3]
        }
        """
        let home = try decode(Home.self, json)
        #expect(home.favoritesCount == 21)
        #expect(home.recentlyPlayed.map(\.id) == [7])
        #expect(home.mixes.first?.artURLs.count == 2)
        #expect(home.fansAlsoLike?.artist.name == "Radiohead")
        #expect(home.fansAlsoLike?.items.map(\.name) == ["Portishead"])
        #expect(home.rediscover.first?.reason == "You played this 38 times")
        #expect(home.rediscover.first?.album.title == "Small Hours")
        #expect(home.suggestions.first?.because == "Radiohead")
        #expect(home.suggestions.first?.result.ref == "provider:fake:album:x")
        #expect(home.suggestionsStatus == .ready)
    }

    @Test("Missing lists are empty lists, and a null Fans also like is no row")
    func sparseHome() throws {
        let home = try decode(Home.self, #"{"fans_also_like": null}"#)
        #expect(home.recentlyPlayed.isEmpty)
        #expect(home.mixes.isEmpty)
        #expect(home.fansAlsoLike == nil)
        #expect(home.favoritesCount == 0)
        #expect(HomeViewModel.isEmpty(home))
    }

    @Test("An item that will not decode is dropped; the rest of its row stays")
    func lossyRows() throws {
        let json = """
        {"recently_played": [\(album), {"title": "no id"}, "not even an object", \(album)]}
        """
        let home = try decode(Home.self, json)
        #expect(home.recentlyPlayed.count == 2)
    }

    @Test("A mix kind this build does not know is treated as daily")
    func unknownMixKind() throws {
        let mix = try decode(Mix.self, #"{"id":"moods-1","kind":"mood","title":"Rainy Day"}"#)
        #expect(mix.kind == .daily)
        #expect(mix.artURLs.isEmpty)
    }

    @Test("Radio kinds and ids")
    func radio() throws {
        let mix = try decode(Mix.self, #"{"id":"artist-5","kind":"artist_radio","title":"Juniper Hale Radio"}"#)
        #expect(mix.kind == .artistRadio)
        #expect(mix.kind.isRadio)
        #expect(Mix.artistRadioID(5) == "artist-5")
        #expect(Mix.trackRadioID(101) == "track-101")
    }

    @Test("A mix page decodes its songs in order")
    func mixDetail() throws {
        let json = """
        {"mix":{"id":"on-repeat","kind":"on_repeat","title":"On Repeat"},
         "tracks":[{"id":2,"title":"Two"},{"id":1,"title":"One"}]}
        """
        let detail = try decode(MixDetail.self, json)
        #expect(detail.mix.kind == .onRepeat)
        #expect(detail.tracks.map(\.id) == [2, 1])
    }

    @Test("Suggestion status: pending and unavailable are read; an unknown one shows what there is")
    func suggestionStatus() throws {
        #expect(try decode(SuggestionsPage.self, #"{"items":[],"total":0,"status":"pending"}"#).status == .pending)
        #expect(try decode(SuggestionsPage.self, #"{"items":[],"status":"unavailable"}"#).status == .unavailable)
        #expect(try decode(SuggestionsPage.self, #"{"items":[],"status":"thinking"}"#).status == .ready)
    }

    @Test("Related artists and Rediscover pages")
    func listings() throws {
        let related = try decode(Listing<Artist>.self, #"{"items":[{"id":6,"name":"Lumen Drift"}],"total":1}"#)
        #expect(related.items.map(\.name) == ["Lumen Drift"])
        let rediscover = try decode(Listing<RecAlbum>.self, #"{"items":[\#(album)],"total":9}"#)
        #expect(rediscover.total == 9)
        #expect(rediscover.items.first?.reason == nil)
    }
}

// MARK: - Presentation

struct HomePresentationTests {

    private func album(_ id: Int) -> Album {
        Album(id: id, artistID: 1, artist: "A", title: "Album \(id)", trackCount: 1, durationS: 60)
    }

    private func at(hour: Int) -> (Date, Calendar) {
        var calendar = Calendar(identifier: .gregorian)
        calendar.timeZone = TimeZone(identifier: "UTC")!
        let date = calendar.date(from: DateComponents(year: 2026, month: 12, day: 7, hour: hour))!
        return (date, calendar)
    }

    @Test("The greeting follows the time of day", arguments: [
        (6, "Good morning"), (11, "Good morning"), (12, "Good afternoon"),
        (17, "Good afternoon"), (18, "Good evening"), (23, "Good evening"), (2, "Good evening"),
    ])
    func greeting(hour: Int, expected: String) {
        let (date, calendar) = at(hour: hour)
        #expect(HomeViewModel.greeting(at: date, calendar: calendar) == expected)
    }

    @Test("Liked Songs is the first tile when there are favourites")
    func likedFirst() {
        let home = Home(favoritesCount: 3, recentlyPlayed: [album(1), album(2), album(3)])
        let tiles = HomeViewModel.tiles(for: home)
        #expect(tiles.first == .likedSongs(count: 3))
        #expect(tiles.dropFirst().map(\.id) == ["album-1", "album-2", "album-3"])
    }

    @Test("No favourites, no Liked Songs tile")
    func noLiked() {
        let home = Home(favoritesCount: 0, recentlyPlayed: [album(1), album(2)])
        #expect(HomeViewModel.tiles(for: home).map(\.id) == ["album-1", "album-2"])
    }

    @Test("The grid is capped, and never ends on half a row")
    func evenGrid() {
        let nine = Home(favoritesCount: 5, recentlyPlayed: (1...8).map(album))
        #expect(HomeViewModel.tiles(for: nine).count == 8)
        let three = Home(favoritesCount: 0, recentlyPlayed: (1...3).map(album))
        #expect(HomeViewModel.tiles(for: three).count == 2)
        let one = Home(favoritesCount: 4)
        #expect(HomeViewModel.tiles(for: one) == [.likedSongs(count: 4)])
        #expect(HomeViewModel.tiles(for: Home()).isEmpty)
    }

    @Test("You might like hides when unavailable or empty")
    func suggestionsRow() {
        let suggestion = Suggestion(
            result: SearchResult(ref: "r", type: "album", title: "T"), because: "A"
        )
        #expect(HomeViewModel.showsSuggestions(Home(suggestions: [suggestion])))
        #expect(!HomeViewModel.showsSuggestions(Home(suggestions: [suggestion], suggestionsStatus: .unavailable)))
        #expect(!HomeViewModel.showsSuggestions(Home(suggestions: [], suggestionsStatus: .pending)))
    }
}

// MARK: - The view model against the demo library

@MainActor
struct HomeViewModelTests {

    @Test("Demo mode has every row, so the demo and screenshots show the whole screen")
    func demoHome() async throws {
        let model = HomeViewModel(api: MockAPIClient(autoSignIn: true))
        await model.load()
        let home = try #require(model.home)
        #expect(model.serverHasMixes)
        #expect(home.favoritesCount > 0)
        #expect(!home.recentlyPlayed.isEmpty)
        #expect(!home.mixes.isEmpty)
        #expect(!home.topArtists.isEmpty)
        #expect(home.fansAlsoLike != nil)
        #expect(!home.rediscover.isEmpty)
        #expect(!home.recentlyAdded.isEmpty)
        #expect(HomeViewModel.showsSuggestions(home))
        #expect(!home.wanted.isEmpty)
    }

    @Test("Every demo mix opens, and radio works for any artist or song")
    func demoMixes() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let home = try await api.home()
        for mix in home.mixes {
            let detail = try await api.mix(id: mix.id)
            #expect(!detail.tracks.isEmpty, "\(mix.id) is empty")
        }
        #expect(!(try await api.mix(id: Mix.artistRadioID(1))).tracks.isEmpty)
        let radio = try await api.mix(id: Mix.trackRadioID(101))
        #expect(radio.tracks.first?.id == 101, "track radio starts with its song")
        await #expect(throws: APIError.self) { try await api.mix(id: "no-such-mix") }
    }

    @Test("Wanting a suggestion shows Wanted, and it leaves the suggestions")
    func want() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let model = HomeViewModel(api: api)
        await model.load()
        let suggestion = try #require(model.home?.suggestions.first)
        #expect(model.state(of: suggestion) == .idle)

        await model.want(suggestion, settle: .zero)

        #expect(model.state(of: suggestion) == .wanted)
        #expect(model.home?.suggestions.contains { $0.id == suggestion.id } == false)
        #expect(model.home?.wanted.contains { $0.ref == suggestion.result.ref } == true)
    }

    @Test("A server from before Home still gets a Home, made of the library")
    func olderServer() async throws {
        let older = StubHomeServer(
            home: nil,
            albums: [Album(id: 1, artistID: 1, artist: "A", title: "New", trackCount: 1, durationS: 60)],
            favourites: 2
        )
        let model = HomeViewModel(api: older)
        await model.load()
        let home = try #require(model.home)
        #expect(!model.serverHasMixes, "no mixes means no radio offered")
        #expect(model.errorMessage == nil)
        #expect(home.recentlyAdded.map(\.id) == [1])
        #expect(home.favoritesCount == 2)
        #expect(!HomeViewModel.showsSuggestions(home))
    }

    @Test("Pending suggestions are asked for once more")
    func pendingRetry() async throws {
        let api = StubHomeServer(home: Home(suggestionsStatus: .pending))
        let model = HomeViewModel(api: api)
        model.pendingRetryDelay = .zero
        await model.load()
        #expect(model.home?.suggestionsStatus == .pending)
        await model.settleSuggestionRetry()
        #expect(model.home?.suggestionsStatus == .ready)
        #expect(model.home?.suggestions.count == 1)
        #expect(await api.suggestionCalls == 1)
    }
}

// MARK: - Stub

/// Just enough of a server for Home. `home` nil is a server from before §19:
/// `/home` answers 404, as the real thing does.
private actor StubHomeServer: MyTunesAPI {
    private let homeAnswer: Home?
    private let libraryAlbums: [Album]
    private let favouriteCount: Int
    private(set) var suggestionCalls = 0

    init(home: Home?, albums: [Album] = [], favourites: Int = 0) {
        homeAnswer = home
        libraryAlbums = albums
        favouriteCount = favourites
    }

    func home() async throws -> Home {
        guard let homeAnswer else {
            throw APIError.server(status: 404, code: .notFound, message: "not found")
        }
        return homeAnswer
    }

    func suggestions(limit: Int, offset: Int) async throws -> SuggestionsPage {
        suggestionCalls += 1
        let found = Suggestion(result: SearchResult(ref: "r", type: "album", title: "T"), because: "A")
        return SuggestionsPage(items: [found], total: 1, status: .ready)
    }

    func albums(artistID: Int?, sort: AlbumSort, limit: Int, offset: Int) async throws -> Page<Album> {
        Page(items: libraryAlbums, total: libraryAlbums.count)
    }

    func favorites(limit: Int, offset: Int) async throws -> Page<Track> {
        Page(items: [], total: favouriteCount)
    }

    // Everything else is unreachable from Home.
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
    func album(id: Int) async throws -> AlbumDetail { throw Unreachable() }
    func tracks(albumID: Int?, artistID: Int?, query: String?, limit: Int, offset: Int) async throws -> Page<Track> { .empty }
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
