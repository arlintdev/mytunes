//
//  CatalogModels.swift
//  myTunes
//
//  Finding new music (docs/API.md §20): catalog artist and album pages, as
//  Codable types.
//
//  A catalog is a music database the server can look things up in. The app
//  knows none of them by name (docs/PLUGINS.md): it shows `display_name` and
//  hands refs back exactly as it got them. Everything decodes leniently, as
//  Home does — a page is put together from more than one catalog, and one
//  odd album must cost that album, not the page.
//

import Foundation

// MARK: - Which catalogs are on

/// One catalog that is on, as `GET /catalogs` lists it.
struct CatalogInfo: Decodable, Sendable, Hashable, Identifiable {
    var name: String
    var displayName: String

    var id: String { name }

    enum CodingKeys: String, CodingKey {
        case name
        case displayName = "display_name"
    }

    init(name: String, displayName: String) {
        self.name = name
        self.displayName = displayName
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decode(String.self, forKey: .name)
        displayName = (try? c.decodeIfPresent(String.self, forKey: .displayName)) ?? name
    }
}

/// `GET /catalogs` (§20.1). Empty for a child, or when no catalog is on:
/// then the app shows none of §20.
struct CatalogList: Decodable, Sendable, Equatable {
    var catalogs: [CatalogInfo]
    /// False when nothing can be downloaded, or for a child: pages show no
    /// Want buttons.
    var canWant: Bool

    static let none = CatalogList(catalogs: [], canWant: false)

    enum CodingKeys: String, CodingKey {
        case catalogs
        case canWant = "can_want"
    }

    init(catalogs: [CatalogInfo], canWant: Bool) {
        self.catalogs = catalogs
        self.canWant = canWant
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        catalogs = c.lossyList(CatalogInfo.self, forKey: .catalogs)
        canWant = (try? c.decodeIfPresent(Bool.self, forKey: .canWant)) ?? false
    }
}

// MARK: - Shapes (§20.2)

/// `{"id", "status"}` when something is already on the user's Wanted list.
struct CatalogWanted: Codable, Sendable, Hashable {
    var id: Int
    var status: RequestStatus

    init(id: Int, status: RequestStatus) {
        self.id = id
        self.status = status
    }

    enum CodingKeys: String, CodingKey { case id, status }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = (try? c.decodeIfPresent(Int.self, forKey: .id)) ?? 0
        status = (try? c.decodeIfPresent(RequestStatus.self, forKey: .status)) ?? .pending
    }
}

/// An artist in a catalog. `ref` is opaque: it is only ever handed back.
struct CatalogArtist: Decodable, Sendable, Hashable, Identifiable {
    var ref: String
    var name: String
    var disambiguation: String
    var imageURL: String
    var mbid: String
    var fans: Int
    /// Set when the library has this artist.
    var libraryArtistID: Int?
    var wanted: CatalogWanted?

    /// The ref, or for an artist only the library knows (§21.1: an empty
    /// ref and a library id), something just as unique.
    var id: String {
        if ref.isEmpty, let libraryArtistID { return "library-artist:\(libraryArtistID)" }
        return ref
    }

    enum CodingKeys: String, CodingKey {
        case ref, name, disambiguation, mbid, fans, wanted
        case imageURL = "image_url"
        case libraryArtistID = "library_artist_id"
    }

    init(
        ref: String, name: String, disambiguation: String = "", imageURL: String = "",
        mbid: String = "", fans: Int = 0, libraryArtistID: Int? = nil, wanted: CatalogWanted? = nil
    ) {
        self.ref = ref
        self.name = name
        self.disambiguation = disambiguation
        self.imageURL = imageURL
        self.mbid = mbid
        self.fans = fans
        self.libraryArtistID = libraryArtistID
        self.wanted = wanted
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        // Empty, or even missing, for an artist only the library knows.
        ref = c.string(.ref) ?? ""
        name = c.string(.name) ?? "Unknown Artist"
        disambiguation = c.string(.disambiguation) ?? ""
        imageURL = c.string(.imageURL) ?? ""
        mbid = c.string(.mbid) ?? ""
        fans = (try? c.decodeIfPresent(Int.self, forKey: .fans)) ?? 0
        libraryArtistID = try? c.decodeIfPresent(Int.self, forKey: .libraryArtistID)
        wanted = try? c.decodeIfPresent(CatalogWanted.self, forKey: .wanted)
    }

    /// "4.1M fans", or nil when the catalog does not count them.
    var fansLabel: String? {
        guard fans > 0 else { return nil }
        let count = fans.formatted(.number.notation(.compactName).precision(.significantDigits(2)))
        return "\(count) fan\(fans == 1 ? "" : "s")"
    }

    /// Enough of a library artist to open their library page.
    var libraryArtist: Artist? {
        libraryArtistID.map { Artist(id: $0, name: name, albumCount: 0, trackCount: 0, artURL: nil) }
    }

