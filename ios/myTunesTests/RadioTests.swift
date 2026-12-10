//
//  RadioTests.swift
//  myTunesTests
//
//  Radio, skips and picks (docs/API.md §22): reading what the server sends,
//  the rules for what counts as a skip or a pick, and the player keeping a
//  station going — topping the queue up as songs start, ending it when
//  something else plays, and starting again when the server has forgotten it.
//
//  The player tests run against the demo client, which keeps stations the
//  way the server does and records every skip and pick it is sent.
//

import Foundation
import Testing
@testable import myTunes

// MARK: - Decoding

struct RadioDecodingTests {

    private func decode<T: Decodable>(_ type: T.Type, _ json: String) throws -> T {
        try APIClient.decoder.decode(type, from: Data(json.utf8))
    }

    private let track = #"{"id":12,"album_id":1,"artist":"Radiohead","album":"In Rainbows","title":"15 Step","disc":1,"number":1,"duration_s":237,"stream_url":"/api/v1/tracks/12/stream","favorite":false}"#

    @Test("A station started on a song decodes, with its songs")
    func songStation() throws {
        let json = """
        {
          "station": {
            "id": "9f2c41d0a7b3e8c5d1",
            "title": "15 Step Radio",
            "subtitle": "Radiohead, Aphex Twin and more",
            "art_urls": ["/api/v1/albums/1/art"],
            "seed_track_id": 12,
            "seed_artist_id": 3,
            "downloads": true,
            "downloading": 2,
            "a_key_from_next_year": {"x": 1}
          },
          "tracks": [\(track), \(track.replacingOccurrences(of: #""id":12"#, with: #""id":13"#))]
        }
        """
        let page = try decode(RadioPage.self, json)
        #expect(page.station.id == "9f2c41d0a7b3e8c5d1")
        #expect(page.station.title == "15 Step Radio")
        #expect(page.station.subtitle == "Radiohead, Aphex Twin and more")
        #expect(page.station.artURLs == ["/api/v1/albums/1/art"])
        #expect(page.station.seedTrackID == 12)
        #expect(page.station.seedArtistID == 3)
        #expect(page.station.downloads)
        #expect(page.station.downloading == 2)
        #expect(page.station.isDownloading)
        #expect(page.tracks.map(\.id) == [12, 13])
    }

    @Test("A station started on an artist has no seed song")
    func artistStation() throws {
        let json = """
        {"station":{"id":"abc","title":"Radiohead Radio","subtitle":"Radiohead","art_urls":[],
                    "seed_track_id":null,"seed_artist_id":3,"downloads":false,"downloading":0},
         "tracks":[]}
        """
        let page = try decode(RadioPage.self, json)
        #expect(page.station.seedTrackID == nil)
        #expect(page.station.seedArtistID == 3)
        #expect(!page.station.downloads)
        #expect(!page.station.isDownloading)
        #expect(page.tracks.isEmpty)
    }

    @Test("Only the station's id is required, and a song that won't decode costs only that song")
    func lenient() throws {
        let json = #"{"station":{"id":"abc"},"tracks":[\#(track),{"title":"no id"},42]}"#
        let page = try decode(RadioPage.self, json)
        #expect(page.station.id == "abc")
        #expect(page.station.title == "Radio")
        #expect(page.station.subtitle == "")
        #expect(page.station.artURLs.isEmpty)
        #expect(page.station.downloading == 0)
        #expect(page.tracks.map(\.id) == [12])
    }

    @Test("Without a station there is nothing to play")
    func noStation() {
        #expect(throws: (any Error).self) { try decode(RadioPage.self, #"{"tracks":[]}"#) }
    }

    @Test("A skip is sent with the keys the contract names; a pick leaves ms_played out")
    func signalKeys() throws {
        let skip = ListeningSignal(trackID: 12, kind: .skip, msPlayed: 8_200)
        let skipJSON = try #require(
            JSONSerialization.jsonObject(with: JSONEncoder().encode(skip)) as? [String: Any]
        )
        #expect(skipJSON["track_id"] as? Int == 12)
        #expect(skipJSON["kind"] as? String == "skip")
        #expect(skipJSON["ms_played"] as? Int == 8_200)
        #expect(skipJSON["at"] != nil)

        let pick = ListeningSignal(trackID: 12, kind: .pick)
        let pickJSON = try #require(
            JSONSerialization.jsonObject(with: JSONEncoder().encode(pick)) as? [String: Any]
        )
        #expect(pickJSON["kind"] as? String == "pick")
        #expect(pickJSON["ms_played"] == nil)
    }
}

