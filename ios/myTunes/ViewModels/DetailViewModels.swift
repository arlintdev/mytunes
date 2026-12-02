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
}

@MainActor
@Observable
final class ArtistDetailViewModel {
    private(set) var detail: ArtistDetail?
    private(set) var isLoading = false
    private(set) var errorMessage: String?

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
        do {
            detail = try await api.artist(id: artistID)
        } catch is CancellationError {
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    /// Every track by this artist, album by album, for "Play all".
    func allTracks() async -> [Track] {
        (try? await api.tracks(albumID: nil, artistID: artistID, query: nil, limit: 500, offset: 0).items) ?? []
    }
}
