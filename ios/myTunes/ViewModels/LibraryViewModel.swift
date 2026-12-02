//
//  LibraryViewModel.swift
//  myTunes
//

import Foundation
import Observation

@MainActor
@Observable
final class LibraryViewModel {
    enum Section: String, CaseIterable, Identifiable {
        case albums, artists, songs, favorites
        var id: String { rawValue }
        var label: String {
            switch self {
            case .albums: "Albums"
            case .artists: "Artists"
            case .songs: "Songs"
            case .favorites: "Favourites"
            }
        }
    }

    /// How the flat songs list is ordered. The library endpoints sort albums
    /// server-side (`?sort=`) but `GET /library/tracks` has no sort parameter,
    /// so this is applied here, over the whole list.
    enum TrackSort: String, CaseIterable, Identifiable {
        case title, artist, album, added
        var id: String { rawValue }
        var label: String {
            switch self {
            case .title: "Title"
            case .artist: "Artist"
            case .album: "Album"
            case .added: "Recently Added"
            }
        }
    }

    var section: Section = .albums
    var sort: AlbumSort = .added
    var filter: String = ""

    /// The songs list's order, remembered between launches.
    var trackSort: TrackSort {
        didSet { UserDefaults.standard.set(trackSort.rawValue, forKey: Self.trackSortKey) }
    }

    private static let trackSortKey = "LibrarySongsSort"

    private(set) var albums: [Album] = []
    private(set) var artists: [Artist] = []
    private(set) var tracks: [Track] = []
    private(set) var favorites: [Track] = []
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    private(set) var hasLoadedOnce = false
    /// True when the library is larger than `trackCeiling` and the songs list
    /// is therefore not all of it. Surfaced on screen rather than hidden: a
    /// list that quietly stops short is worse than one that says so.
    private(set) var tracksTruncated = false

    private let api: any MyTunesAPI
    /// Favouriting is the gesture that means "keep this with me", so every
    /// toggle is reported here. Optional because previews and tests build view
    /// models without one.
    private let offline: OfflineManager?

    init(api: any MyTunesAPI, offline: OfflineManager? = nil) {
        self.api = api
        self.offline = offline
        // Restored, not defaulted: the order the user chose is theirs.
        let stored = UserDefaults.standard.string(forKey: Self.trackSortKey) ?? ""
        trackSort = TrackSort(rawValue: stored) ?? .title
    }

    var filteredAlbums: [Album] {
        guard !filter.isEmpty else { return albums }
        return albums.filter {
            $0.title.localizedCaseInsensitiveContains(filter)
                || $0.artist.localizedCaseInsensitiveContains(filter)
        }
    }

    var filteredArtists: [Artist] {
        guard !filter.isEmpty else { return artists }
        return artists.filter { $0.name.localizedCaseInsensitiveContains(filter) }
    }

    /// The songs list as shown: filtered, then ordered. This exact array is
    /// what gets queued when a row is tapped, so what plays after a track is
    /// what is underneath it on screen.
    var filteredTracks: [Track] {
        sorted(matching(tracks))
    }

    private func matching(_ tracks: [Track]) -> [Track] {
        guard !filter.isEmpty else { return tracks }
        return tracks.filter {
            $0.title.localizedCaseInsensitiveContains(filter)
                || $0.artist.localizedCaseInsensitiveContains(filter)
                || $0.album.localizedCaseInsensitiveContains(filter)
        }
    }

    private func sorted(_ tracks: [Track]) -> [Track] {
        switch trackSort {
        case .title:
            tracks.sorted { compare($0.title, $1.title, then: $0, $1) }
        case .artist:
            tracks.sorted {
                $0.artist.localizedCaseInsensitiveCompare($1.artist) == .orderedSame
                    ? inAlbumOrder($0, $1)
                    : $0.artist.localizedCaseInsensitiveCompare($1.artist) == .orderedAscending
            }
        case .album:
            tracks.sorted {
                $0.album.localizedCaseInsensitiveCompare($1.album) == .orderedSame
                    ? inAlbumOrder($0, $1)
                    : $0.album.localizedCaseInsensitiveCompare($1.album) == .orderedAscending
            }
        case .added:
            // A track carries no timestamp of its own in the contract; its
            // album does, and a track arrives when its album does. Newest
            // first, then in album order within a release.
            tracks.sorted {
                let left = addedAt(for: $0)
                let right = addedAt(for: $1)
                if left == right { return inAlbumOrder($0, $1) }
                return left > right
            }
        }
    }

    private func compare(_ a: String, _ b: String, then left: Track, _ right: Track) -> Bool {
        let order = a.localizedCaseInsensitiveCompare(b)
        return order == .orderedSame ? inAlbumOrder(left, right) : order == .orderedAscending
    }

    /// A stable tie-break: disc, then track number, then id, so equal keys
    /// never reshuffle between renders.
    private func inAlbumOrder(_ a: Track, _ b: Track) -> Bool {
        if a.albumID != b.albumID, a.album != b.album {
            return a.album.localizedCaseInsensitiveCompare(b.album) == .orderedAscending
        }
        if a.disc != b.disc { return a.disc < b.disc }
        if a.number != b.number { return a.number < b.number }
        return a.id < b.id
    }

