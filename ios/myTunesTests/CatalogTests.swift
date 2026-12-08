//
//  CatalogTests.swift
//  myTunesTests
//
//  Finding new music (docs/API.md §20): decoding the shapes as leniently as a
//  page assembled from several catalogs needs, refs surviving a query string,
//  the discography shelves, what a want sends, and the admin's enabled list.
//

import Foundation
import Testing
@testable import myTunes

struct CatalogDecodingTests {

    private func decode<T: Decodable>(_ type: T.Type, _ json: String) throws -> T {
        try APIClient.decoder.decode(type, from: Data(json.utf8))
    }

    @Test("An artist page decodes, with library and Wanted state, and unknown keys ignored")
    func artistPage() throws {
        let json = """
        {
          "artist": {"ref":"catalog:one:artist:399","name":"Juniper Atlas","disambiguation":"",
                     "image_url":"https://img.example/a.jpg","mbid":"","fans":4137896,
                     "library_artist_id":12,"wanted":null,"from_the_future":true},
          "bio": "  A band.  ",
          "top_tracks": [
            {"title":"Undertow","artist":"Juniper Atlas","album":"Low Tide Radio","album_ref":"catalog:one:album:1",
             "art_url":"","duration_s":194,"disc":1,"position":6,
             "library_track_id":106,"library_album_id":1,"wanted":null},
            {"title":"Harbour Song","artist":"Juniper Atlas","album":"Harbour Sessions",
             "library_track_id":null,"library_album_id":null,"wanted":{"id":41,"status":"downloading"}}
          ],
          "albums": [
            {"ref":"catalog:one:album:2","title":"Harbour Sessions","artist":"Juniper Atlas",
             "artist_ref":"catalog:one:artist:399","year":2025,"type":"album","art_url":"",
             "track_count":12,"mbid":"b139","library_album_id":null,"wanted":{"id":41,"status":"downloading"}},
            {"ref":"catalog:two:album:3","title":"Blue Hour","artist":"Juniper Atlas","year":null,"type":"single"}
          ],
          "related": [{"ref":"catalog:two:artist:7","name":"Hollow Pines","library_artist_id":null,"wanted":null}],
          "can_want": true
        }
        """
        let page = try decode(CatalogArtistPage.self, json)
        #expect(page.artist.name == "Juniper Atlas")
        #expect(page.artist.libraryArtistID == 12)
        #expect(page.artist.libraryArtist?.id == 12)
        #expect(page.artist.wanted == nil)
        #expect(page.artist.fansLabel != nil)
        #expect(page.bio == "A band.")
        #expect(page.topTracks.count == 2)
        #expect(page.topTracks[0].libraryTrackID == 106)
        #expect(page.topTracks[0].libraryAlbumID == 1)
        #expect(page.topTracks[1].wanted == CatalogWanted(id: 41, status: .downloading))
        #expect(page.albums.map(\.ref) == ["catalog:one:album:2", "catalog:two:album:3"])
        #expect(page.albums[0].year == 2025)
        #expect(page.albums[0].libraryAlbum == nil)
        #expect(page.albums[1].year == nil)
        #expect(page.albums[1].type == "single")
        #expect(page.related.map(\.name) == ["Hollow Pines"])
        #expect(page.canWant)
    }

