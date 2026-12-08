//
//  HomeModels.swift
//  myTunes
//
//  The home screen, mixes and recommendations (docs/API.md §19), as Codable
//  types.
//
//  Everything here decodes leniently, more so than the library types. Home is
//  a dozen lists assembled from a dozen sources, and it is the first thing the
//  app shows: one album with a field this build does not expect must cost that
//  album, not the whole screen. So a missing list is an empty one, an item that
//  will not decode is dropped (`Lossy`), and a mix kind this build has never
//  heard of is treated as a daily mix — the rule the contract states for it.
//

import Foundation

// MARK: - Lossy lists

/// A JSON array that keeps every element that decodes and drops the rest.
///
/// Wraps `[Element]` rather than extending `KeyedDecodingContainer`, so the
/// leniency is visible at the call site instead of being a global behaviour
/// every other decode would quietly inherit.
struct Lossy<Element: Decodable>: Decodable {
    var elements: [Element]

    init(from decoder: any Decoder) throws {
        var container = try decoder.unkeyedContainer()
        var out: [Element] = []
        while !container.isAtEnd {
            if let element = try? container.decode(Element.self) {
                out.append(element)
            } else {
                // Step over the element that failed; without this the
                // container never advances and the loop never ends.
                _ = try? container.decode(Skip.self)
            }
        }
        elements = out
    }

    /// Decodes anything at all — object, string, number, null — to move past
    /// it. A synthesised init would ask for an object and fail on the rest.
    private struct Skip: Decodable {
        init(from decoder: any Decoder) throws {}
    }
}

extension KeyedDecodingContainer {
    /// The list under `key`, or empty when it is missing, null, not a list, or
    /// made entirely of things that do not decode.
    func lossyList<Element: Decodable>(_ type: Element.Type, forKey key: Key) -> [Element] {
        ((try? decodeIfPresent(Lossy<Element>.self, forKey: key)) ?? nil)?.elements ?? []
    }
}

// MARK: - Listing

/// `{"items": [...], "total": n}` for the §19 endpoints. `Page` asks its items
/// to be `Encodable` too, which nothing here needs; this one also drops an
/// item that will not decode rather than failing the list.
struct Listing<Item: Decodable & Sendable>: Decodable, Sendable {
    var items: [Item]
    var total: Int

    init(items: [Item], total: Int? = nil) {
        self.items = items
        self.total = total ?? items.count
    }

    enum CodingKeys: String, CodingKey { case items, total }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        items = c.lossyList(Item.self, forKey: .items)
        total = (try? c.decodeIfPresent(Int.self, forKey: .total)) ?? items.count
    }
}

// MARK: - Mix

/// A generated playlist: a daily mix, On Repeat, a radio (§19.3).
struct Mix: Codable, Sendable, Identifiable, Hashable {
    enum Kind: String, Codable, Sendable {
        case daily
        case onRepeat = "on_repeat"
        case forgotten
        case fresh
        case discover
        case artistRadio = "artist_radio"
        case trackRadio = "track_radio"
        /// "Similar to *artist*" (§21): mostly songs the library doesn't
        /// have, so it has its own page and its own endpoint.
        case similar

        /// "A client must treat an unknown kind like `daily`."
        init(from decoder: any Decoder) throws {
            let raw = try decoder.singleValueContainer().decode(String.self)
            self = Kind(rawValue: raw) ?? .daily
        }

        var isRadio: Bool { self == .artistRadio || self == .trackRadio }
    }

    /// Which page opens a mix, and so which endpoint it is read from.
    enum Page: Equatable, Sendable {
        /// `GET /mixes/{id}`: library songs (§19.4).
        case library
        /// `GET /discover/mixes/{id}`: songs from the catalogs, some of them
        /// in the library (§21.2). Never `GET /mixes/{id}`, which has no such
        /// mix.
        case discover
    }

    /// The page this mix opens. Every kind but `similar` — an unknown one
    /// included, which is read as daily — is a library mix.
    var page: Page { kind == .similar ? .discover : .library }

    /// Opaque to the app beyond being handed back to `GET /mixes/{id}`.
    var id: String
    var kind: Kind
    var title: String
    var subtitle: String
    /// Up to four album covers, for a collage.
    var artURLs: [String]
    var trackCount: Int

