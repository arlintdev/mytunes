//
//  LiveUpdatesTests.swift
//  myTunesTests
//
//  The one decision the poller makes: what counts as a change.
//

import Testing
@testable import myTunes

struct LiveUpdatesTests {

    private let base = SyncState(library: "a", playlists: "b", favorites: "c", requests: "d")

    @Test("The first answer is a baseline, not a change")
    func baseline() {
        #expect(LiveUpdates.changedAreas(from: nil, to: base).isEmpty)
    }

    @Test("Nothing moved, nothing reloads")
    func unchanged() {
        #expect(LiveUpdates.changedAreas(from: base, to: base).isEmpty)
    }

    @Test("Only the area that moved reloads")
    func oneArea() {
        var next = base
        next.playlists = "b2"
        #expect(LiveUpdates.changedAreas(from: base, to: next) == [.playlists])
    }

    @Test("Several areas can move at once")
    func several() {
        let next = SyncState(library: "a2", playlists: "b", favorites: "c2", requests: "d2")
        #expect(LiveUpdates.changedAreas(from: base, to: next) == [.library, .favorites, .requests])
    }
}
