//
//  Models.swift
//  myTunes
//
//  Typed representations of every object in docs/API.md (API contract v1).
//  Decoding is deliberately lenient where the contract says it must be:
//  unknown request statuses fall back to `.pending` so a new backend provider
//  cannot break a shipped build.
//

import Foundation

// MARK: - Envelopes

/// Standard list envelope used by every `/library/*` and `/playlists` endpoint:
/// `{"items": [...], "total": n}`.
struct Page<Item: Codable & Sendable>: Codable, Sendable {
    var items: [Item]
    var total: Int

    init(items: [Item], total: Int) {
        self.items = items
        self.total = total
    }

    static var empty: Page<Item> { Page(items: [], total: 0) }
}

/// `GET /search` uses `results` rather than `items`.
struct SearchEnvelope: Codable, Sendable {
    var results: [SearchResult]
}

/// `GET /requests` uses `requests` rather than `items`, and carries `total`.
struct RequestsEnvelope: Codable, Sendable {
    var requests: [MusicRequest]
    var total: Int
}

// MARK: - Auth

struct User: Codable, Sendable, Identifiable, Hashable {
    var id: Int
    var username: String
    var displayName: String
    var isAdmin: Bool

    enum CodingKeys: String, CodingKey {
        case id, username
        case displayName = "display_name"
        case isAdmin = "is_admin"
    }
}

/// Response body of `POST /auth/login` and `POST /auth/refresh`.
struct AuthSession: Codable, Sendable {
    var accessToken: String
    var refreshToken: String
    var expiresIn: Int
    var user: User

    enum CodingKeys: String, CodingKey {
        case accessToken = "access_token"
        case refreshToken = "refresh_token"
        case expiresIn = "expires_in"
        case user
    }
}

/// Response body of `POST /stream-token`.
struct StreamTokenResponse: Codable, Sendable {
    var token: String
    var expiresIn: Int

    enum CodingKeys: String, CodingKey {
        case token
        case expiresIn = "expires_in"
    }
}

// MARK: - Search

/// The `type=` filter on `GET /search`, and the client-side half of a
/// provider's `kinds` capability.
///
/// A scope is offered only when the chosen source says it deals in that kind
/// (see `ProviderInfo.searchScopes`), so this list is the set the app has UI
/// for rather than a claim about what any provider supports. A kind the server
/// knows and this app does not is ignored, which is how a new one ships without
/// an app update.
enum SearchScope: String, Sendable, CaseIterable, Identifiable {
    case all, artist, album, video
    var id: String { rawValue }

    var label: String {
        switch self {
        case .all: "All"
        case .artist: "Artists"
        case .album: "Albums"
        case .video: "Tracks"
        }
    }
}

struct SearchResult: Codable, Sendable, Identifiable, Hashable {
    /// Opaque provider handle. Stored and returned verbatim; never parsed.
    var ref: String
    /// `"album"` or `"artist"`. Kept as a raw string so an unexpected value
    /// renders rather than failing to decode.
    var type: String
    var title: String
    var artist: String?
    var year: Int?
    var mbid: String?
    var artURL: String?
    var inLibrary: Bool
    var requested: Bool
    var requestID: Int?
    /// Set when `in_library` is true, so the UI can deep-link into the library.
    var albumID: Int?

    var id: String { ref }

    enum CodingKeys: String, CodingKey {
        case ref, type, title, artist, year, mbid
        case artURL = "art_url"
        case inLibrary = "in_library"
        case requested
        case requestID = "request_id"
        case albumID = "album_id"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        ref = try c.decode(String.self, forKey: .ref)
        type = try c.decodeIfPresent(String.self, forKey: .type) ?? "album"
        title = try c.decode(String.self, forKey: .title)
        artist = try c.decodeIfPresent(String.self, forKey: .artist)
        year = try c.decodeIfPresent(Int.self, forKey: .year)
        mbid = try c.decodeIfPresent(String.self, forKey: .mbid)
        artURL = try c.decodeIfPresent(String.self, forKey: .artURL)
        inLibrary = try c.decodeIfPresent(Bool.self, forKey: .inLibrary) ?? false
        requested = try c.decodeIfPresent(Bool.self, forKey: .requested) ?? false
        requestID = try c.decodeIfPresent(Int.self, forKey: .requestID)
        albumID = try c.decodeIfPresent(Int.self, forKey: .albumID)
    }

