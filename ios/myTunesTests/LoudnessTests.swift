//
//  LoudnessTests.swift
//  myTunesTests
//
//  Volume equalisation is the one feature here that can make the app worse by
//  working: a wrong multiplier is silence, or a track louder than the one
//  before it. These pin the arithmetic and, more importantly, the limits.
//

import Foundation
import Testing
@testable import myTunes

struct LoudnessTests {

    @Test("Off means untouched, whatever the gain")
    func disabled() {
        #expect(Loudness.multiplier(forGainDB: -12, enabled: false) == 1)
        #expect(Loudness.multiplier(forGainDB: 6, enabled: false) == 1)
        #expect(Loudness.gainApplied(forGainDB: -12, enabled: false) == nil)
        #expect(Loudness.describe(gainDB: -12, enabled: false) == nil)
    }

    @Test("An unanalysed track plays at its own level")
    func noGain() {
        // Not a gain of zero: nil means the server has not measured it, and
        // the app behaved this way before equalisation existed.
        #expect(Loudness.multiplier(forGainDB: nil, enabled: true) == 1)
        #expect(Loudness.gainApplied(forGainDB: nil, enabled: true) == nil)
        #expect(Loudness.describe(gainDB: nil, enabled: true) == "Not analysed yet")
    }

    @Test("A loud track is turned down")
    func attenuates() {
        // -6 dB is about half the amplitude.
        let half = Loudness.multiplier(forGainDB: -6, enabled: true)
        #expect(half > 0.49 && half < 0.51)

        // -20 dB is a tenth.
        let tenth = Loudness.multiplier(forGainDB: -20, enabled: true)
        #expect(tenth > 0.09 && tenth < 0.11)
    }

    @Test("A quiet track cannot be boosted and is left alone")
    func cannotBoost() {
        // AVPlayer's volume tops out at 1, so a positive gain has nowhere to
        // go. Documented in Loudness.swift; asserted here so a future change
        // that silently clamps to something else fails loudly.
        #expect(Loudness.multiplier(forGainDB: 4, enabled: true) == 1)
        #expect(Loudness.gainApplied(forGainDB: 4, enabled: true) == 0)
        #expect(Loudness.describe(gainDB: 4, enabled: true)?.contains("cannot be boosted") == true)
    }

    @Test("Already at the target changes nothing")
    func atTarget() {
        #expect(Loudness.multiplier(forGainDB: 0, enabled: true) == 1)
        #expect(Loudness.describe(gainDB: 0, enabled: true) == "Already at the target")
    }

    @Test("A wildly wrong measurement cannot mute a track")
    func flooredAtMinus24() {
        // The failure a user can report is one they can hear. -40 dB would be
        // inaudible and indistinguishable from a broken player.
        let floored = Loudness.multiplier(forGainDB: -40, enabled: true)
        let atFloor = Loudness.multiplier(forGainDB: -24, enabled: true)
        #expect(floored == atFloor)
        #expect(floored > 0.06)
        #expect(Loudness.gainApplied(forGainDB: -40, enabled: true) == -24)
    }

    @Test("Nonsense gains are ignored rather than applied")
    func nonFinite() {
        #expect(Loudness.multiplier(forGainDB: .nan, enabled: true) == 1)
        #expect(Loudness.multiplier(forGainDB: .infinity, enabled: true) == 1)
        #expect(Loudness.multiplier(forGainDB: -.infinity, enabled: true) == 1)
    }

    @Test("Every multiplier is a usable volume")
    func alwaysInRange() {
        for tenths in -400...400 {
            let m = Loudness.multiplier(forGainDB: Double(tenths) / 10, enabled: true)
            #expect(m > 0, "gain \(Double(tenths) / 10) muted the track")
            #expect(m <= 1, "gain \(Double(tenths) / 10) asked for more than full volume")
        }
    }

    @Test("A track decodes its gain, and its absence")
    func decoding() throws {
        let withGain = """
        {"id":1,"album_id":2,"artist":"A","album":"B","title":"C","disc":1,"number":1,
         "duration_s":100,"stream_url":"/s","favorite":false,"gain_db":-3.5}
        """
        let track = try JSONDecoder().decode(Track.self, from: Data(withGain.utf8))
        #expect(track.gainDB == -3.5)

        let without = """
        {"id":1,"album_id":2,"artist":"A","album":"B","title":"C","disc":1,"number":1,
         "duration_s":100,"stream_url":"/s","favorite":false}
        """
        let plain = try JSONDecoder().decode(Track.self, from: Data(without.utf8))
        #expect(plain.gainDB == nil)
    }
}
