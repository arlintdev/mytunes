//
//  RemotePositionTests.swift
//  myTunesTests
//
//  The play bar's progress for a song playing on another device: carried
//  forward from the last heartbeat, and never claiming something no device is
//  doing.
//

import Foundation
import Testing
@testable import myTunes

struct RemotePositionTests {

    private func device(playing: Bool, stale: Bool = false, at seconds: Int, length: Int = 200) -> PlaybackDevice {
        var d = PlaybackDevice(
            deviceID: "mac", name: "Mac", positionMS: seconds * 1000, isPlaying: playing,
            isActive: true, stale: stale,
            track: Track(id: 1, albumID: 1, artist: "A", album: "B", title: "C", number: 1, durationS: length)
        )
        d.receivedAt = Date(timeIntervalSince1970: 1_000)
        return d
    }

    private let tenSecondsLater = Date(timeIntervalSince1970: 1_010)

    @Test("Playing: carried forward from the heartbeat")
    func advances() {
        #expect(device(playing: true, at: 30).position(at: tenSecondsLater) == 40)
    }

    @Test("Paused: stays where it was")
    func paused() {
        #expect(device(playing: false, at: 30).position(at: tenSecondsLater) == 30)
    }

    @Test("Unresponsive: not carried forward — it may have stopped")
    func stale() {
        #expect(device(playing: true, stale: true, at: 30).position(at: tenSecondsLater) == 30)
    }

    @Test("Never past the end of the song")
    func clamped() {
        #expect(device(playing: true, at: 195, length: 200).position(at: tenSecondsLater) == 200)
    }
}
