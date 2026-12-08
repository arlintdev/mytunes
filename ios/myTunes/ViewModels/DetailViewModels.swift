//
//  DetailViewModels.swift
//  myTunes
//

import Foundation
import Observation

@MainActor
@Observable
final class AlbumDetailViewModel {
    private(set) var detail: AlbumDetail?
    private(set) var isLoading = false
    private(set) var errorMessage: String?

    private let api: any MyTunesAPI
    private let albumID: Int
    private let offline: OfflineManager?

    init(api: any MyTunesAPI, albumID: Int, offline: OfflineManager? = nil) {
        self.api = api
        self.albumID = albumID
        self.offline = offline
    }

    var tracks: [Track] { detail?.tracks ?? [] }

    /// Grouped by disc, so multi-disc releases read properly.
    var discs: [(disc: Int, tracks: [Track])] {
        let grouped = Dictionary(grouping: tracks, by: \.disc)
        return grouped.keys.sorted().map { ($0, grouped[$0]!.sorted { $0.number < $1.number }) }
    }

    var isMultiDisc: Bool { discs.count > 1 }

    func load() async {
        guard detail == nil else { return }
        await reload()
    }

    func reload() async {
        isLoading = true
        errorMessage = nil
        do {
            detail = try await api.album(id: albumID)
        } catch is CancellationError {
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    func toggleFavorite(_ track: Track) async {
        let newValue = !track.favorite
        do {
            try await api.setFavorite(trackID: track.id, favorite: newValue)
            if let index = detail?.tracks.firstIndex(where: { $0.id == track.id }) {
                detail?.tracks[index].favorite = newValue
            }
            var updated = track
            updated.favorite = newValue
            offline?.favoriteChanged(updated, isFavorite: newValue)
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    /// Deletes a track from the library and drops it from this album's list in
    /// place. The album's own `trackCount` is left as the server last reported
    /// it rather than decremented locally: the header is a server-side
    /// aggregate, and guessing at it is how a count and a list start
    /// disagreeing.
    ///
    /// On failure the row stays and the error is shown.
    func delete(_ track: Track) async -> Bool {
        do {
            try await api.deleteTrack(id: track.id)
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            return false
        }
        detail?.tracks.removeAll { $0.id == track.id }
        offline?.forgetDeletedTrack(trackID: track.id)
        return true
    }
}

@MainActor
@Observable
final class ArtistDetailViewModel {
    private(set) var detail: ArtistDetail?
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    /// "Fans also like" (docs/API.md §19.7). Empty until someone has played
    /// this artist alongside anything — and on a server from before §19 —
    /// which hides the row rather than showing an error: it is a suggestion,
    /// and the page is complete without it.
    private(set) var related: [Artist] = []

    private let api: any MyTunesAPI
    private let artistID: Int

    init(api: any MyTunesAPI, artistID: Int) {
        self.api = api
        self.artistID = artistID
    }

    func load() async {
        guard detail == nil else { return }
        await reload()
    }

    func reload() async {
        isLoading = true
        errorMessage = nil
        async let relatedArtists = try? api.relatedArtists(artistID: artistID, limit: 20)
        do {
            detail = try await api.artist(id: artistID)
        } catch is CancellationError {
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        related = (await relatedArtists)?.items.filter { $0.id != artistID } ?? related
        isLoading = false
    }

    /// Every track by this artist, album by album, for "Play all".
    func allTracks() async -> [Track] {
        (try? await api.tracks(albumID: nil, artistID: artistID, query: nil, limit: 500, offset: 0).items) ?? []
    }
}
