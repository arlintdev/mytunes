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
    /// How this server can be signed in to. Unauthenticated: it is read by
    /// the sign-in screen, before there is anyone to authenticate as.
    func authMethods() async throws -> AuthMethods
    /// Completes an OIDC sign-in: trades the one-time code the server sent
    /// back, with the PKCE verifier only this process has, for a session.
    func exchangeOIDC(code: String, verifier: String) async throws -> User
    /// A fingerprint per area, for noticing changes made elsewhere (§17).
    func syncState() async throws -> SyncState
    func logout() async
    /// `DELETE /me`: deletes the signed-in account and everything it owns on
    /// the server, then forgets the credentials here. Children and the only
    /// admin are refused (403, 409) with a sentence that says why.
    func deleteAccount() async throws
    func currentUser() async -> User?
    func restoreSession() async throws -> User?
    func health() async throws -> Health

    // MARK: Provider discovery
    /// `GET /providers`. Everything the app is allowed to know about providers.
    /// Read after login and on resume; see docs/PLUGINS.md.
    func providers() async throws -> [ProviderInfo]
    /// Whether this account may ask for music videos, as of the last
    /// `providers()` (docs/API.md §18).
    func canRequestVideos() async -> Bool

    // MARK: Music videos (§18)
    /// Find this song's music video. Returns where it has got to.
    func requestVideo(trackID: Int) async throws -> TrackVideo?
    /// Find the video of every song on an album. Returns how many searches started.
    func requestAlbumVideos(albumID: Int) async throws -> Int
    /// Remove a song's video and keep the song.
    func removeVideo(trackID: Int) async throws
    /// Playable URL for the track's video, with `?token=` appended.
    func videoURL(for track: Track) async throws -> URL

    // MARK: Search & requests
    /// `source` is a `name` from `providers()`, passed back verbatim. `nil`
    /// lets the server use its default provider.
    func search(query: String, scope: SearchScope, limit: Int, source: String?) async throws -> [SearchResult]
    func createRequest(ref: String, note: String?) async throws -> MusicRequest
    /// Requests `ref` as a replacement for a track already in the library.
    ///
    /// The original is deleted only once the replacement is really there; see
    /// docs/API.md §13.3. Until then the user has what they had.
    func createReplacementRequest(ref: String, replacing trackID: Int) async throws -> MusicRequest
    func requests(status: RequestStatus?, limit: Int, offset: Int) async throws -> Page<MusicRequest>
    func cancelRequest(id: Int) async throws

    // MARK: Home, mixes and recommendations (§19)
    /// `GET /home`: everything the Home screen shows, in one request.
    func home() async throws -> Home
    /// `GET /mixes/{id}`: a mix and its songs, in play order. Also how radio
    /// is started — see `Mix.artistRadioID` and `Mix.trackRadioID`.
    func mix(id: String) async throws -> MixDetail
    /// Albums worth coming back to, best first, with a reason for each.
    func rediscover(limit: Int, offset: Int) async throws -> Listing<RecAlbum>
    /// Music not in the library by artists you play, ready to add to Wanted.
    func suggestions(limit: Int, offset: Int) async throws -> SuggestionsPage
    /// "Fans also like", for an artist page.
    func relatedArtists(artistID: Int, limit: Int) async throws -> Listing<Artist>

    // MARK: Radio, skips and picks (§22)
    /// `POST /radio`: starts a station on a song or an artist.
    func startRadio(_ seed: RadioSeed) async throws -> RadioPage
    /// `POST /radio/{id}/next`: songs to bring the queue back to ten ahead.
    /// `ahead` is how many are queued after the one playing. 404 once the
    /// station is gone.
    func radioNext(stationID: String, ahead: Int) async throws -> RadioPage
    /// `DELETE /radio/{id}`. Fire and forget.
    func stopRadio(stationID: String) async
    /// `POST /signals`: a skip or a pick. Fire and forget, like history.
    func sendSignal(_ signal: ListeningSignal) async

    // MARK: Finding new music (§20)
    /// `GET /catalogs`: the catalogs that are on. Empty means none of §20 is
    /// shown — no Artists in Search, no Discography button.
    func catalogs() async throws -> CatalogList
    /// `GET /catalog/search`: artists, best match first.
    func catalogSearch(query: String, limit: Int) async throws -> [CatalogArtist]
    /// `GET /catalog/artist?ref=`: an artist's page.
    func catalogArtist(ref: String) async throws -> CatalogArtistPage
    /// `GET /catalog/album?ref=`: an album's page.
    func catalogAlbum(ref: String) async throws -> CatalogAlbumPage
    /// `GET /catalog/lookup?artist=`: the catalog artist with exactly this
    /// name, for a library artist's Discography button. 404 when none.
    func catalogLookup(artist name: String) async throws -> CatalogArtist
    /// `POST /catalog/want`: a song, or an album or artist by ref. Can take
    /// up to about 30 seconds.
    func catalogWant(_ request: CatalogWantRequest) async throws -> CatalogWantResult

    // MARK: Music like what you play (§21)
    /// `GET /discover/mixes/{id}`: a mix of kind `similar` and its songs. The
    /// only way such a mix is opened — `mix(id:)` has no such mix.
    func discoverMix(id: String) async throws -> DiscoverMixDetail

    // MARK: Library
    func artists(limit: Int, offset: Int) async throws -> Page<Artist>
    func artist(id: Int) async throws -> ArtistDetail
    func albums(artistID: Int?, sort: AlbumSort, limit: Int, offset: Int) async throws -> Page<Album>
    func album(id: Int) async throws -> AlbumDetail
    func tracks(albumID: Int?, artistID: Int?, query: String?, limit: Int, offset: Int) async throws -> Page<Track>
    func favorites(limit: Int, offset: Int) async throws -> Page<Track>
    func setFavorite(trackID: Int, favorite: Bool) async throws

    /// Other copies of a track, from a provider that can search.
    ///
    /// Takes the track, not a query: the server decides what an alternative
    /// is, so the client never grows an opinion about it per provider.
    func alternatives(trackID: Int, limit: Int, source: String?) async throws -> Alternatives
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

    // MARK: Playback handoff (§12)

    /// Reports this device's state and learns whether it still owns playback.
    func reportPlayback(_ report: PlaybackReport) async throws -> PlaybackState
    /// Lists the user's devices and where each one is.
    func playbackDevices() async throws -> [PlaybackDevice]
    /// Takes playback for this device, at the active device's position.
    func takePlayback() async throws -> PlaybackTransfer
    /// Sends playback to another device, from this track and position.
    func sendPlayback(to deviceID: String, trackID: Int, positionMS: Int) async throws -> PlaybackTransfer
    /// Forgets a device.
    func forgetDevice(_ deviceID: String) async throws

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
    // A client that has never heard of music videos — the tests' stubs —
    // offers none, which is what an older server looks like too.
    func canRequestVideos() async -> Bool { false }
    func requestVideo(trackID: Int) async throws -> TrackVideo? { throw APIError.unsupportedInMockMode("Music videos") }
    func requestAlbumVideos(albumID: Int) async throws -> Int { throw APIError.unsupportedInMockMode("Music videos") }
    func removeVideo(trackID: Int) async throws { throw APIError.unsupportedInMockMode("Music videos") }
    func videoURL(for track: Track) async throws -> URL { throw APIError.unsupportedInMockMode("Music videos") }

    func setSessionExpiredHandler(_ handler: (@Sendable () -> Void)?) async {}
    func adoptUnlocked(_ credentials: StoredCredentials) async {}
    @discardableResult
    func setBiometricProtection(_ enabled: Bool) async -> Bool { false }
}