    init(
        ref: String, type: String, title: String, artist: String? = nil, year: Int? = nil,
        mbid: String? = nil, artURL: String? = nil, inLibrary: Bool = false,
        requested: Bool = false, requestID: Int? = nil, albumID: Int? = nil
    ) {
        self.ref = ref
        self.type = type
        self.title = title
        self.artist = artist
        self.year = year
        self.mbid = mbid
        self.artURL = artURL
        self.inLibrary = inLibrary
        self.requested = requested
        self.requestID = requestID
        self.albumID = albumID
    }

    /// True when requesting this result would create a duplicate.
    var isRequestable: Bool { !inLibrary && !requested }
}

// MARK: - Requests

enum RequestStatus: String, Codable, Sendable, CaseIterable, Hashable {
    case pending
    case searching
    case downloading
    case importing
    case available
    case failed
    case cancelled

    /// The contract requires clients to treat an unrecognised status as
    /// `pending` rather than erroring, so new providers can introduce states
    /// without breaking shipped apps.
    init(from decoder: any Decoder) throws {
        let raw = try decoder.singleValueContainer().decode(String.self)
        self = RequestStatus(rawValue: raw.lowercased()) ?? .pending
    }

    var isOpen: Bool {
        switch self {
        case .pending, .searching, .downloading, .importing: true
        case .available, .failed, .cancelled: false
        }
    }

    var isCancellable: Bool { isOpen }

    var label: String {
        switch self {
        case .pending: "Queued"
        case .searching: "Searching"
        case .downloading: "Downloading"
        case .importing: "Importing"
        case .available: "In library"
        case .failed: "Failed"
        case .cancelled: "Cancelled"
        }
    }

    var systemImage: String {
        switch self {
        case .pending: "clock"
        case .searching: "magnifyingglass"
        case .downloading: "arrow.down.circle"
        case .importing: "tray.and.arrow.down"
        case .available: "checkmark.circle.fill"
        case .failed: "exclamationmark.triangle.fill"
        case .cancelled: "slash.circle"
        }
    }
}

struct MusicRequest: Codable, Sendable, Identifiable, Hashable {
    var id: Int
    var userID: Int
    var ref: String
    var artist: String?
    var title: String
    var year: Int?
    var artURL: String?
    var status: RequestStatus
    /// Populated only while `status == .downloading` (0.0–1.0).
    var progress: Double?
    var statusDetail: String?
    var error: String?
    var albumID: Int?
    /// The library track this request will displace when it arrives.
    ///
    /// Present so a pending replacement can be shown as one, rather than as an
    /// unexplained second request for something already in the library.
    var replacesTrackID: Int?
    var createdAt: Date
    var updatedAt: Date