    enum CodingKeys: String, CodingKey {
        case id, kind, title, subtitle
        case artURLs = "art_urls"
        case trackCount = "track_count"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        kind = (try? c.decodeIfPresent(Kind.self, forKey: .kind)) ?? .daily
        title = try c.decodeIfPresent(String.self, forKey: .title) ?? "Mix"
        subtitle = try c.decodeIfPresent(String.self, forKey: .subtitle) ?? ""
        artURLs = c.lossyList(String.self, forKey: .artURLs).filter { !$0.isEmpty }
        trackCount = try c.decodeIfPresent(Int.self, forKey: .trackCount) ?? 0
    }

    init(
        id: String, kind: Kind, title: String, subtitle: String = "",
        artURLs: [String] = [], trackCount: Int = 0
    ) {
        self.id = id
        self.kind = kind
        self.title = title
        self.subtitle = subtitle
        self.artURLs = artURLs
        self.trackCount = trackCount
    }

    /// The id of an artist's radio. Built here, once, so the format the
    /// server documents is written down in one place in the app.
    static func artistRadioID(_ artistID: Int) -> String { "artist-\(artistID)" }
    /// The id of the radio that starts with a song.
    static func trackRadioID(_ trackID: Int) -> String { "track-\(trackID)" }
}

/// `GET /mixes/{id}`: the mix and its songs, in play order.
struct MixDetail: Decodable, Sendable {
    var mix: Mix
    var tracks: [Track]

    init(mix: Mix, tracks: [Track]) {
        self.mix = mix
        self.tracks = tracks
    }

    enum CodingKeys: String, CodingKey { case mix, tracks }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        mix = try c.decode(Mix.self, forKey: .mix)
        tracks = c.lossyList(Track.self, forKey: .tracks)
    }
}

// MARK: - Rediscover

/// An album worth coming back to, and why (§19.5). On the wire it is an Album
/// with one more key, so it decodes the album from the same object.
struct RecAlbum: Decodable, Sendable, Identifiable, Hashable {
    var album: Album
    /// A short line for a person: "You played this 14 times, last in March".
    var reason: String?

    var id: Int { album.id }

    init(album: Album, reason: String?) {
        self.album = album
        self.reason = reason
    }

    enum CodingKeys: String, CodingKey { case reason }

    init(from decoder: any Decoder) throws {
        album = try Album(from: decoder)
        reason = try decoder.container(keyedBy: CodingKeys.self)
            .decodeIfPresent(String.self, forKey: .reason)
    }
}

// MARK: - Suggestions

/// Music not in the library, by an artist you play (§19.6): a search result
/// with the library artist it was found through.
struct Suggestion: Decodable, Sendable, Identifiable, Hashable {
    var result: SearchResult
    var because: String?

    var id: String { result.ref }

    init(result: SearchResult, because: String?) {
        self.result = result
        self.because = because
    }

    enum CodingKeys: String, CodingKey { case because }

    init(from decoder: any Decoder) throws {
        result = try SearchResult(from: decoder)
        because = try decoder.container(keyedBy: CodingKeys.self)
            .decodeIfPresent(String.self, forKey: .because)
    }
}

/// Where the background lookups behind suggestions have got to.
enum SuggestionsStatus: String, Decodable, Sendable {
    /// Every lookup has finished.
    case ready
    /// Lookups are running; ask again in a few seconds.
    case pending
    /// Nothing will be suggested here (a child account, or no provider that
    /// can search). The row is hidden rather than shown empty.
    case unavailable

    /// A status this build does not know shows what there is, which is what
    /// `ready` means. Hiding the row on an unknown word would make a new
    /// server look broken; retrying on one would poll for nothing.
    init(from decoder: any Decoder) throws {
        let raw = try decoder.singleValueContainer().decode(String.self)
        self = SuggestionsStatus(rawValue: raw) ?? .ready
    }
}

/// `GET /recommendations/suggestions`.
struct SuggestionsPage: Decodable, Sendable {
    var items: [Suggestion]
    var total: Int
    var status: SuggestionsStatus