    /// Where tapping this artist goes: their library page when the library
    /// has them, otherwise their catalog page by ref, otherwise nowhere.
    var destination: CatalogArtistDestination? {
        if let libraryArtist { return .library(libraryArtist) }
        if !ref.isEmpty { return .catalog(ref: ref, name: name) }
        return nil
    }
}

/// Where a catalog artist opens.
enum CatalogArtistDestination: Hashable, Sendable {
    case library(Artist)
    case catalog(ref: String, name: String)
}

/// An album, EP or single in a catalog.
struct CatalogAlbum: Decodable, Sendable, Hashable, Identifiable {
    var ref: String
    var title: String
    var artist: String
    var artistRef: String
    var year: Int?
    /// `album`, `ep`, `single`, `compilation` or `live` — or a word this build
    /// has not heard of, which is shown among the albums.
    var type: String
    var artURL: String
    var trackCount: Int
    var mbid: String
    /// Set when the library has it: open it, don't offer Want.
    var libraryAlbumID: Int?
    var wanted: CatalogWanted?

    var id: String { ref }

    enum CodingKeys: String, CodingKey {
        case ref, title, artist, year, type, mbid, wanted
        case artistRef = "artist_ref"
        case artURL = "art_url"
        case trackCount = "track_count"
        case libraryAlbumID = "library_album_id"
    }

    init(
        ref: String, title: String, artist: String, artistRef: String = "", year: Int? = nil,
        type: String = "album", artURL: String = "", trackCount: Int = 0, mbid: String = "",
        libraryAlbumID: Int? = nil, wanted: CatalogWanted? = nil
    ) {
        self.ref = ref
        self.title = title
        self.artist = artist
        self.artistRef = artistRef
        self.year = year
        self.type = type
        self.artURL = artURL
        self.trackCount = trackCount
        self.mbid = mbid
        self.libraryAlbumID = libraryAlbumID
        self.wanted = wanted
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        ref = try c.decode(String.self, forKey: .ref)
        title = c.string(.title) ?? "Unknown Album"
        artist = c.string(.artist) ?? ""
        artistRef = c.string(.artistRef) ?? ""
        year = (try? c.decodeIfPresent(Int.self, forKey: .year)).flatMap { $0 > 0 ? $0 : nil }
        type = (c.string(.type) ?? "album").lowercased()
        artURL = c.string(.artURL) ?? ""
        trackCount = (try? c.decodeIfPresent(Int.self, forKey: .trackCount)) ?? 0
        mbid = c.string(.mbid) ?? ""
        libraryAlbumID = try? c.decodeIfPresent(Int.self, forKey: .libraryAlbumID)
        wanted = try? c.decodeIfPresent(CatalogWanted.self, forKey: .wanted)
    }

    /// Enough of a library album to open its page; the page loads the rest.
    var libraryAlbum: Album? {
        libraryAlbumID.map {
            Album(id: $0, artistID: 0, artist: artist, title: title, year: year, trackCount: trackCount, durationS: 0)
        }
    }
}

/// A song in a catalog. Songs have no ref: wanting one sends the song back as
/// the page gave it, and the server reads its title, artist and album.
struct CatalogTrack: Codable, Sendable, Hashable {
    var title: String
    var artist: String
    var album: String
    var albumRef: String
    var artURL: String
    var durationS: Int
    var disc: Int
    var position: Int
    var mbid: String
    /// Set when the library has this song: play it rather than offer Want.
    var libraryTrackID: Int?
    var libraryAlbumID: Int?
    var wanted: CatalogWanted?

    enum CodingKeys: String, CodingKey {
        case title, artist, album, disc, position, mbid, wanted
        case albumRef = "album_ref"
        case artURL = "art_url"
        case durationS = "duration_s"
        case libraryTrackID = "library_track_id"
        case libraryAlbumID = "library_album_id"
    }

    init(
        title: String, artist: String, album: String = "", albumRef: String = "", artURL: String = "",
        durationS: Int = 0, disc: Int = 1, position: Int = 0, mbid: String = "",
        libraryTrackID: Int? = nil, libraryAlbumID: Int? = nil, wanted: CatalogWanted? = nil
    ) {
        self.title = title
        self.artist = artist
        self.album = album
        self.albumRef = albumRef
        self.artURL = artURL
        self.durationS = durationS
        self.disc = disc
        self.position = position
        self.mbid = mbid
        self.libraryTrackID = libraryTrackID
        self.libraryAlbumID = libraryAlbumID
        self.wanted = wanted
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        title = try c.decode(String.self, forKey: .title)
        artist = c.string(.artist) ?? ""
        album = c.string(.album) ?? ""
        albumRef = c.string(.albumRef) ?? ""
        artURL = c.string(.artURL) ?? ""
        durationS = (try? c.decodeIfPresent(Int.self, forKey: .durationS)) ?? 0
        disc = (try? c.decodeIfPresent(Int.self, forKey: .disc)) ?? 1
        position = (try? c.decodeIfPresent(Int.self, forKey: .position)) ?? 0
        mbid = c.string(.mbid) ?? ""
        libraryTrackID = try? c.decodeIfPresent(Int.self, forKey: .libraryTrackID)
        libraryAlbumID = try? c.decodeIfPresent(Int.self, forKey: .libraryAlbumID)
        wanted = try? c.decodeIfPresent(CatalogWanted.self, forKey: .wanted)
    }