    enum CodingKeys: String, CodingKey {
        case id
        case userID = "user_id"
        case ref, artist, title, year
        case artURL = "art_url"
        case status, progress
        case statusDetail = "status_detail"
        case error
        case albumID = "album_id"
        case replacesTrackID = "replaces_track_id"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(Int.self, forKey: .id)
        userID = try c.decodeIfPresent(Int.self, forKey: .userID) ?? 0
        ref = try c.decodeIfPresent(String.self, forKey: .ref) ?? ""
        artist = try c.decodeIfPresent(String.self, forKey: .artist)
        title = try c.decodeIfPresent(String.self, forKey: .title) ?? "Unknown"
        year = try c.decodeIfPresent(Int.self, forKey: .year)
        artURL = try c.decodeIfPresent(String.self, forKey: .artURL)
        status = try c.decodeIfPresent(RequestStatus.self, forKey: .status) ?? .pending
        progress = try c.decodeIfPresent(Double.self, forKey: .progress)
        statusDetail = try c.decodeIfPresent(String.self, forKey: .statusDetail)
        error = try c.decodeIfPresent(String.self, forKey: .error)
        albumID = try c.decodeIfPresent(Int.self, forKey: .albumID)
        replacesTrackID = try c.decodeIfPresent(Int.self, forKey: .replacesTrackID)
        createdAt = try c.decodeIfPresent(Date.self, forKey: .createdAt) ?? Date()
        updatedAt = try c.decodeIfPresent(Date.self, forKey: .updatedAt) ?? createdAt
    }

    init(
        id: Int, userID: Int = 1, ref: String, artist: String?, title: String, year: Int? = nil,
        artURL: String? = nil, status: RequestStatus, progress: Double? = nil,
        statusDetail: String? = nil, error: String? = nil, albumID: Int? = nil,
        replacesTrackID: Int? = nil, createdAt: Date = .now, updatedAt: Date = .now
    ) {
        self.id = id
        self.userID = userID
        self.ref = ref
        self.artist = artist
        self.title = title
        self.year = year
        self.artURL = artURL
        self.status = status
        self.progress = progress
        self.statusDetail = statusDetail
        self.error = error
        self.albumID = albumID
        self.replacesTrackID = replacesTrackID
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }
}

// MARK: - Library

struct Artist: Codable, Sendable, Identifiable, Hashable {
    var id: Int
    var name: String
    var albumCount: Int
    var trackCount: Int
    var artURL: String?

    enum CodingKeys: String, CodingKey {
        case id, name
        case albumCount = "album_count"
        case trackCount = "track_count"
        case artURL = "art_url"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(Int.self, forKey: .id)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? "Unknown Artist"
        albumCount = try c.decodeIfPresent(Int.self, forKey: .albumCount) ?? 0
        trackCount = try c.decodeIfPresent(Int.self, forKey: .trackCount) ?? 0
        artURL = try c.decodeIfPresent(String.self, forKey: .artURL)
    }

    init(id: Int, name: String, albumCount: Int, trackCount: Int, artURL: String? = nil) {
        self.id = id
        self.name = name
        self.albumCount = albumCount
        self.trackCount = trackCount
        self.artURL = artURL
    }
}

/// `GET /library/artists/{id}` — "artist plus its albums".
struct ArtistDetail: Codable, Sendable {
    var artist: Artist
    var albums: [Album]
}

enum AlbumSort: String, Sendable, CaseIterable, Identifiable {
    case added, title, year, artist
    var id: String { rawValue }

    var label: String {
        switch self {
        case .added: "Recently Added"
        case .title: "Title"
        case .year: "Year"
        case .artist: "Artist"
        }
    }
}

struct Album: Codable, Sendable, Identifiable, Hashable {
    var id: Int
    var artistID: Int
    var artist: String
    var title: String
    var year: Int?
    var trackCount: Int
    var durationS: Int
    var artURL: String?
    var addedAt: Date?

    enum CodingKeys: String, CodingKey {
        case id
        case artistID = "artist_id"
        case artist, title, year
        case trackCount = "track_count"
        case durationS = "duration_s"
        case artURL = "art_url"
        case addedAt = "added_at"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(Int.self, forKey: .id)
        artistID = try c.decodeIfPresent(Int.self, forKey: .artistID) ?? 0
        artist = try c.decodeIfPresent(String.self, forKey: .artist) ?? "Unknown Artist"
        title = try c.decodeIfPresent(String.self, forKey: .title) ?? "Unknown Album"
        year = try c.decodeIfPresent(Int.self, forKey: .year)
        trackCount = try c.decodeIfPresent(Int.self, forKey: .trackCount) ?? 0
        durationS = try c.decodeIfPresent(Int.self, forKey: .durationS) ?? 0
        artURL = try c.decodeIfPresent(String.self, forKey: .artURL)
        addedAt = try c.decodeIfPresent(Date.self, forKey: .addedAt)
    }

