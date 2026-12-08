//
//  LiveUpdatesTests.swift
//  myTunesTests
//
//  The one decision the poller makes: what counts as a change.
//

import Foundation
import Testing
@testable import myTunes

struct LiveUpdatesTests {

    private let base = SyncState(library: "a", playlists: "b", favorites: "c", wanted: "d")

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
        let next = SyncState(library: "a2", playlists: "b", favorites: "c2", wanted: "d2")
        #expect(LiveUpdates.changedAreas(from: base, to: next) == [.library, .favorites, .wanted])
    }
}

// MARK: - Wanted under either name

struct SyncStateDecodingTests {

    private func decode(_ json: String) throws -> SyncState {
        try JSONDecoder().decode(SyncState.self, from: Data(json.utf8))
    }

    @Test("A newer server's `wanted` fingerprint is read")
    func newName() throws {
        let state = try decode(#"{"library":"a","playlists":"b","favorites":"c","requests":"d","wanted":"d"}"#)
        #expect(state.wanted == "d")
    }

    @Test("An older server, which only says `requests`, still reports Wanted changes")
    func oldName() throws {
        let state = try decode(#"{"library":"a","playlists":"b","favorites":"c","requests":"r1"}"#)
        #expect(state.wanted == "r1")
    }
}
