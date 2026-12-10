//
//  RadioModels.swift
//  myTunes
//
//  Radio, skips and picks (docs/API.md §22), as Codable types, and the rules
//  for when a song counts as skipped or picked.
//
//  A station is the server's: it keeps the queue ten songs ahead for as long
//  as it plays. The app starts one, asks it for more each time a song starts,
//  and ends it when the listener plays something else.
//

import Foundation

// MARK: - Radio

/// What a station is started on.
enum RadioSeed: Sendable, Equatable {
    case track(Int)
    case artist(Int)
}

/// A radio station as the app sees it (§22.1).
struct RadioStation: Decodable, Sendable, Equatable {
    /// Opaque, handed back to `POST /radio/{id}/next` and `DELETE /radio/{id}`.
    var id: String
    var title: String
    var subtitle: String
    var artURLs: [String]
    /// The song it was started on; nil for a station started on an artist.
    var seedTrackID: Int?
    var seedArtistID: Int?
    /// Whether it adds songs the library doesn't have yet.
    var downloads: Bool
    /// How many of those it is getting now. While above 0, the app asks again
    /// once a minute.
    var downloading: Int

    enum CodingKeys: String, CodingKey {
        case id, title, subtitle, downloads, downloading
        case artURLs = "art_urls"
        case seedTrackID = "seed_track_id"
        case seedArtistID = "seed_artist_id"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        title = (try? c.decodeIfPresent(String.self, forKey: .title)) ?? "Radio"
        subtitle = (try? c.decodeIfPresent(String.self, forKey: .subtitle)) ?? ""
        artURLs = c.lossyList(String.self, forKey: .artURLs).filter { !$0.isEmpty }
        seedTrackID = (try? c.decodeIfPresent(Int.self, forKey: .seedTrackID)) ?? nil
        seedArtistID = (try? c.decodeIfPresent(Int.self, forKey: .seedArtistID)) ?? nil
        downloads = (try? c.decodeIfPresent(Bool.self, forKey: .downloads)) ?? false
        downloading = max(0, (try? c.decodeIfPresent(Int.self, forKey: .downloading)) ?? 0)
    }

    init(
        id: String, title: String, subtitle: String = "", artURLs: [String] = [],
        seedTrackID: Int? = nil, seedArtistID: Int? = nil, downloads: Bool = false, downloading: Int = 0
    ) {
        self.id = id
        self.title = title
        self.subtitle = subtitle
        self.artURLs = artURLs
        self.seedTrackID = seedTrackID
        self.seedArtistID = seedArtistID
        self.downloads = downloads
        self.downloading = downloading
    }

    /// Whether it is getting songs the library doesn't have yet.
    var isDownloading: Bool { downloading > 0 }
}

/// `POST /radio` and `POST /radio/{id}/next`: the station, and the songs to
/// queue. From `POST /radio` they come after the seed song, which is not
/// among them.
struct RadioPage: Decodable, Sendable {
    var station: RadioStation
    var tracks: [Track]

    init(station: RadioStation, tracks: [Track]) {
        self.station = station
        self.tracks = tracks
    }

    enum CodingKeys: String, CodingKey { case station, tracks }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        station = try c.decode(RadioStation.self, forKey: .station)
        tracks = c.lossyList(Track.self, forKey: .tracks)
    }
}

// MARK: - Skips and picks

/// A skip or a pick, for `POST /signals` (§22.4).
struct ListeningSignal: Encodable, Sendable, Equatable {
    enum Kind: String, Encodable, Sendable {
        /// Left before half of it was heard, by choice.
        case skip
        /// Chosen by the listener, one song on its own.
        case pick
    }

    var trackID: Int
    var kind: Kind
    var msPlayed: Int?
    var at: Date

    init(trackID: Int, kind: Kind, msPlayed: Int? = nil, at: Date = Date()) {
        self.trackID = trackID
        self.kind = kind
        self.msPlayed = msPlayed
        self.at = at
    }

    enum CodingKeys: String, CodingKey {
        case kind, at
        case trackID = "track_id"
        case msPlayed = "ms_played"
    }
}

/// When moving between songs says something about them (§22.4).
///
/// Pure, so the tests can hold the player to the contract without playing
/// anything.
enum ListeningRules {

    /// How the player came to leave the song playing.
    enum Leaving: Equatable, Sendable {
        /// Next, on screen, on the lock screen or on a keyboard.
        case next
        /// Another single song was tapped to play: in a list, a search
        /// result, or Up Next.
        case pickedAnother
        /// Previous, back to the song before.
        case previous
        /// It played to its end, and the queue moved on.
        case ended
        /// A whole album, playlist, mix or radio was played instead.
        case playedCollection
    }

    /// A length to measure "half" against when the song's own isn't known.
    static let fallbackDuration: Double = 60

    /// Whether leaving a song after hearing `heard` seconds of it, of
    /// `duration`, counts as skipping it: only by choosing to move on
    /// (Next, or tapping another song), and only before half of it.
    static func isSkip(_ leaving: Leaving, heard: Double, duration: Double) -> Bool {
        guard leaving == .next || leaving == .pickedAnother else { return false }
        let length = duration > 0 ? duration : fallbackDuration
        return heard < length / 2
    }
}