    private func addedAt(for track: Track) -> Date {
        albumsByID[track.albumID]?.addedAt ?? .distantPast
    }

    private var albumsByID: [Int: Album] {
        Dictionary(albums.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
    }

    var filteredFavorites: [Track] {
        guard !filter.isEmpty else { return favorites }
        return favorites.filter {
            $0.title.localizedCaseInsensitiveContains(filter)
                || $0.artist.localizedCaseInsensitiveContains(filter)
                || $0.album.localizedCaseInsensitiveContains(filter)
        }
    }

    var isEmpty: Bool {
        switch section {
        case .albums: albums.isEmpty
        case .artists: artists.isEmpty
        case .songs: tracks.isEmpty
        case .favorites: favorites.isEmpty
        }
    }

    func load(force: Bool = false) async {
        if hasLoadedOnce, !force { return }
        await reload()
    }

    func reload() async {
        isLoading = true
        errorMessage = nil
        do {
            // One round trip per collection, concurrently.
            async let albumsPage = api.albums(artistID: nil, sort: sort, limit: 200, offset: 0)
            async let artistsPage = api.artists(limit: 200, offset: 0)
            async let favoritesPage = api.favorites(limit: 200, offset: 0)
            albums = try await albumsPage.items
            artists = try await artistsPage.items
            favorites = try await favoritesPage.items
            try await loadAllTracks()
            hasLoadedOnce = true
        } catch is CancellationError {
            // Pulling to refresh twice in a row is not an error.
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    /// The flat songs list, paged until the library runs out.
    ///
    /// `GET /library/tracks` caps `limit` at 200 (§5), so a library bigger than
    /// that needs more than one request — a flat list of every song is the
    /// first view where that matters. Pages are fetched until `total` is
    /// reached, so the list is the whole library rather than its first 200.
    ///
    /// It is eager rather than scroll-driven because the sort is applied
    /// client-side, and you cannot order a list you have only part of. The
    /// proper fix for a very large library is a `sort` parameter on
    /// `GET /library/tracks` plus incremental paging here; until then
    /// `trackCeiling` bounds the work and `tracksTruncated` says so on screen
    /// rather than quietly cutting the list off.
    private static let trackPageSize = 200
    private static let trackCeiling = 5_000

    private func loadAllTracks() async throws {
        var collected: [Track] = []
        var offset = 0
        var truncated = false

        while true {
            let page = try await api.tracks(
                albumID: nil, artistID: nil, query: nil,
                limit: Self.trackPageSize, offset: offset
            )
            collected.append(contentsOf: page.items)
            offset += page.items.count

            if page.items.isEmpty || collected.count >= page.total { break }
            if collected.count >= Self.trackCeiling {
                truncated = collected.count < page.total
                break
            }
        }

        tracks = collected
        tracksTruncated = truncated
    }

    func resort(to sort: AlbumSort) async {
        self.sort = sort
        do {
            albums = try await api.albums(artistID: nil, sort: sort, limit: 200, offset: 0).items
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    /// Deletes a track from the library.
    ///
    /// The lists are updated in place rather than reloaded. A full reload after
    /// a delete would be several round trips, would scroll the user's position
    /// out from under them, and would make a one-row change look like the
    /// library reloading — for a result the app can work out itself. The album
    /// grid and the artist list are left alone: whether the album survived
    /// depends on how many tracks it had, which only the server knows, and a
    /// pull to refresh is the honest way to find out.
    ///
    /// On failure the row stays exactly where it was and the error is shown.
    /// There is no optimistic removal: a row that vanishes and comes back is a
    /// worse answer than one that never moved, especially for a destructive
    /// action where "did that work?" is the only question the user has.
    func delete(_ track: Track) async -> Bool {
        do {
            try await api.deleteTrack(id: track.id)
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            return false
        }
        forget(trackID: track.id)
        // The bytes go too: a deleted track that keeps its offline copy is
        // storage on the phone with nothing left in the app to reclaim it.
        offline?.forgetDeletedTrack(trackID: track.id)
        return true
    }

    /// Removes a track from every list this model holds.
    func forget(trackID: Int) {
        tracks.removeAll { $0.id == trackID }
        favorites.removeAll { $0.id == trackID }
    }

    func toggleFavorite(_ track: Track) async {
        let newValue = !track.favorite
        do {
            try await api.setFavorite(trackID: track.id, favorite: newValue)
            if let index = tracks.firstIndex(where: { $0.id == track.id }) {
                tracks[index].favorite = newValue
            }
            if newValue {
                if !favorites.contains(where: { $0.id == track.id }) {
                    var updated = track
                    updated.favorite = true
                    favorites.append(updated)
                    favorites.sort { $0.title < $1.title }
                }
            } else {
                favorites.removeAll { $0.id == track.id }
            }
            var updated = track
            updated.favorite = newValue
            offline?.favoriteChanged(updated, isFavorite: newValue)
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}