    /// Only what the server reads, plus what helps it pick the right song.
    /// Library and Wanted state are the server's own to work out again.
    func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(title, forKey: .title)
        try c.encode(artist, forKey: .artist)
        if !album.isEmpty { try c.encode(album, forKey: .album) }
        if !albumRef.isEmpty { try c.encode(albumRef, forKey: .albumRef) }
        if durationS > 0 { try c.encode(durationS, forKey: .durationS) }
        if !mbid.isEmpty { try c.encode(mbid, forKey: .mbid) }
    }
}

// MARK: - Pages

/// `GET /catalog/artist?ref=` (§20.4).
struct CatalogArtistPage: Decodable, Sendable {
    var artist: CatalogArtist
    var bio: String
    var topTracks: [CatalogTrack]
    /// Newest first. Grouped for display by `CatalogAlbumGroup`.
    var albums: [CatalogAlbum]
    var related: [CatalogArtist]
    var canWant: Bool

    enum CodingKeys: String, CodingKey {
        case artist, bio, albums, related
        case topTracks = "top_tracks"
        case canWant = "can_want"
    }

    init(
        artist: CatalogArtist, bio: String = "", topTracks: [CatalogTrack] = [],
        albums: [CatalogAlbum] = [], related: [CatalogArtist] = [], canWant: Bool = false
    ) {
        self.artist = artist
        self.bio = bio
        self.topTracks = topTracks
        self.albums = albums
        self.related = related
        self.canWant = canWant
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        artist = try c.decode(CatalogArtist.self, forKey: .artist)
        bio = (c.string(.bio) ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        topTracks = c.lossyList(CatalogTrack.self, forKey: .topTracks)
        albums = c.lossyList(CatalogAlbum.self, forKey: .albums)
        related = c.lossyList(CatalogArtist.self, forKey: .related)
        canWant = (try? c.decodeIfPresent(Bool.self, forKey: .canWant)) ?? false
    }
}

/// `GET /catalog/album?ref=` (§20.5).
struct CatalogAlbumPage: Decodable, Sendable {
    var album: CatalogAlbum
    var tracks: [CatalogTrack]
    var canWant: Bool

    enum CodingKeys: String, CodingKey {
        case album, tracks
        case canWant = "can_want"
    }

    init(album: CatalogAlbum, tracks: [CatalogTrack] = [], canWant: Bool = false) {
        self.album = album
        self.tracks = tracks
        self.canWant = canWant
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        album = try c.decode(CatalogAlbum.self, forKey: .album)
        tracks = c.lossyList(CatalogTrack.self, forKey: .tracks)
        canWant = (try? c.decodeIfPresent(Bool.self, forKey: .canWant)) ?? false
    }
}

// MARK: - Grouping a discography

/// The shelves an artist page shows, in order (§20.4).
enum CatalogAlbumGroup: String, CaseIterable, Sendable {
    case albums
    case singles
    case other

    var title: String {
        switch self {
        case .albums: "Albums"
        case .singles: "Singles & EPs"
        case .other: "Live & compilations"
        }
    }

    /// The shelf for a `type`. One this build has not heard of goes with the
    /// albums rather than being hidden.
    static func group(for type: String) -> CatalogAlbumGroup {
        switch type.lowercased() {
        case "single", "ep": .singles
        case "live", "compilation": .other
        default: .albums
        }
    }

    /// The discography split into shelves, each keeping the server's order
    /// (newest first). Empty shelves are left out.
    static func grouped(_ albums: [CatalogAlbum]) -> [CatalogShelf] {
        let byGroup = Dictionary(grouping: albums) { group(for: $0.type) }
        return allCases.compactMap { group in
            guard let items = byGroup[group], !items.isEmpty else { return nil }
            return CatalogShelf(group: group, albums: items)
        }
    }
}

/// One shelf of an artist's page.
struct CatalogShelf: Identifiable, Sendable {
    var group: CatalogAlbumGroup
    var albums: [CatalogAlbum]