// MARK: - Family accounts (§14), admin only

/// Account management and sharing. Every call is admin-only on the server; a
/// non-admin gets 403, and the app does not offer these to one.
protocol FamilyAdminAPI: Sendable {
    func accounts() async throws -> [Account]
    func createAccount(_ draft: AccountDraft) async throws -> User
    func updateAccount(id: Int, _ change: AccountChange) async throws -> User
    func deleteAccount(id: Int) async throws
    func unlinkIdentity(accountID: Int, provider: String) async throws
    func shares(accountID: Int) async throws -> [AccountShare]
    func share(_ kind: ShareKind, id: Int, with accountID: Int) async throws
    func unshare(_ kind: ShareKind, id: Int, from accountID: Int) async throws
    /// Which accounts something is shared with, for a share sheet's checks.
    func sharedWith(_ kind: ShareKind, id: Int) async throws -> Set<Int>
}

/// A new account, as the admin fills it in.
struct AccountDraft: Encodable, Sendable {
    var username: String
    var displayName: String
    var role: Role
    /// Optional when `email` is set and the server has an OIDC provider: the
    /// person then signs in through it and never has a password.
    var password: String?
    var email: String?

    enum CodingKeys: String, CodingKey {
        case username, role, password, email
        case displayName = "display_name"
    }
}