    init(items: [Suggestion], total: Int, status: SuggestionsStatus) {
        self.items = items
        self.total = total
        self.status = status
    }

    enum CodingKeys: String, CodingKey { case items, total, status }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        items = c.lossyList(Suggestion.self, forKey: .items)
        total = (try? c.decodeIfPresent(Int.self, forKey: .total)) ?? items.count
        status = (try? c.decodeIfPresent(SuggestionsStatus.self, forKey: .status)) ?? .ready
    }
}

// MARK: - Home

/// "Because you listen to *artist*": artists that go with one of yours.
struct FansAlsoLike: Decodable, Sendable, Hashable {
    var artist: Artist
    var items: [Artist]

    init(artist: Artist, items: [Artist]) {
        self.artist = artist
        self.items = items
    }

    enum CodingKeys: String, CodingKey { case artist, items }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        artist = try c.decode(Artist.self, forKey: .artist)
        items = c.lossyList(Artist.self, forKey: .items)
    }
}

/// `GET /home` (§19.2). Every list is present and may be empty.
struct Home: Decodable, Sendable {
    var generatedAt: Date?
    var favoritesCount: Int
    var recentlyPlayed: [Album]
    var jumpBackIn: [Album]
    var mixes: [Mix]
    var topArtists: [Artist]
    var fansAlsoLike: FansAlsoLike?
    var rediscover: [RecAlbum]
    var recentlyAdded: [Album]
    var suggestions: [Suggestion]
    var suggestionsStatus: SuggestionsStatus
    var wanted: [MusicRequest]
    var wantedOpen: Int
    /// "Artists like *artist*", one row for each of the top three (§21.1).
    var similar: [SimilarRow]
    /// "Songs you might like": popular songs by the similar artists.
    var similarSongs: [CatalogTrack]
    /// Where the catalog lookups behind `similar` have got to. A server from
    /// before §21 sends none of these keys, which reads as `unavailable`:
    /// nothing is coming, so there is nothing to wait for.
    var similarStatus: SuggestionsStatus

    enum CodingKeys: String, CodingKey {
        case generatedAt = "generated_at"
        case favoritesCount = "favorites_count"
        case recentlyPlayed = "recently_played"
        case jumpBackIn = "jump_back_in"
        case mixes
        case topArtists = "top_artists"
        case fansAlsoLike = "fans_also_like"
        case rediscover
        case recentlyAdded = "recently_added"
        case suggestions
        case suggestionsStatus = "suggestions_status"
        case wanted
        case wantedOpen = "wanted_open"
        case similar
        case similarSongs = "similar_songs"
        case similarStatus = "similar_status"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        generatedAt = try? c.decodeIfPresent(Date.self, forKey: .generatedAt)
        favoritesCount = (try? c.decodeIfPresent(Int.self, forKey: .favoritesCount)) ?? 0
        recentlyPlayed = c.lossyList(Album.self, forKey: .recentlyPlayed)
        jumpBackIn = c.lossyList(Album.self, forKey: .jumpBackIn)
        mixes = c.lossyList(Mix.self, forKey: .mixes)
        topArtists = c.lossyList(Artist.self, forKey: .topArtists)
        // `null` when there is not enough to say; and a row with nobody in it
        // is no row, so an empty one is the same thing.
        let fans = (try? c.decodeIfPresent(FansAlsoLike.self, forKey: .fansAlsoLike)) ?? nil
        fansAlsoLike = fans?.items.isEmpty == false ? fans : nil
        rediscover = c.lossyList(RecAlbum.self, forKey: .rediscover)
        recentlyAdded = c.lossyList(Album.self, forKey: .recentlyAdded)
        suggestions = c.lossyList(Suggestion.self, forKey: .suggestions)
        suggestionsStatus = (try? c.decodeIfPresent(SuggestionsStatus.self, forKey: .suggestionsStatus)) ?? .ready
        wanted = c.lossyList(MusicRequest.self, forKey: .wanted)
        wantedOpen = (try? c.decodeIfPresent(Int.self, forKey: .wantedOpen)) ?? wanted.count
        similar = c.lossyList(SimilarRow.self, forKey: .similar)
        similarSongs = c.lossyList(CatalogTrack.self, forKey: .similarSongs)
        similarStatus = (try? c.decodeIfPresent(SuggestionsStatus.self, forKey: .similarStatus)) ?? .unavailable
    }