// MARK: - The rules

struct SkipRuleTests {

    @Test("Next or tapping another song before half of it is heard is a skip")
    func early() {
        #expect(ListeningRules.isSkip(.next, heard: 0, duration: 200))
        #expect(ListeningRules.isSkip(.next, heard: 99.9, duration: 200))
        #expect(ListeningRules.isSkip(.pickedAnother, heard: 8.2, duration: 200))
    }

    @Test("Half or more heard is not a skip")
    func halfHeard() {
        #expect(!ListeningRules.isSkip(.next, heard: 100, duration: 200))
        #expect(!ListeningRules.isSkip(.next, heard: 180, duration: 200))
        #expect(!ListeningRules.isSkip(.pickedAnother, heard: 150, duration: 200))
    }

    @Test(
        "Ending on its own, Previous, or playing a whole album, playlist or mix is never a skip",
        arguments: [ListeningRules.Leaving.ended, .previous, .playedCollection]
    )
    func notChosen(_ leaving: ListeningRules.Leaving) {
        #expect(!ListeningRules.isSkip(leaving, heard: 0, duration: 200))
        #expect(!ListeningRules.isSkip(leaving, heard: 5, duration: 200))
    }

    @Test("A song of unknown length is measured against a minute")
    func unknownLength() {
        #expect(ListeningRules.isSkip(.next, heard: 29, duration: 0))
        #expect(!ListeningRules.isSkip(.next, heard: 30, duration: 0))
    }
}

// MARK: - The player: skips and picks

@MainActor
struct PlayerSignalTests {

    private func songs(_ api: MockAPIClient) async throws -> [Track] {
        let tracks = try await api.tracks().items.sorted { $0.id < $1.id }
        try #require(tracks.count >= 4)
        return Array(tracks.prefix(4))
    }

    @Test("Tapping a song in a list is a pick; Play on the whole list is not")
    func pick() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let tracks = try await songs(api)

        player.play(tracks, source: "Album")
        try await settle()
        #expect(await api.signals.isEmpty, "Play on a whole album is not a pick")

        player.play(tracks, startingAt: 2, source: "Album", picked: true)
        let sent = try await signals(api, count: 2)
        #expect(sent.contains { $0.kind == .pick && $0.trackID == tracks[2].id })
        #expect(sent.contains { $0.kind == .skip && $0.trackID == tracks[0].id },
                "the song it moved on from had hardly started")
    }

    @Test("Next early on is a skip, with what was heard; Previous is not")
    func nextAndPrevious() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let tracks = try await songs(api)
        player.play(tracks, source: "Album")

        player.next()
        let sent = try await signals(api, count: 1)
        #expect(sent.first?.kind == .skip)
        #expect(sent.first?.trackID == tracks[0].id)
        #expect(sent.first?.msPlayed != nil)

        player.previous()
        try await settle()
        #expect(await api.signals.count == 1, "Previous is not a skip")
    }

    @Test("Tapping a song in Up Next is a pick, and a skip of the one playing")
    func upNext() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let tracks = try await songs(api)
        player.play(tracks, source: "Album")

        player.play(at: 3, picked: true)
        let sent = try await signals(api, count: 2)
        #expect(sent.contains { $0.kind == .skip && $0.trackID == tracks[0].id })
        #expect(sent.contains { $0.kind == .pick && $0.trackID == tracks[3].id })
        #expect(player.currentTrack?.id == tracks[3].id)
    }

    @Test("Playing a whole album over a song just started is not a skip")
    func collection() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let tracks = try await songs(api)
        player.play(tracks, source: "Album")
        player.play(Array(tracks.reversed()), source: "Playlist", shuffled: true)
        try await settle()
        #expect(await api.signals.isEmpty)
    }

    @Test("Tapping the song already playing is a pick but not a skip")
    func samesong() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let tracks = try await songs(api)
        player.play(tracks, source: "Album")
        player.play(tracks, startingAt: 0, source: "Album", picked: true)
        let sent = try await signals(api, count: 1)
        try await settle()
        #expect(sent.map(\.kind) == [.pick])
        #expect(await api.signals.count == 1)
    }
}

// MARK: - The player: radio

@MainActor
struct PlayerRadioTests {

    @Test("Radio on an artist plays the station's songs from the first, ten of them")
    func artist() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let page = try await api.startRadio(.artist(1))
        #expect(page.tracks.count == MockAPIClient.radioAhead)