/// A partial change to an account. Nil fields are left alone.
struct AccountChange: Encodable, Sendable {
    var displayName: String?
    var role: Role?
    var email: String?
    /// Resets the password, which signs the account out everywhere.
    var password: String?

    enum CodingKeys: String, CodingKey {
        case role, email, password
        case displayName = "display_name"
    }
}

// MARK: - Catalogs (§20.8), admin only

/// Turning catalogs on and off. Separate from `MyTunesAPI` for the same
/// reason as `FamilyAdminAPI`: admin only, and test stubs need not implement it.
protocol CatalogAdminAPI: Sendable {
    /// Every catalog the server has, the enabled ones first, in order.
    func adminCatalogs() async throws -> [AdminCatalog]
    /// Replaces the enabled list (order matters) and returns the new state.
    func setEnabledCatalogs(_ names: [String]) async throws -> [AdminCatalog]
}

// MARK: - Connected agents (§16.3)

/// The agents this account has connected over MCP, and disconnecting them.
/// Separate from `MyTunesAPI` for the same reason as `FamilyAdminAPI`: it is
/// its own capability, and test stubs need not implement it.
protocol ConnectedAgentsAPI: Sendable {
    func connectedAgents() async throws -> [ConnectedAgent]
    func disconnectAgent(id: Int) async throws
}

// MARK: - Sign-in method defaults

extension MyTunesAPI {
    /// A client that cannot ask — or a server from before OIDC — signs in by
    /// password only, which is exactly what such a server supports.
    func authMethods() async throws -> AuthMethods { AuthMethods() }

    /// A client that cannot ask never sees a change, which is what every
    /// client did before §17: lists update when reopened or refreshed.
    func syncState() async throws -> SyncState {
        throw APIError.server(status: 404, code: .notFound, message: "No change feed.")
    }

    func exchangeOIDC(code: String, verifier: String) async throws -> User {
        throw APIError.server(
            status: 404, code: .notFound,
            message: "This server does not support signing in with another account."
        )
    }
}

// MARK: - Handoff and alternatives defaults

/// These are additive server capabilities, so the protocol answers for a client
/// that does not implement them — a stub in a test, or a myTunes older than the
/// endpoints.
///
/// The answers are chosen to leave a *working player* rather than to signal
/// absence, which is the same rule providers follow: this device owns playback
/// and there is nowhere else to send it, so the handoff UI renders nothing and
/// playback is untouched. A server that has never heard of §12 is
/// indistinguishable, from the app's point of view, from a household with one
/// device — which is exactly what it is.
extension MyTunesAPI {
    func reportPlayback(_ report: PlaybackReport) async throws -> PlaybackState {
        PlaybackState(isActive: true, devices: [], activeDevice: nil, resume: nil)
    }