    init(
        generatedAt: Date? = .now,
        favoritesCount: Int = 0,
        recentlyPlayed: [Album] = [],
        jumpBackIn: [Album] = [],
        mixes: [Mix] = [],
        topArtists: [Artist] = [],
        fansAlsoLike: FansAlsoLike? = nil,
        rediscover: [RecAlbum] = [],
        recentlyAdded: [Album] = [],
        suggestions: [Suggestion] = [],
        suggestionsStatus: SuggestionsStatus = .ready,
        wanted: [MusicRequest] = [],
        wantedOpen: Int? = nil,
        similar: [SimilarRow] = [],
        similarSongs: [CatalogTrack] = [],
        similarStatus: SuggestionsStatus = .unavailable
    ) {
        self.generatedAt = generatedAt
        self.favoritesCount = favoritesCount
        self.recentlyPlayed = recentlyPlayed
        self.jumpBackIn = jumpBackIn
        self.mixes = mixes
        self.topArtists = topArtists
        self.fansAlsoLike = fansAlsoLike
        self.rediscover = rediscover
        self.recentlyAdded = recentlyAdded
        self.suggestions = suggestions
        self.suggestionsStatus = suggestionsStatus
        self.wanted = wanted
        self.wantedOpen = wantedOpen ?? wanted.count
        self.similar = similar
        self.similarSongs = similarSongs
        self.similarStatus = similarStatus
    }
}

// MARK: - Music like what you play (§21)

/// "Artists like *because*": artists like one of the person's top artists,
/// from the catalogs and from the library, and a mix of their songs.
struct SimilarRow: Decodable, Sendable, Hashable, Identifiable {
    /// The library artist the row is built around.
    var because: Artist
    /// §20.2 artists. One the library has carries `library_artist_id`, and
    /// one only the library knows may have an empty `ref`.
    var artists: [CatalogArtist]
    /// "Similar to *artist*", or nil while it would be too short.
    var mix: Mix?

    var id: Int { because.id }

    init(because: Artist, artists: [CatalogArtist] = [], mix: Mix? = nil) {
        self.because = because
        self.artists = artists
        self.mix = mix
    }

    enum CodingKeys: String, CodingKey { case because, artists, mix }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        because = try c.decode(Artist.self, forKey: .because)
        artists = c.lossyList(CatalogArtist.self, forKey: .artists)
        mix = (try? c.decodeIfPresent(Mix.self, forKey: .mix)) ?? nil
    }

    /// Nothing to show: no artists, and no mix to lead the row.
    var isEmpty: Bool { artists.isEmpty && mix == nil }
}

/// `GET /discover/mixes/{id}` (§21.2): a `similar` mix and its songs, in play
/// order. `mix` is nil, with `status` pending, while the catalog lookups
/// behind it are still running.
struct DiscoverMixDetail: Decodable, Sendable {
    var mix: Mix?
    var tracks: [CatalogTrack]
    var status: SuggestionsStatus
    /// False when nothing can be downloaded: no Want buttons.
    var canWant: Bool

    init(mix: Mix?, tracks: [CatalogTrack] = [], status: SuggestionsStatus = .ready, canWant: Bool = false) {
        self.mix = mix
        self.tracks = tracks
        self.status = status
        self.canWant = canWant
    }

    enum CodingKeys: String, CodingKey {
        case mix, tracks, status
        case canWant = "can_want"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        mix = (try? c.decodeIfPresent(Mix.self, forKey: .mix)) ?? nil
        tracks = c.lossyList(CatalogTrack.self, forKey: .tracks)
        status = (try? c.decodeIfPresent(SuggestionsStatus.self, forKey: .status)) ?? .ready
        canWant = (try? c.decodeIfPresent(Bool.self, forKey: .canWant)) ?? false
    }

    /// Still being put together: show "Finding songs…" and ask again.
    var isPending: Bool { mix == nil && status == .pending }
}
