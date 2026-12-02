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
        case albums, artists, favorites
        var id: String { rawValue }
        var label: String {
            switch self {
            case .albums: "Albums"
            case .artists: "Artists"
            case .favorites: "Favourites"
            }
        }
    }

    var section: Section = .albums
    var sort: AlbumSort = .added
    var filter: String = ""

    private(set) var albums: [Album] = []
    private(set) var artists: [Artist] = []
    private(set) var favorites: [Track] = []
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    private(set) var hasLoadedOnce = false

    private let api: any MyTunesAPI

    init(api: any MyTunesAPI) {
        self.api = api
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
            hasLoadedOnce = true
        } catch is CancellationError {
            // Pulling to refresh twice in a row is not an error.
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    func resort(to sort: AlbumSort) async {
        self.sort = sort
        do {
            albums = try await api.albums(artistID: nil, sort: sort, limit: 200, offset: 0).items
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    func toggleFavorite(_ track: Track) async {
        let newValue = !track.favorite
        do {
            try await api.setFavorite(trackID: track.id, favorite: newValue)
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
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}