    init(
        id: Int, artistID: Int, artist: String, title: String, year: Int? = nil,
        trackCount: Int, durationS: Int, artURL: String? = nil, addedAt: Date? = nil
    ) {
        self.id = id
        self.artistID = artistID
        self.artist = artist
        self.title = title
        self.year = year
        self.trackCount = trackCount
        self.durationS = durationS
        self.artURL = artURL
        self.addedAt = addedAt
    }
}

/// `GET /library/albums/{id}` — "album plus its ordered tracks".
struct AlbumDetail: Codable, Sendable {
    var album: Album
    var tracks: [Track]
}

struct Track: Codable, Sendable, Identifiable, Hashable {
    var id: Int
    var albumID: Int
    var artist: String
    var album: String
    var title: String
    var disc: Int
    var number: Int
    var durationS: Int
    var format: String?
    var bitrate: Int?
    var size: Int?
    /// Server-relative path, e.g. `/api/v1/tracks/101/stream`. The stream token
    /// is appended by the API client, never stored here.
    var streamURL: String
    var favorite: Bool

    /// The adjustment, in decibels, that brings this track to the server's
    /// loudness target (docs/API.md §11).
    ///
    /// `nil` means the file has not been analysed, which is **not** the same as
    /// zero: zero is a real answer meaning "already at the target". A track
    /// without a gain plays at its own level, which is what this app did before
    /// volume equalisation existed.
    var gainDB: Double?

    enum CodingKeys: String, CodingKey {
        case id
        case albumID = "album_id"
        case artist, album, title, disc, number
        case durationS = "duration_s"
        case format, bitrate, size
        case streamURL = "stream_url"
        case favorite
        case gainDB = "gain_db"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(Int.self, forKey: .id)
        albumID = try c.decodeIfPresent(Int.self, forKey: .albumID) ?? 0
        artist = try c.decodeIfPresent(String.self, forKey: .artist) ?? "Unknown Artist"
        album = try c.decodeIfPresent(String.self, forKey: .album) ?? ""
        title = try c.decodeIfPresent(String.self, forKey: .title) ?? "Unknown Track"
        disc = try c.decodeIfPresent(Int.self, forKey: .disc) ?? 1
        number = try c.decodeIfPresent(Int.self, forKey: .number) ?? 0
        durationS = try c.decodeIfPresent(Int.self, forKey: .durationS) ?? 0
        format = try c.decodeIfPresent(String.self, forKey: .format)
        bitrate = try c.decodeIfPresent(Int.self, forKey: .bitrate)
        size = try c.decodeIfPresent(Int.self, forKey: .size)
        streamURL = try c.decodeIfPresent(String.self, forKey: .streamURL) ?? "/api/v1/tracks/\(id)/stream"
        favorite = try c.decodeIfPresent(Bool.self, forKey: .favorite) ?? false
        gainDB = try c.decodeIfPresent(Double.self, forKey: .gainDB)
    }

    init(
        id: Int, albumID: Int, artist: String, album: String, title: String, disc: Int = 1,
        number: Int, durationS: Int, format: String? = nil, bitrate: Int? = nil,
        size: Int? = nil, streamURL: String? = nil, favorite: Bool = false,
        gainDB: Double? = nil
    ) {
        self.id = id
        self.albumID = albumID
        self.artist = artist
        self.album = album
        self.title = title
        self.disc = disc
        self.number = number
        self.durationS = durationS
        self.format = format
        self.bitrate = bitrate
        self.size = size
        self.streamURL = streamURL ?? "/api/v1/tracks/\(id)/stream"
        self.favorite = favorite
        self.gainDB = gainDB
    }

