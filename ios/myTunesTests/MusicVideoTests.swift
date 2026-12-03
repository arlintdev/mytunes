//
//  MusicVideoTests.swift
//  myTunesTests
//
//  Music videos (docs/API.md §18). The rule that matters most is the one that
//  costs money when it is wrong: on Wi-Fi Only, a video must never stream over
//  cellular, a phone's hotspot, or a network in Low Data Mode.
//

import Foundation
import Testing
@testable import myTunes

struct MusicVideoTests {

    private static let wifi = NetworkFacts(connected: true, unmetered: true, expensive: false, constrained: false)
    private static let cellular = NetworkFacts(connected: true, unmetered: false, expensive: true, constrained: false)
    private static let hotspot = NetworkFacts(connected: true, unmetered: true, expensive: true, constrained: false)
    private static let lowData = NetworkFacts(connected: true, unmetered: true, expensive: false, constrained: true)
    private static let offline = NetworkFacts(connected: false, unmetered: false, expensive: false, constrained: false)

    @Test("Wi-Fi Only plays videos on Wi-Fi and nowhere else")
    func wifiOnly() {
        #expect(VideoPolicy.allows(setting: .wifiOnly, network: Self.wifi))
        #expect(!VideoPolicy.allows(setting: .wifiOnly, network: Self.cellular))
        #expect(!VideoPolicy.allows(setting: .wifiOnly, network: Self.hotspot))
        #expect(!VideoPolicy.allows(setting: .wifiOnly, network: Self.lowData))
        #expect(!VideoPolicy.allows(setting: .wifiOnly, network: Self.offline))
    }

    @Test("Wi-Fi and Cellular plays them on any connection")
    func always() {
        #expect(VideoPolicy.allows(setting: .always, network: Self.wifi))
        #expect(VideoPolicy.allows(setting: .always, network: Self.cellular))
        #expect(VideoPolicy.allows(setting: .always, network: Self.hotspot))
        #expect(!VideoPolicy.allows(setting: .always, network: Self.offline))
    }

    @Test("Off, or a network not yet known, plays none")
    func offAndUnknown() {
        #expect(!VideoPolicy.allows(setting: .off, network: Self.wifi))
        #expect(!VideoPolicy.allows(setting: .wifiOnly, network: nil))
        #expect(!VideoPolicy.allows(setting: .always, network: nil))
    }

    @Test("A track carries its video, and only an available one plays")
    func decodesVideo() throws {
        let available = try decodeTrack(#"""
        {"id":13,"title":"Take On Me","video":{"status":"available","stream_url":"/api/v1/tracks/13/video","width":1440,"height":1080,"duration_s":244}}
        """#)
        #expect(available.hasVideo)
        #expect(available.video?.streamURL == "/api/v1/tracks/13/video")
        #expect(available.video?.width == 1440)
        #expect(available.video?.durationS == 244)

        let fetching = try decodeTrack(#"{"id":2,"video":{"status":"downloading","progress":0.4}}"#)
        #expect(!fetching.hasVideo)
        #expect(fetching.video?.isUnderWay == true)

        let none = try decodeTrack(#"{"id":3}"#)
        #expect(none.video == nil)
        #expect(!none.hasVideo)
    }

    @Test("A video this build cannot read never breaks its song")
    func lenient() throws {
        let future = try decodeTrack(#"{"id":4,"video":{"status":"transcoding"}}"#)
        #expect(future.video?.status == .unknown)
        #expect(!future.hasVideo)

        let garbled = try decodeTrack(#"{"id":5,"title":"Still here","video":"yes"}"#)
        #expect(garbled.title == "Still here")
        #expect(garbled.video == nil)
    }

    private func decodeTrack(_ json: String) throws -> Track {
        try JSONDecoder().decode(Track.self, from: Data(json.utf8))
    }
}