        player.playRadio(page)

        #expect(player.station?.id == page.station.id)
        #expect(player.queue.map(\.id) == page.tracks.map(\.id))
        #expect(player.currentTrack?.id == page.tracks.first?.id)
        #expect(player.queueSource == page.station.title)
    }

    @Test("Radio on a song not playing plays that song, then the station's")
    func otherSong() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let seed = try #require(try await api.tracks().items.first)
        let page = try await api.startRadio(.track(seed.id))
        #expect(!page.tracks.contains { $0.id == seed.id }, "the seed is not among the station's songs")

        player.playRadio(page, from: seed)

        #expect(player.currentTrack?.id == seed.id)
        #expect(player.upNext.map(\.id) == page.tracks.map(\.id))
    }

    @Test("Radio on the song playing keeps it playing and replaces what follows")
    func playingSong() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let album = try await api.tracks().items.sorted { $0.id < $1.id }
        player.play(Array(album.prefix(5)), startingAt: 1, source: "Album")
        let playing = try #require(player.currentTrack)

        let page = try await api.startRadio(.track(playing.id))
        player.playRadio(page, from: playing)

        #expect(player.currentTrack?.id == playing.id)
        #expect(player.currentIndex == 1)
        #expect(player.upNext.map(\.id) == page.tracks.map(\.id))
        #expect(player.upNext.count == 10)
        try await settle()
        #expect(await api.signals.isEmpty, "carrying on with the same song skips nothing")
    }

    @Test("Each new song tops the queue back up to ten ahead")
    func topUp() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        player.playRadio(try await api.startRadio(.artist(1)))
        #expect(player.upNext.count == 9)

        player.next()
        try await waitUntil { player.upNext.count == 10 }
        player.next()
        player.next()
        try await waitUntil { player.upNext.count == 10 }
        #expect(player.station != nil)
    }

    @Test("Playing something else ends the station, on the server too")
    func playingElseEnds() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let page = try await api.startRadio(.artist(1))
        player.playRadio(page)

        player.play(try await api.tracks().items, source: "Songs")

        #expect(player.station == nil)
        try await waitUntil { await !api.hasStation(page.station.id) }
    }

    @Test("Stop Radio ends the station and keeps the songs it queued")
    func stop() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let page = try await api.startRadio(.artist(1))
        player.playRadio(page)

        player.stopRadio()

        #expect(player.station == nil)
        #expect(player.queue.map(\.id) == page.tracks.map(\.id))
        try await waitUntil { await !api.hasStation(page.station.id) }
        player.next()
        try await settle()
        #expect(player.upNext.count == 8, "a stopped station adds nothing")
    }

    @Test("Clearing the queue ends the station")
    func clear() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let page = try await api.startRadio(.artist(1))
        player.playRadio(page)

        await player.stopAndClear()

        #expect(player.station == nil)
        try await waitUntil { await !api.hasStation(page.station.id) }
    }

    @Test("A station the server has forgotten starts again on the song playing")
    func restart() async throws {
        let api = MockAPIClient(autoSignIn: true)
        let player = PlayerEngine(api: api)
        let page = try await api.startRadio(.artist(1))
        player.playRadio(page)
        await api.forgetStation(page.station.id)

        player.next()
        let playing = try #require(player.currentTrack)

        try await waitUntil { player.station?.id != page.station.id }
        let station = try #require(player.station)
        #expect(station.seedTrackID == playing.id)
        #expect(player.currentTrack?.id == playing.id)
        #expect(player.upNext.count == 10)
        #expect(await api.hasStation(station.id))
    }
}

// MARK: - Helpers

/// Long enough for fire-and-forget work to have happened, if it was going to.
@MainActor
private func settle() async throws {
    try await Task.sleep(for: .milliseconds(150))
}

/// Waits for the demo client to have been sent `count` skips and picks.
@MainActor
private func signals(_ api: MockAPIClient, count: Int) async throws -> [ListeningSignal] {
    try await waitUntil { await api.signals.count >= count }
    return await api.signals
}

@MainActor
private func waitUntil(
    timeout: Duration = .seconds(3),
    _ condition: () async -> Bool
) async throws {
    let deadline = ContinuousClock.now + timeout
    while ContinuousClock.now < deadline {
        if await condition() { return }
        try await Task.sleep(for: .milliseconds(20))
    }
    Issue.record("Timed out waiting")
}
