//
//  AppSection.swift
//  myTunes
//
//  Which top-level sections of the app exist right now.
//
//  The app's shape is not a constant. Wanted exists only because some
//  provider on this server said it can search (docs/PLUGINS.md: the
//  client knows nothing about providers and discovers what it can do at
//  runtime), and Queue exists only once there is something in the queue. On
//  iOS that decides which tabs are built; on macOS it decides which sidebar
//  rows are built. It is one decision, so it belongs in one place rather than
//  in two view layers that can drift apart.
//
//  The Mac sidebar is built from this. `RootView`'s `TabView` still spells the
//  same conditions out inline: it is being edited on another branch as this
//  lands, and a conflict there would cost more than the duplication does.
//  Pointing it at `available(for:)` afterwards is a few lines, and the tests
//  below are what makes that safe to do.
//
//  `available(for:)` returns only the sections that exist. Nothing is returned
//  disabled, or hidden, or greyed out: a section that does not exist is not in
//  the list, so no navigation can land on it and no view for it is ever
//  constructed. A myTunes server with no providers at all is a personal media
//  server and its client, and this is what makes the app exactly that — a
//  complete library browser and player with nothing missing from it.
//

import Foundation

/// A top-level destination: a tab on iOS, a sidebar row on the Mac.
enum AppSection: String, CaseIterable, Hashable, Sendable, Identifiable {
    /// First, and where the app opens (docs/API.md §19.8).
    case home
    case library
    case search
    /// What used to be Requests. The wire still says `requests` in places
    /// (§4 keeps both names); the person only ever reads "Wanted".
    case wanted
    case playlists
    case queue

    var id: String { rawValue }

    var title: String {
        switch self {
        case .home: "Home"
        case .library: "Library"
        case .search: "Search"
        case .wanted: "Wanted"
        case .playlists: "Playlists"
        case .queue: "Queue"
        }
    }

    var systemImage: String {
        switch self {
        case .home: "house"
        case .library: "square.stack"
        case .search: "magnifyingglass"
        case .wanted: "arrow.down.circle"
        case .playlists: "music.note.list"
        case .queue: "list.bullet"
        }
    }

    /// What the app knows about itself that decides which sections exist.
    ///
    /// Two booleans rather than an `AppModel`, so the rule can be read — and
    /// tested — without a session, a server or a player.
    struct Conditions: Equatable, Sendable {
        /// Any provider on this server reported the `search` capability.
        var canSearch: Bool
        /// There is at least one track in the player's queue.
        var hasQueue: Bool

        init(canSearch: Bool, hasQueue: Bool) {
            self.canSearch = canSearch
            self.hasQueue = hasQueue
        }
    }

    /// Whether this one section exists under these conditions.
    func exists(under conditions: Conditions) -> Bool {
        switch self {
        case .home, .library, .search, .playlists:
            // The library and playlists are the product, and Home and Search
            // are ways into them. They are always here, including on a server
            // with no providers and no network — Home has no "You might like"
            // row there, and Search searches the library alone.
            return true
        case .wanted:
            // Wanting is what you do with a provider's search result: a server
            // that cannot search cannot be asked for anything, and a Wanted
            // screen on it would list nothing and offer nothing.
            return conditions.canSearch
        case .queue:
            // A queue of nothing is not a place to be.
            return conditions.hasQueue
        }
    }

    /// Every section that exists, in the order they are shown.
    ///
    /// `allCases` order is the display order, so a new section is added in one
    /// place with one condition.
    static func available(for conditions: Conditions) -> [AppSection] {
        allCases.filter { $0.exists(under: conditions) }
    }
}
