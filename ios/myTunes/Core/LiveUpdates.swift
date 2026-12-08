//
//  LiveUpdates.swift
//  myTunes
//
//  Keeps the lists on screen current when they change somewhere else — an
//  agent editing a playlist, another device favouriting a song, something
//  Wanted arriving in the background, an admin sharing an album with a child.
//
//  Before this, a list loaded once, when its screen first appeared, and then
//  never again unless pulled to refresh. On a phone that is a gesture away; a
//  Mac has no pull-to-refresh, so its lists simply went stale.
//
//  The server publishes a cheap fingerprint per area (GET /sync, docs/API.md
//  §17). This checks it every 15 seconds and on returning to the app, and
//  reloads only the areas whose fingerprint moved — so a quiet library costs
//  one tiny request a quarter-minute, and nothing reloads that did not change.
//

import Foundation
import OSLog

/// What changed, as a counter per area. Views watch the one they show and
/// reload when it moves.
@MainActor
@Observable
final class LiveUpdates {

    private(set) var library = 0
    private(set) var playlists = 0
    private(set) var favorites = 0
    private(set) var wanted = 0

    /// Called after a revision moves, so the app can reload its long-lived
    /// view models. Screens with their own models watch the counters instead.
    var onChange: ((Area) -> Void)?

    enum Area: Sendable { case library, playlists, favorites, wanted }

    private var api: any MyTunesAPI
    private var last: SyncState?
    private var loop: Task<Void, Never>?
    private let log = Logger(subsystem: "dev.notdone.mytunes", category: "live-updates")

    /// Short enough that a change made by an agent shows up while you are
    /// still looking at the screen it changed; long enough that a library
    /// nobody is touching costs almost nothing.
    private let interval: Duration = .seconds(15)

    init(api: any MyTunesAPI) {
        self.api = api
    }

    /// Points at a new client, as everything else does on sign-in. Forgets the
    /// last fingerprint: it belonged to another server, or another account.
    func replaceAPI(_ api: any MyTunesAPI) {
        self.api = api
        last = nil
        if loop != nil {
            stop()
            start()
        }
    }

    func start() {
        guard loop == nil else { return }
        loop = Task { [weak self] in
            while !Task.isCancelled {
                guard let self else { return }
                await self.check()
                try? await Task.sleep(for: self.interval)
            }
        }
    }

    func stop() {
        loop?.cancel()
        loop = nil
    }

    /// Checks right away, on returning to the app.
    func checkNow() {
        Task { await check() }
    }

    /// Reloads everything on screen whether or not anything changed — the
    /// Mac's ⌘R, for when you simply want to be sure.
    func refreshAll() {
        for area in [Area.library, .playlists, .favorites, .wanted] { bump(area) }
        checkNow()
    }

    private func check() async {
        guard let state = try? await api.syncState() else {
            // A failed check is a missed beat, not an error worth showing:
            // the next one will catch whatever changed.
            return
        }
        let changed = Self.changedAreas(from: last, to: state)
        last = state
        changed.forEach(bump)
    }

    /// Which areas moved between two answers.
    ///
    /// The first answer is a baseline, not a change: everything on screen was
    /// loaded moments ago, and treating it as new would reload it all again
    /// for nothing.
    nonisolated static func changedAreas(from old: SyncState?, to new: SyncState) -> [Area] {
        guard let old else { return [] }
        var out: [Area] = []
        if new.library != old.library { out.append(.library) }
        if new.playlists != old.playlists { out.append(.playlists) }
        if new.favorites != old.favorites { out.append(.favorites) }
        if new.wanted != old.wanted { out.append(.wanted) }
        return out
    }

    private func bump(_ area: Area) {
        switch area {
        case .library: library += 1
        case .playlists: playlists += 1
        case .favorites: favorites += 1
        case .wanted: wanted += 1
        }
        log.debug("\(String(describing: area), privacy: .public) changed elsewhere; reloading")
        onChange?(area)
    }
}

/// `GET /sync`: an opaque fingerprint per area. Only ever compared.
struct SyncState: Decodable, Sendable, Equatable {
    var library: String
    var playlists: String
    var favorites: String
    /// The Wanted fingerprint. A newer server sends it as `wanted` and as
    /// `requests` (always equal, §17); an older one only as `requests`.
    var wanted: String

    init(library: String, playlists: String, favorites: String, wanted: String) {
        self.library = library
        self.playlists = playlists
        self.favorites = favorites
        self.wanted = wanted
    }

    enum CodingKeys: String, CodingKey { case library, playlists, favorites, wanted, requests }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        library = try c.decodeIfPresent(String.self, forKey: .library) ?? ""
        playlists = try c.decodeIfPresent(String.self, forKey: .playlists) ?? ""
        favorites = try c.decodeIfPresent(String.self, forKey: .favorites) ?? ""
        wanted = try c.decodeIfPresent(String.self, forKey: .wanted)
            ?? c.decodeIfPresent(String.self, forKey: .requests)
            ?? ""
    }
}
