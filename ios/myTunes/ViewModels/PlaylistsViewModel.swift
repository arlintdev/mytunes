//
//  PlaylistsViewModel.swift
//  myTunes
//

import Foundation
import Observation

@MainActor
@Observable
final class PlaylistsViewModel {
    private(set) var playlists: [Playlist] = []
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    private(set) var hasLoadedOnce = false

    private let api: any MyTunesAPI

    init(api: any MyTunesAPI) {
        self.api = api
    }

    func load() async {
        if hasLoadedOnce { return }
        await reload()
    }

    func reload() async {
        isLoading = true
        errorMessage = nil
        do {
            playlists = try await api.playlists(limit: 200, offset: 0).items
            hasLoadedOnce = true
        } catch is CancellationError {
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    func create(name: String) async {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        do {
            let playlist = try await api.createPlaylist(name: trimmed)
            playlists.append(playlist)
            playlists.sort { $0.name.localizedCaseInsensitiveCompare($1.name) == .orderedAscending }
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    func rename(_ playlist: Playlist, to name: String) async {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed != playlist.name else { return }
        do {
            let updated = try await api.renamePlaylist(id: playlist.id, name: trimmed)
            if let index = playlists.firstIndex(where: { $0.id == playlist.id }) {
                playlists[index] = updated
            }
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    func delete(_ playlist: Playlist) async {
        let previous = playlists
        playlists.removeAll { $0.id == playlist.id }
        do {
            try await api.deletePlaylist(id: playlist.id)
        } catch {
            playlists = previous
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    func add(trackIDs: [Int], to playlist: Playlist) async {
        do {
            try await api.addTracks(playlistID: playlist.id, trackIDs: trackIDs, position: nil)
            await reload()
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}

@MainActor
@Observable
final class PlaylistDetailViewModel {
    private(set) var detail: PlaylistDetail?
    private(set) var isLoading = false
    private(set) var errorMessage: String?

    private let api: any MyTunesAPI
    private let playlistID: Int
    private let offline: OfflineManager?

    init(api: any MyTunesAPI, playlistID: Int, offline: OfflineManager? = nil) {
        self.api = api
        self.playlistID = playlistID
        self.offline = offline
    }

    var tracks: [Track] { detail?.tracks ?? [] }

    func load() async {
        guard detail == nil else { return }
        await reload()
    }

    func reload() async {
        isLoading = true
        errorMessage = nil
        do {
            detail = try await api.playlist(id: playlistID)
        } catch is CancellationError {
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    func remove(atOffsets offsets: IndexSet) async {
        guard let detail else { return }
        let removed = offsets.map { detail.tracks[$0] }
        self.detail?.tracks.remove(atOffsets: offsets)
        for track in removed {
            do {
                try await api.removeTrack(playlistID: playlistID, trackID: track.id)
            } catch {
                errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
                await reload()
                return
            }
        }
    }

    /// `PUT /playlists/{id}/order` — a full reorder, per the contract.
    func move(fromOffsets offsets: IndexSet, toOffset destination: Int) async {
        guard detail != nil else { return }
        let previous = detail?.tracks ?? []
        detail?.tracks.move(fromOffsets: offsets, toOffset: destination)
        let order = (detail?.tracks ?? []).map(\.id)
        do {
            try await api.reorderPlaylist(id: playlistID, trackIDs: order)
        } catch {
            detail?.tracks = previous
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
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

    /// Deletes a track from the **library**, not from this playlist.
    ///
    /// Two different things on rows that look the same, which is why the
    /// playlist's own "remove" stays on `onDelete`/swipe-to-remove with no
    /// confirmation while this one is destructive and names the track. The
    /// server removes the track from every playlist as part of the delete, so
    /// dropping it from this one locally is reporting what happened and not a
    /// second request.
    func delete(_ track: Track) async -> Bool {
        do {
            try await api.deleteTrack(id: track.id)
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            return false
        }
        detail?.tracks.removeAll { $0.id == track.id }
        // Read, then write. `detail?.playlist.trackCount = detail?.tracks.count`
        // reads `detail` inside its own exclusive write and traps at runtime.
        if let remaining = detail?.tracks.count {
            detail?.playlist.trackCount = remaining
        }
        offline?.forgetDeletedTrack(trackID: track.id)
        return true
    }
}
