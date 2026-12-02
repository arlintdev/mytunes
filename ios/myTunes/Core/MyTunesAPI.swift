//
//  MyTunesAPI.swift
//  myTunes
//
//  The single abstraction the rest of the app talks to. `APIClient` is the real
//  HTTP implementation; `MockAPIClient` serves believable sample data so both
//  SwiftUI previews and a full simulator run work with no server at all.
//
//  Nothing above this protocol knows about HTTP, headers, tokens or JSON.
//

import Foundation

protocol MyTunesAPI: AnyObject, Sendable, OfflineSource {

    // MARK: Auth
    func login(username: String, password: String) async throws -> User
    func logout() async
    func currentUser() async -> User?
    func restoreSession() async throws -> User?
    func health() async throws -> Health

    // MARK: Provider discovery
    /// `GET /providers`. Everything the app is allowed to know about providers.
    /// Read after login and on resume; see docs/PLUGINS.md.
    func providers() async throws -> [ProviderInfo]

    // MARK: Search & requests
    /// `source` is a `name` from `providers()`, passed back verbatim. `nil`
    /// lets the server use its default provider.
    func search(query: String, scope: SearchScope, limit: Int, source: String?) async throws -> [SearchResult]
    func createRequest(ref: String, note: String?) async throws -> MusicRequest
    func requests(status: RequestStatus?, limit: Int, offset: Int) async throws -> Page<MusicRequest>
    func cancelRequest(id: Int) async throws

    // MARK: Library
    func artists(limit: Int, offset: Int) async throws -> Page<Artist>
    func artist(id: Int) async throws -> ArtistDetail
    func albums(artistID: Int?, sort: AlbumSort, limit: Int, offset: Int) async throws -> Page<Album>
    func album(id: Int) async throws -> AlbumDetail
    func tracks(albumID: Int?, artistID: Int?, query: String?, limit: Int, offset: Int) async throws -> Page<Track>
    func favorites(limit: Int, offset: Int) async throws -> Page<Track>
    func setFavorite(trackID: Int, favorite: Bool) async throws
    /// `DELETE /library/tracks/{id}`. Removes the track from the library for
    /// everyone, not just this user — the library is the shared layer.
    ///
    /// On the server this moves the audio out of the music root into a trash
    /// directory and keeps it for a retention period, which is why the app can
    /// offer it on a swipe at all. The app does not know or care where that is:
    /// what it relies on is that the call is recoverable server-side and that
    /// a `204` means the track is gone from every list.
    func deleteTrack(id: Int) async throws
    /// `DELETE /library/albums/{id}`. The album, its tracks and its artwork.
    func deleteAlbum(id: Int) async throws

    // MARK: Playlists
    func playlists(limit: Int, offset: Int) async throws -> Page<Playlist>
    func playlist(id: Int) async throws -> PlaylistDetail
    func createPlaylist(name: String) async throws -> Playlist
    func renamePlaylist(id: Int, name: String) async throws -> Playlist
    func deletePlaylist(id: Int) async throws
    func addTracks(playlistID: Int, trackIDs: [Int], position: Int?) async throws
    func removeTrack(playlistID: Int, trackID: Int) async throws
    func reorderPlaylist(id: Int, trackIDs: [Int]) async throws

    // MARK: History
    func recordPlay(trackID: Int, playedAt: Date, msPlayed: Int) async

    // MARK: Media URLs
    /// Playable URL for `track`, with `?token=` from `POST /stream-token` appended.
    func streamURL(for track: Track) async throws -> URL
    /// The same URL, for a transfer rather than for playback.
    ///
    /// A media token lasts an hour. Playback only needs one that is valid when
    /// the first bytes are asked for — an expiry mid-track surfaces as a failed
    /// item, and the player re-fetches and resumes. A background download of a
    /// multi-megabyte file needs one that will still be valid when the transfer
    /// *finishes*, so this asks for a token with real life left in it rather
    /// than whatever the player last cached.
    func downloadURL(for track: Track) async throws -> URL
    /// Artwork URL for an album, or `nil` when the backend has no artwork route
    /// (demo mode) so callers draw a generated placeholder instead.
    func artworkURL(albumID: Int, size: ArtSize) async -> URL?
    /// Artwork for an arbitrary contract-supplied path or absolute URL
    /// (`art_url` on artists, search results and requests).
    func artworkURL(path: String?, size: ArtSize) async -> URL?
    /// Called when a media request came back 401 so the cached token is dropped.
    func invalidateStreamToken() async

    // MARK: Session & biometric gate
    /// Installed once by `AppModel`. Fired when a refresh is terminally
    /// rejected, exactly once per revocation however many requests were
    /// waiting on it, so the app signs out cleanly rather than N times.
    func setSessionExpiredHandler(_ handler: (@Sendable () -> Void)?) async
    /// Supplies the token pair read out of a biometrically protected Keychain
    /// item after a successful `LAContext` evaluation.
    func adoptUnlocked(_ credentials: StoredCredentials) async
    /// Re-writes the stored credentials with or without the Keychain access
    /// control that requires user presence.
    @discardableResult
    func setBiometricProtection(_ enabled: Bool) async -> Bool
}

// MARK: - Session defaults

/// Demo mode has no tokens and no Keychain item, so these are no-ops there.
extension MyTunesAPI {
    func setSessionExpiredHandler(_ handler: (@Sendable () -> Void)?) async {}
    func adoptUnlocked(_ credentials: StoredCredentials) async {}
    @discardableResult
    func setBiometricProtection(_ enabled: Bool) async -> Bool { false }
}

// MARK: - Media defaults

extension MyTunesAPI {
    /// An implementation with no token to manage (demo mode) has nothing to
    /// do differently for a download.
    func downloadURL(for track: Track) async throws -> URL {
        try await streamURL(for: track)
    }
}

// MARK: - Convenience defaults

extension MyTunesAPI {
    func artists() async throws -> Page<Artist> {
        try await artists(limit: 200, offset: 0)
    }

    func albums(artistID: Int? = nil, sort: AlbumSort = .added) async throws -> Page<Album> {
        try await albums(artistID: artistID, sort: sort, limit: 200, offset: 0)
    }

    func tracks(albumID: Int? = nil, artistID: Int? = nil, query: String? = nil) async throws -> Page<Track> {
        try await tracks(albumID: albumID, artistID: artistID, query: query, limit: 200, offset: 0)
    }

    func favorites() async throws -> Page<Track> {
        try await favorites(limit: 200, offset: 0)
    }

    func playlists() async throws -> Page<Playlist> {
        try await playlists(limit: 200, offset: 0)
    }

    func requests(status: RequestStatus? = nil) async throws -> Page<MusicRequest> {
        try await requests(status: status, limit: 100, offset: 0)
    }

    /// The contract's default limit, against the server's default provider.
    /// Deliberately a different signature from the protocol requirement: a
    /// convenience that only adds default arguments would *be* the requirement
    /// and call itself.
    func search(query: String, scope: SearchScope = .all) async throws -> [SearchResult] {
        try await search(query: query, scope: scope, limit: 25, source: nil)
    }
}