    @Test("Missing fields and lists decode as empty, and a broken item costs only itself")
    func sparse() throws {
        let page = try decode(CatalogArtistPage.self, #"{"artist":{"ref":"catalog:one:artist:1"}}"#)
        #expect(page.artist.name == "Unknown Artist")
        #expect(page.artist.imageURL.isEmpty)
        #expect(page.artist.fans == 0)
        #expect(page.artist.fansLabel == nil)
        #expect(page.artist.libraryArtistID == nil)
        #expect(page.bio.isEmpty)
        #expect(page.topTracks.isEmpty && page.albums.isEmpty && page.related.isEmpty)
        #expect(page.canWant == false)

        let album = try decode(CatalogAlbumPage.self, """
        {"album":{"ref":"catalog:one:album:9","title":"Snowline"},
         "tracks":[{"title":"One"},{"no_title":true},{"title":"Two","position":2,"wanted":{"status":"negotiating"}}],
         "can_want":false}
        """)
        #expect(album.album.type == "album")
        #expect(album.album.artist.isEmpty)
        #expect(album.album.artURL.isEmpty)
        #expect(album.album.trackCount == 0)
        #expect(album.tracks.map(\.title) == ["One", "Two"])
        #expect(album.tracks[0].disc == 1)
        // A status this build has never heard of reads as queued, as Wanted does.
        #expect(album.tracks[1].wanted?.status == .pending)
    }

    @Test("A type this build does not know is kept, and shelved with the albums")
    func unknownType() throws {
        let album = try decode(CatalogAlbum.self, #"{"ref":"r","title":"OST","type":"Soundtrack"}"#)
        #expect(album.type == "soundtrack")
        #expect(CatalogAlbumGroup.group(for: album.type) == .albums)
    }

    @Test("The catalog list, empty for a child, and without can_want")
    func catalogList() throws {
        let on = try decode(CatalogList.self, """
        {"catalogs":[{"name":"first","display_name":"First"},{"name":"second"}],"can_want":true}
        """)
        #expect(on.catalogs.map(\.displayName) == ["First", "second"])
        #expect(on.canWant)

        let child = try decode(CatalogList.self, #"{"catalogs":[]}"#)
        #expect(child.catalogs.isEmpty)
        #expect(child.canWant == false)
    }

    @Test("A want's answer: the message as it is, or a plain one when there is none")
    func wantResult() throws {
        let result = try decode(CatalogWantResult.self, """
        {"added":[{"id":7,"ref":"provider:x:video:1","title":"Undertow","status":"pending"}],
         "skipped":[{"title":"15 Step","reason":"in_library"}],
         "message":"Added 1 song to Wanted. 1 already in your library."}
        """)
        #expect(result.added.map(\.id) == [7])
        #expect(result.skipped == [.init(title: "15 Step", reason: "in_library")])
        #expect(result.message == "Added 1 song to Wanted. 1 already in your library.")

        let bare = try decode(CatalogWantResult.self, #"{"added":[],"skipped":[]}"#)
        #expect(!bare.message.isEmpty)
    }

    @Test("Admin catalogs: setup text, and an empty one is no setup")
    func adminCatalogs() throws {
        let list = try decode(AdminCatalogList.self, """
        {"catalogs":[
          {"name":"a","display_name":"A","description":"First.","enabled":true},
          {"name":"b","display_name":"B","description":"Second.","enabled":false,"setup":"set A_KEY on the server"},
          {"name":"c","display_name":"C","enabled":false,"setup":""}
        ]}
        """)
        #expect(list.catalogs.map(\.name) == ["a", "b", "c"])
        #expect(list.catalogs[1].needsSetup)
        #expect(list.catalogs[1].setup == "set A_KEY on the server")
        #expect(list.catalogs[2].needsSetup == false)
        #expect(list.catalogs[2].description.isEmpty)
    }
}

struct CatalogRefTests {

    private let base = URL(string: "https://music.example.com/api/v1")!

    @Test("A ref is percent-encoded in its query parameter and comes back unchanged")
    func encoding() throws {
        let ref = "catalog:keyed:artist:name=Sigur Rós&mbid=+1/2?#"
        let url = APIClient.url(base, "catalog/artist", query: [URLQueryItem(name: "ref", value: ref)])
        let query = try #require(URLComponents(url: url, resolvingAgainstBaseURL: false)?.percentEncodedQuery)
        #expect(query.hasPrefix("ref=catalog%3Akeyed%3Aartist%3Aname%3DSigur%20R%C3%B3s%26mbid%3D%2B1%2F2%3F%23"))
        #expect(!query.contains("&"))
        #expect(!query.contains("+"))
        let back = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems
        #expect(back == [URLQueryItem(name: "ref", value: ref)])
        #expect(url.path() == "/api/v1/catalog/artist")
    }

    @Test("Empty values are left out, and plain ones are untouched")
    func otherQueries() {
        let url = APIClient.url(base, "search", query: [
            URLQueryItem(name: "q", value: "radiohead"),
            URLQueryItem(name: "provider", value: nil),
            URLQueryItem(name: "type", value: ""),
            URLQueryItem(name: "limit", value: "25"),
        ])
        #expect(url.absoluteString == "https://music.example.com/api/v1/search?q=radiohead&limit=25")
        #expect(APIClient.url(base, "catalogs").absoluteString == "https://music.example.com/api/v1/catalogs")
    }
}

struct CatalogGroupingTests {

    private func album(_ ref: String, _ type: String) -> CatalogAlbum {
        CatalogAlbum(ref: ref, title: ref, artist: "A", type: type)
    }

    @Test("Albums, then Singles and EPs, then Live and compilations, each in the server's order")
    func shelves() {
        let albums = [
            album("live1", "live"), album("s1", "single"), album("a1", "album"), album("e1", "ep"),
            album("c1", "compilation"), album("a2", "album"), album("x1", "mixtape"), album("s2", "single"),
        ]
        let shelves = CatalogAlbumGroup.grouped(albums)
        #expect(shelves.map(\.group) == [.albums, .singles, .other])
        #expect(shelves.map(\.title) == ["Albums", "Singles & EPs", "Live & compilations"])
        #expect(shelves[0].albums.map(\.ref) == ["a1", "a2", "x1"])
        #expect(shelves[1].albums.map(\.ref) == ["s1", "e1", "s2"])
        #expect(shelves[2].albums.map(\.ref) == ["live1", "c1"])
    }

    @Test("Empty shelves are left out")
    func emptyShelves() {
        #expect(CatalogAlbumGroup.grouped([]).isEmpty)
        #expect(CatalogAlbumGroup.grouped([album("s", "ep")]).map(\.group) == [.singles])
    }
}

struct CatalogWantBodyTests {

    private func json(_ request: CatalogWantRequest) throws -> [String: Any] {
        let data = try JSONEncoder().encode(request)
        return try #require(JSONSerialization.jsonObject(with: data) as? [String: Any])
    }

    @Test("A song is sent as a track object with what the server reads")
    func track() throws {
        let track = CatalogTrack(
            title: "Airbag", artist: "Radiohead", album: "OK Computer", albumRef: "catalog:one:album:1",
            artURL: "https://img.example/c.jpg", durationS: 284, disc: 1, position: 1,
            libraryTrackID: nil, libraryAlbumID: nil, wanted: nil
        )
        let body = try json(.track(track))
        #expect(body.keys.sorted() == ["track"])
        let sent = try #require(body["track"] as? [String: Any])
        #expect(sent["title"] as? String == "Airbag")
        #expect(sent["artist"] as? String == "Radiohead")
        #expect(sent["album"] as? String == "OK Computer")
        #expect(sent["ref"] == nil)
        #expect(sent["wanted"] == nil)
        #expect(sent["library_track_id"] == nil)
    }

    @Test("An album or an artist is sent as its ref, unchanged")
    func ref() throws {
        let ref = "catalog:keyed:album:a=b&c"
        let body = try json(.ref(ref))
        #expect(body.keys.sorted() == ["ref"])
        #expect(body["ref"] as? String == ref)
    }

    @Test("Each button has its own key, so only the tapped one shows progress")
    func keys() {
        let one = CatalogTrack(title: "One", artist: "A", album: "X", position: 1)
        let two = CatalogTrack(title: "Two", artist: "A", album: "X", position: 2)
        #expect(CatalogWantRequest.track(one).key != CatalogWantRequest.track(two).key)
        #expect(CatalogWantRequest.ref("r").key != CatalogWantRequest.track(one).key)
    }
}

struct CatalogAdminListTests {

    private let catalogs = [
        AdminCatalog(name: "b", displayName: "B", enabled: true),
        AdminCatalog(name: "a", displayName: "A", enabled: true),
        AdminCatalog(name: "c", displayName: "C", enabled: false),
        AdminCatalog(name: "d", displayName: "D", enabled: false, setup: "needs a key"),
    ]

    @Test("Turning one on adds it to the end; the rest keep their order")
    func turnOn() {
        #expect(AdminCatalogList.enabledList(catalogs, setting: "c", to: true) == ["b", "a", "c"])
    }

    @Test("Turning one off removes only it")
    func turnOff() {
        #expect(AdminCatalogList.enabledList(catalogs, setting: "b", to: false) == ["a"])
        let none = AdminCatalogList.enabledList(
            [AdminCatalog(name: "a", displayName: "A", enabled: true)], setting: "a", to: false
        )
        #expect(none == [])
    }

    @Test("Asking for what is already so changes nothing")
    func noChange() {
        #expect(AdminCatalogList.enabledList(catalogs, setting: "a", to: true) == ["b", "a"])
        #expect(AdminCatalogList.enabledList(catalogs, setting: "c", to: false) == ["b", "a"])
    }

    @Test("A switch re-renders from the server's answer, and the next change builds on it")
    @MainActor
    func settingsModel() async throws {
        let model = CatalogSettingsViewModel(api: MockAPIClient(autoSignIn: true))
        await model.load()
        let first = model.catalogs.map(\.name)
        #expect(model.catalogs.first?.enabled == true)
        let second = try #require(model.catalogs.first { !$0.enabled && !$0.needsSetup })
        #expect(await model.set(second, on: true))
        #expect(model.catalogs.filter(\.enabled).map(\.name) == [first[0], second.name])

        let firstOn = model.catalogs[0]
        #expect(await model.set(firstOn, on: false))
        #expect(model.catalogs.filter(\.enabled).map(\.name) == [second.name])
        // Already off: nothing to send.
        #expect(await model.set(model.catalogs.last!, on: false) == false)
    }
}

@MainActor
struct CatalogScreenTests {

    @Test("Search finds artists from the catalogs only when one is on")
    func searchArtists() async {
        let model = SearchViewModel(api: MockAPIClient(autoSignIn: true))
        model.query = "Juniper"
        await model.search()
        #expect(model.catalogArtists.isEmpty)
        #expect(model.hasSearchedCatalog == false)

        model.searchesCatalogs = true
        await model.search()
        #expect(model.catalogArtists.map(\.name) == ["Juniper Atlas"])
        #expect(model.catalogArtists.first?.libraryArtistID != nil)

        model.searchesCatalogs = false
        #expect(model.catalogArtists.isEmpty)
    }

    @Test("An artist page shelves its albums, and a want reloads it with the new state")
    func artistPageWant() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let found = try await api.catalogLookup(artist: "Juniper Atlas")
        let model = CatalogArtistViewModel(api: api, ref: found.ref)
        await model.load()
        let page = try #require(model.page)
        #expect(model.canWant)
        #expect(model.groups.first?.group == .albums)
        let wantable = try #require(page.albums.first { $0.libraryAlbumID == nil && $0.wanted == nil })

        let outcome = await model.want(.ref(wantable.ref))
        guard case .done(let message)? = outcome else {
            Issue.record("Expected a message, got \(String(describing: outcome))")
            return
        }
        #expect(!message.isEmpty)
        #expect(model.page?.albums.first { $0.ref == wantable.ref }?.wanted != nil)
        #expect(model.wants.inFlight.isEmpty)
    }

    @Test("Looking up a name no catalog has is a 404 with a message")
    func lookupMissing() async {
        await #expect(throws: APIError.self) {
            _ = try await MockAPIClient(autoSignIn: true).catalogLookup(artist: "Nobody At All")
        }
    }
}