    func playbackDevices() async throws -> [PlaybackDevice] { [] }

    func takePlayback() async throws -> PlaybackTransfer {
        PlaybackTransfer(isActive: true, track: nil, positionMS: 0)
    }

    func sendPlayback(to deviceID: String, trackID: Int, positionMS: Int) async throws -> PlaybackTransfer {
        // There is no device to send to, so this cannot be reached from a UI
        // built on `playbackDevices()`. Throwing rather than lying keeps that
        // true if it ever is.
        throw APIError.server(
            status: 404, code: .notFound,
            message: "This server does not support moving playback between devices."
        )
    }

    func forgetDevice(_ deviceID: String) async throws {}

    /// Alternatives need a provider that can search, and the UI is already
    /// gated on one. An empty result is the honest answer for a client that
    /// cannot ask.
    func alternatives(trackID: Int, limit: Int, source: String?) async throws -> Alternatives {
        throw APIError.server(
            status: 404, code: .notFound,
            message: "This server cannot search for other copies."
        )
    }

    /// Without replacement support this is an ordinary request: the user gets
    /// the new copy and keeps the old one, which is the documented way for
    /// replacement to degrade (§13.3).
    func createReplacementRequest(ref: String, replacing trackID: Int) async throws -> MusicRequest {
        try await createRequest(ref: ref, note: nil)
    }
}

// MARK: - Home defaults

/// A server from before §19 has none of these endpoints, and neither do the
/// tests' stubs. Each answers 404, exactly as such a server would, so the one
/// place that copes with it — `HomeViewModel` — is exercised by the same path
/// either way.
extension MyTunesAPI {
    func home() async throws -> Home { throw Self.noHome }
    func mix(id: String) async throws -> MixDetail { throw Self.noHome }
    func rediscover(limit: Int, offset: Int) async throws -> Listing<RecAlbum> { throw Self.noHome }
    func suggestions(limit: Int, offset: Int) async throws -> SuggestionsPage { throw Self.noHome }
    func relatedArtists(artistID: Int, limit: Int) async throws -> Listing<Artist> { throw Self.noHome }

    private static var noHome: APIError {
        .server(status: 404, code: .notFound, message: "This server has no home page or mixes.")
    }
}

// MARK: - Radio defaults

/// A server from before §22 has no stations, and neither do the tests' stubs.
/// Starting one answers as such a server would — a bare 404 with no error
/// envelope, which is how `AppModel` knows to fall back to a §19 radio mix —
/// and skips and picks go nowhere, as history does when it cannot be sent.
extension MyTunesAPI {
    func startRadio(_ seed: RadioSeed) async throws -> RadioPage { throw APIError.unexpectedStatus(404) }
    func radioNext(stationID: String, ahead: Int) async throws -> RadioPage { throw APIError.unexpectedStatus(404) }
    func stopRadio(stationID: String) async {}
    func sendSignal(_ signal: ListeningSignal) async {}
}

// MARK: - Catalog defaults

/// A server from before §20 has no catalogs, and neither do the tests' stubs:
/// an empty list, which hides everything §20 adds.
extension MyTunesAPI {
    func catalogs() async throws -> CatalogList { .none }
    func catalogSearch(query: String, limit: Int) async throws -> [CatalogArtist] { [] }
    func catalogArtist(ref: String) async throws -> CatalogArtistPage { throw Self.noCatalogs }
    func catalogAlbum(ref: String) async throws -> CatalogAlbumPage { throw Self.noCatalogs }
    func catalogLookup(artist name: String) async throws -> CatalogArtist { throw Self.noCatalogs }
    func catalogWant(_ request: CatalogWantRequest) async throws -> CatalogWantResult { throw Self.noCatalogs }
    func discoverMix(id: String) async throws -> DiscoverMixDetail { throw Self.noCatalogs }

    private static var noCatalogs: APIError {
        .server(status: 404, code: .notFound, message: "This server has no catalogs turned on.")
    }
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