    var id: CatalogAlbumGroup { group }
    var title: String { group.title }
}

// MARK: - Wanting (§20.7)

/// What `POST /catalog/want` is asked for: one song, or an album or a whole
/// artist by ref.
enum CatalogWantRequest: Encodable, Sendable, Hashable {
    case track(CatalogTrack)
    case ref(String)
    /// Every song in a §21 mix that the library doesn't have ("Want all").
    case mix(String)

    enum CodingKeys: String, CodingKey { case track, ref, mix }

    func encode(to encoder: any Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        switch self {
        case .track(let track): try c.encode(track, forKey: .track)
        case .ref(let ref): try c.encode(ref, forKey: .ref)
        case .mix(let id): try c.encode(id, forKey: .mix)
        }
    }

    /// Which button this is, so only the tapped one shows progress.
    var key: String {
        switch self {
        case .track(let t): "track:\(t.artist)|\(t.album)|\(t.disc)|\(t.position)|\(t.title)"
        case .ref(let ref): ref
        case .mix(let id): "mix:\(id)"
        }
    }
}

/// The answer to a want. `message` is shown as it is.
struct CatalogWantResult: Decodable, Sendable {
    struct Skipped: Decodable, Sendable, Hashable {
        var title: String
        /// `in_library`, `already_wanted`, `not_found` or `failed`.
        var reason: String
    }

    var added: [MusicRequest]
    var skipped: [Skipped]
    var message: String

    enum CodingKeys: String, CodingKey { case added, skipped, message }

    init(added: [MusicRequest] = [], skipped: [Skipped] = [], message: String) {
        self.added = added
        self.skipped = skipped
        self.message = message
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        added = c.lossyList(MusicRequest.self, forKey: .added)
        skipped = c.lossyList(Skipped.self, forKey: .skipped)
        let text = c.string(.message) ?? ""
        if text.isEmpty {
            message = added.isEmpty ? "Nothing was added to Wanted." : "Added \(added.count) to Wanted."
        } else {
            message = text
        }
    }
}

// MARK: - Turning catalogs on (§20.8), admin only

/// A catalog as an admin sees it in Settings › Find New Music.
struct AdminCatalog: Decodable, Sendable, Hashable, Identifiable {
    var name: String
    var displayName: String
    var description: String
    var enabled: Bool
    /// Why it cannot be turned on yet. Set: the switch is off and disabled,
    /// and this is shown under it.
    var setup: String?

    var id: String { name }

    enum CodingKeys: String, CodingKey {
        case name, description, enabled, setup
        case displayName = "display_name"
    }

    init(name: String, displayName: String, description: String = "", enabled: Bool, setup: String? = nil) {
        self.name = name
        self.displayName = displayName
        self.description = description
        self.enabled = enabled
        self.setup = setup
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        name = try c.decode(String.self, forKey: .name)
        displayName = c.string(.displayName) ?? name
        description = c.string(.description) ?? ""
        enabled = (try? c.decodeIfPresent(Bool.self, forKey: .enabled)) ?? false
        let text = c.string(.setup)?.trimmingCharacters(in: .whitespacesAndNewlines)
        setup = text?.isEmpty == false ? text : nil
    }

    var needsSetup: Bool { setup != nil }
}

/// `{"catalogs": [...]}` from `GET` and `PUT /admin/catalogs`.
struct AdminCatalogList: Decodable, Sendable {
    var catalogs: [AdminCatalog]

    init(catalogs: [AdminCatalog]) { self.catalogs = catalogs }

    enum CodingKeys: String, CodingKey { case catalogs }

    init(from decoder: any Decoder) throws {
        catalogs = try decoder.container(keyedBy: CodingKeys.self).lossyList(AdminCatalog.self, forKey: .catalogs)
    }

    /// The whole enabled list to `PUT` after one switch changes. Order
    /// matters — the first serves artist search — so the ones already on
    /// keep their places, and one turned on goes to the end.
    static func enabledList(_ catalogs: [AdminCatalog], setting name: String, to on: Bool) -> [String] {
        var list = catalogs.filter(\.enabled).map(\.name)
        if on {
            if !list.contains(name) { list.append(name) }
        } else {
            list.removeAll { $0 == name }
        }
        return list
    }
}

// MARK: - Refs in a query

enum CatalogRef {
    /// Only the unreserved characters go through as they are. Refs carry
    /// colons, and some carry `=`, `&` and `+`, which a query would otherwise
    /// split on or read as a space.
    static let queryAllowed: CharacterSet = {
        var set = CharacterSet()
        set.insert(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
        return set
    }()

    static func percentEncoded(_ value: String) -> String {
        value.addingPercentEncoding(withAllowedCharacters: queryAllowed) ?? value
    }
}

// MARK: - Helpers

private extension KeyedDecodingContainer {
    /// A string under `key`, or nil when it is missing, null or not a string.
    func string(_ key: Key) -> String? {
        try? decodeIfPresent(String.self, forKey: key)
    }
}