    var qualityLabel: String? {
        guard let format else { return nil }
        if let bitrate { return "\(format.uppercased()) · \(bitrate) kbps" }
        return format.uppercased()
    }
}

// MARK: - Playlists

struct Playlist: Codable, Sendable, Identifiable, Hashable {
    var id: Int
    var name: String
    var trackCount: Int
    var durationS: Int
    var ownerID: Int
    var createdAt: Date?
    var updatedAt: Date?

    enum CodingKeys: String, CodingKey {
        case id, name
        case trackCount = "track_count"
        case durationS = "duration_s"
        case ownerID = "owner_id"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(Int.self, forKey: .id)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? "Untitled Playlist"
        trackCount = try c.decodeIfPresent(Int.self, forKey: .trackCount) ?? 0
        durationS = try c.decodeIfPresent(Int.self, forKey: .durationS) ?? 0
        ownerID = try c.decodeIfPresent(Int.self, forKey: .ownerID) ?? 0
        createdAt = try c.decodeIfPresent(Date.self, forKey: .createdAt)
        updatedAt = try c.decodeIfPresent(Date.self, forKey: .updatedAt)
    }

    init(
        id: Int, name: String, trackCount: Int = 0, durationS: Int = 0, ownerID: Int = 1,
        createdAt: Date? = nil, updatedAt: Date? = nil
    ) {
        self.id = id
        self.name = name
        self.trackCount = trackCount
        self.durationS = durationS
        self.ownerID = ownerID
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }
}

/// `GET /playlists/{id}` — playlist plus its ordered tracks.
struct PlaylistDetail: Codable, Sendable {
    var playlist: Playlist
    var tracks: [Track]
}

// MARK: - Health

struct LibraryStats: Codable, Sendable {
    var artists: Int
    var albums: Int
    var tracks: Int
    var lastScan: Date?

    enum CodingKeys: String, CodingKey {
        case artists, albums, tracks
        case lastScan = "last_scan"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        artists = try c.decodeIfPresent(Int.self, forKey: .artists) ?? 0
        albums = try c.decodeIfPresent(Int.self, forKey: .albums) ?? 0
        tracks = try c.decodeIfPresent(Int.self, forKey: .tracks) ?? 0
        lastScan = try c.decodeIfPresent(Date.self, forKey: .lastScan)
    }

    init(artists: Int, albums: Int, tracks: Int, lastScan: Date? = nil) {
        self.artists = artists
        self.albums = albums
        self.tracks = tracks
        self.lastScan = lastScan
    }
}

struct ProviderHealth: Codable, Sendable, Identifiable, Hashable {
    var name: String
    var healthy: Bool
    var id: String { name }
}

struct Health: Codable, Sendable {
    var status: String
    var version: String
    var library: LibraryStats
    var providers: [ProviderHealth]
}

// MARK: - Artwork

enum ArtSize: String, Sendable {
    case sm, md, lg
}

// MARK: - Formatting helpers

extension Int {
    /// `238` → `"3:58"`, `3725` → `"1:02:05"`.
    var asPlaybackDuration: String {
        Double(self).asPlaybackDuration
    }
}

extension Double {
    var asPlaybackDuration: String {
        guard isFinite, self >= 0 else { return "--:--" }
        let total = Int(rounded())
        let (h, m, s) = (total / 3600, (total % 3600) / 60, total % 60)
        return h > 0
            ? String(format: "%d:%02d:%02d", h, m, s)
            : String(format: "%d:%02d", m, s)
    }
}

extension Int {
    /// `2724` → `"45 min"`, used for album subtitles.
    var asApproximateDuration: String {
        if self < 60 { return "\(self) sec" }
        let minutes = Int((Double(self) / 60).rounded())
        if minutes < 60 { return "\(minutes) min" }
        let (h, m) = (minutes / 60, minutes % 60)
        return m == 0 ? "\(h) hr" : "\(h) hr \(m) min"
    }
}
