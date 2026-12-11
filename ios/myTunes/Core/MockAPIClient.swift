//
//  MockAPIClient.swift
//  myTunes
//
//  A full in-memory implementation of `MyTunesAPI` with believable sample data.
//  Two jobs:
//    1. SwiftUI previews work with no server.
//    2. The whole app can be built, launched and driven before the backend
//       exists — including real playback, via DemoAudioFactory.
//
//  Selected with the `-UseMockAPI YES` launch argument, the `MYTUNES_MOCK=1`
//  environment variable, the `MOCK_API` compile flag, or "Explore demo mode" on
//  the login screen. See README.md.
//

import Foundation

actor MockAPIClient: MyTunesAPI, FamilyAdminAPI, ConnectedAgentsAPI, CatalogAdminAPI {

    // MARK: Stored state

    private var user: User?
    private var artistsByID: [Int: Artist] = [:]
    private var albumsByID: [Int: Album] = [:]
    private var tracksByID: [Int: Track] = [:]
    private var trackIDsByAlbum: [Int: [Int]] = [:]
    private var playlistsByID: [Int: Playlist] = [:]
    private var playlistTrackIDs: [Int: [Int]] = [:]
    private var requestsByID: [Int: MusicRequest] = [:]

    // Demo household, so the Family screen has something to show. Nothing
    // here is enforced — demo mode has no server to enforce anything — it is
    // only what the screens are exercised against.
    private var demoAccounts: [Account] = [
        Account(id: 1, username: "demo", displayName: "Demo", role: .admin),
        Account(id: 2, username: "sam", displayName: "Sam", role: .member),
        Account(id: 3, username: "kiddo", displayName: "Kiddo", role: .child, shares: 1),
    ]
    private var demoShares: [Int: [AccountShare]] = [:]
    private var nextAccountID = 4
    private var catalogue: [SearchResult] = []
    private var covers: [String: DemoArtworkFactory.Cover] = [:]
    private var nextRequestID = 100
    private var nextPlaylistID = 10
    /// What has been wanted from the demo catalog: a ref, or a song's key,
    /// to the request it made.
    private var catalogWanted: [String: Int] = [:]
    /// Settings › Find New Music. Invented names, like the providers'.
    private var demoCatalogs: [AdminCatalog] = [
        AdminCatalog(
            name: "demo", displayName: "Demo Catalogue",
            description: "Invented artists and albums for demo mode. Nothing leaves this device.",
            enabled: true
        ),
        AdminCatalog(
            name: "demo-extra", displayName: "Second Catalogue",
            description: "Fills in photos and popular songs the first one lacks.",
            enabled: false
        ),
        AdminCatalog(
            name: "demo-keyed", displayName: "Keyed Catalogue",
            description: "Bios and similar artists.",
            enabled: false,
            setup: "Set an API key on the server to turn this on."
        ),
    ]

    /// `true` once `login` has been called; demo mode still exercises the real
    /// sign-in flow so the login screen is testable.
    private var signedIn = false

    init(autoSignIn: Bool = false) {
        let seed = Self.makeSampleLibrary()
        artistsByID = seed.artists
        albumsByID = seed.albums
        tracksByID = seed.tracks
        trackIDsByAlbum = seed.trackIDsByAlbum
        playlistsByID = seed.playlists
        playlistTrackIDs = seed.playlistTrackIDs
        requestsByID = seed.requests
        catalogue = seed.catalogue
        covers = seed.covers
        if autoSignIn {
            signedIn = true
            user = Self.demoUser
        }
    }

    /// The sample library, built without touching actor state so `init` can
    /// stay synchronous.
    private struct SampleLibrary {
        var artists: [Int: Artist] = [:]
        var albums: [Int: Album] = [:]
        var tracks: [Int: Track] = [:]
        var trackIDsByAlbum: [Int: [Int]] = [:]
        var playlists: [Int: Playlist] = [:]
        var playlistTrackIDs: [Int: [Int]] = [:]
        var requests: [Int: MusicRequest] = [:]
        var catalogue: [SearchResult] = []
        /// Generated cover art, by the art path the library hands out.
        var covers: [String: DemoArtworkFactory.Cover] = [:]
    }

    private static let demoUser = User(id: 1, username: "demo", displayName: "Demo", isAdmin: true)

    // MARK: - Auth

    func login(username: String, password: String) async throws -> User {
        try await Task.sleep(for: .milliseconds(400))
        guard !username.isEmpty else {
            throw APIError.server(status: 401, code: .unauthorized, message: "Incorrect username or password.")
        }
        signedIn = true
        user = User(
            id: 1,
            username: username,
            displayName: username.capitalized,
            isAdmin: true
        )
        return user!
    }

    func logout() async {
        signedIn = false
        user = nil
    }

    func deleteAccount() async throws {
        throw APIError.unsupportedInMockMode("Deleting your account")
    }

    func currentUser() async -> User? { signedIn ? user : nil }

    func restoreSession() async throws -> User? { signedIn ? user : nil }

    func health() async throws -> Health {
        Health(
            status: "ok",
            version: "0.1.0-demo",
            library: LibraryStats(
                artists: artistsByID.count,
                albums: albumsByID.count,
                tracks: tracksByID.count,
                lastScan: Date().addingTimeInterval(-3_600)
            ),
            providers: Self.demoProviders.map {
                ProviderHealth(name: $0.name, healthy: $0.healthy)
            }
        )
    }

    // MARK: - Provider discovery

    /// Two invented sources, so demo mode exercises the real paths: a source
    /// selector (because there is more than one that can search) and a source
    /// that is unavailable without the library noticing.
    ///
    /// The names are deliberately not any real provider's. The app has no idea
    /// what a provider is called and must not learn one from its own fixtures.
    static let demoProviders: [ProviderInfo] = [
        ProviderInfo(
            name: "demo",
            displayName: "Demo Catalogue",
            healthy: true,
            capabilities: ProviderCapabilities(
                search: true,
                kinds: ["album", "artist"],
                request: true,
                cancel: true,
                progress: true
            )
        ),
        ProviderInfo(
            name: "demo-offline",
            displayName: "Second Source",
            healthy: false,
            capabilities: ProviderCapabilities(
                search: true,
                kinds: ["album"],
                request: true,
                cancel: true,
                progress: false
            )
        ),
    ]

    func providers() async throws -> [ProviderInfo] {
        try await Task.sleep(for: .milliseconds(120))
        return Self.demoProviders
    }

    // MARK: - Search & requests

    /// `source` is accepted and ignored: there is one sample catalogue behind
    /// both demo sources, and the unhealthy one is never searched because the
    /// app does not search a source it has been told is unavailable.
    func search(query: String, scope: SearchScope, limit: Int, source: String?) async throws -> [SearchResult] {
        try await Task.sleep(for: .milliseconds(350))
        let needle = query.folding(options: .diacriticInsensitive, locale: .current).lowercased()
        guard !needle.isEmpty else { return [] }

        let libraryTitles = Set(albumsByID.values.map { "\($0.artist)|\($0.title)".lowercased() })

        return catalogue
            .filter { result in
                scope == .all || result.type == scope.rawValue
            }
            .filter { result in
                result.title.lowercased().contains(needle)
                    || (result.artist ?? "").lowercased().contains(needle)
            }
            .prefix(limit)
            .map { result in
                var result = result
                let key = "\(result.artist ?? "")|\(result.title)".lowercased()
                if libraryTitles.contains(key) {
                    result.inLibrary = true
                    result.albumID = albumsByID.values.first {
                        $0.title.lowercased() == result.title.lowercased()
                    }?.id
                }
                if let open = requestsByID.values.first(where: { $0.ref == result.ref && $0.status.isOpen }) {
                    result.requested = true
                    result.requestID = open.id
                }
                return result
            }
    }

    func createRequest(ref: String, note: String?) async throws -> MusicRequest {
        try await Task.sleep(for: .milliseconds(300))
        if let existing = requestsByID.values.first(where: { $0.ref == ref && $0.status.isOpen }) {
            throw APIError.server(
                status: 409, code: .conflict,
                message: "\(existing.title) is already in your Wanted list."
            )
        }
        let source = catalogue.first { $0.ref == ref }
        nextRequestID += 1
        let request = MusicRequest(
            id: nextRequestID,
            ref: ref,
            artist: source?.artist,
            title: source?.title ?? "Unknown release",
            year: source?.year,
            artURL: source?.artURL,
            status: .pending,
            statusDetail: "Queued",
            createdAt: .now,
            updatedAt: .now
        )
        requestsByID[request.id] = request
        return request
    }

    func createReplacementRequest(ref: String, replacing trackID: Int) async throws -> MusicRequest {
        // Demo mode never actually swaps anything: the swap happens on the
        // server when real audio lands, and there is no server here. The
        // request appears and progresses like any other, which is what the UI
        // needs to be exercised against.
        var request = try await createRequest(ref: ref, note: nil)
        request.replacesTrackID = trackID
        requestsByID[request.id] = request
        return request
    }

    func alternatives(trackID: Int, limit: Int, source: String?) async throws -> Alternatives {
        try await Task.sleep(for: .milliseconds(400))
        guard let track = tracksByID[trackID] else {
            throw APIError.server(status: 404, code: .notFound, message: "No such track.")
        }
        let query = [track.title, track.artist].filter { !$0.isEmpty }.joined(separator: " ")
        // Anything in the demo catalogue that shares a word with the title, so
        // the sheet has plausible rows rather than the whole catalogue.
        let words = Set(track.title.lowercased().split(separator: " ").map(String.init))
        let hits = catalogue.filter { item in
            let itemWords = Set(item.title.lowercased().split(separator: " ").map(String.init))
            return !words.isDisjoint(with: itemWords)
        }
        return Alternatives(
            track: track,
            query: query,
            provider: "demo",
            results: Array(hits.prefix(limit))
        )
    }

    // MARK: Playback handoff

    func reportPlayback(_ report: PlaybackReport) async throws -> PlaybackState {
        // One device, always active. Demo mode has nothing to hand off to, and
        // inventing a second device would put a "listening elsewhere" banner
        // on a screen where tapping it could not work.
        let me = PlaybackDevice(
            deviceID: report.deviceID,
            name: report.deviceName,
            kind: report.deviceKind,
            trackID: report.trackID,
            positionMS: report.positionMS,
            isPlaying: report.isPlaying,
            source: report.source,
            isActive: true,
            isThisDevice: true,
            lastSeen: .now
        )
        return PlaybackState(isActive: true, devices: [me], activeDevice: nil, resume: nil)
    }

    func playbackDevices() async throws -> [PlaybackDevice] {
        [PlaybackDevice(
            deviceID: DeviceIdentity.id, name: DeviceIdentity.name,
            kind: DeviceIdentity.kind, isActive: true, isThisDevice: true, lastSeen: .now
        )]
    }

    func takePlayback() async throws -> PlaybackTransfer {
        PlaybackTransfer(isActive: true, track: nil, positionMS: 0)
    }

    func sendPlayback(to deviceID: String, trackID: Int, positionMS: Int) async throws -> PlaybackTransfer {
        throw APIError.server(
            status: 404, code: .notFound,
            message: "There is only one device in demo mode."
        )
    }

    func forgetDevice(_ deviceID: String) async throws {}

    // MARK: Connected agents (demo)

    private var demoAgents: [ConnectedAgent] = [
        ConnectedAgent(id: 1, name: "Claude", createdAt: .now.addingTimeInterval(-86_400 * 3),
                       lastUsedAt: .now.addingTimeInterval(-3_600)),
    ]

    func connectedAgents() async throws -> [ConnectedAgent] { demoAgents }

    func disconnectAgent(id: Int) async throws {
        demoAgents.removeAll { $0.id == id }
    }

    // MARK: Family accounts (demo)

    func accounts() async throws -> [Account] {
        try await Task.sleep(for: .milliseconds(200))
        return demoAccounts.map { account in
            var a = account
            a.shares = demoShares[a.id]?.count ?? a.shares
            return a
        }
    }

    func createAccount(_ draft: AccountDraft) async throws -> User {
        try await Task.sleep(for: .milliseconds(300))
        if demoAccounts.contains(where: { $0.username.lowercased() == draft.username.lowercased() }) {
            throw APIError.server(status: 409, code: .conflict, message: "username \"\(draft.username)\" is taken")
        }
        let id = nextAccountID
        nextAccountID += 1
        let name = draft.displayName.isEmpty ? draft.username : draft.displayName
        demoAccounts.append(Account(
            id: id, username: draft.username, displayName: name, role: draft.role,
            email: draft.email, hasPassword: draft.password != nil
        ))
        return User(id: id, username: draft.username, displayName: name,
                    isAdmin: draft.role == .admin, role: draft.role, email: draft.email)
    }

    func updateAccount(id: Int, _ change: AccountChange) async throws -> User {
        guard let i = demoAccounts.firstIndex(where: { $0.id == id }) else {
            throw APIError.server(status: 404, code: .notFound, message: "No such account.")
        }
        if let n = change.displayName { demoAccounts[i].displayName = n }
        if let r = change.role { demoAccounts[i].role = r }
        if let e = change.email { demoAccounts[i].email = e }
        let a = demoAccounts[i]
        return User(id: a.id, username: a.username, displayName: a.displayName,
                    isAdmin: a.role == .admin, role: a.role, email: a.email)
    }

    func deleteAccount(id: Int) async throws {
        demoAccounts.removeAll { $0.id == id }
        demoShares[id] = nil
    }

    func unlinkIdentity(accountID: Int, provider: String) async throws {
        guard let i = demoAccounts.firstIndex(where: { $0.id == accountID }) else { return }
        demoAccounts[i].identities.removeAll { $0 == provider }
    }

    func shares(accountID: Int) async throws -> [AccountShare] {
        demoShares[accountID] ?? []
    }

    func share(_ kind: ShareKind, id: Int, with accountID: Int) async throws {
        var list = demoShares[accountID] ?? []
        guard !list.contains(where: { $0.kind == kind && $0.targetID == id }) else { return }
        let title: String
        switch kind {
        case .album: title = albumsByID[id]?.title ?? "Album \(id)"
        case .track: title = tracksByID[id]?.title ?? "Song \(id)"
        case .playlist: title = "Playlist \(id)"
        }
        list.insert(AccountShare(kind: kind, targetID: id, title: title), at: 0)
        demoShares[accountID] = list
    }

    func unshare(_ kind: ShareKind, id: Int, from accountID: Int) async throws {
        demoShares[accountID]?.removeAll { $0.kind == kind && $0.targetID == id }
    }

    func sharedWith(_ kind: ShareKind, id: Int) async throws -> Set<Int> {
        Set(demoShares.compactMap { accountID, list in
            list.contains { $0.kind == kind && $0.targetID == id } ? accountID : nil
        })
    }

    func requests(status: RequestStatus?, limit: Int, offset: Int) async throws -> Page<MusicRequest> {
        advanceSimulatedRequests()
        let all = requestsByID.values
            .filter { status == nil || $0.status == status }
            .sorted { $0.createdAt > $1.createdAt }
        let window = Array(all.dropFirst(offset).prefix(limit))
        return Page(items: window, total: all.count)
    }

    func cancelRequest(id: Int) async throws {
        try await Task.sleep(for: .milliseconds(200))
        guard var request = requestsByID[id] else {
            throw APIError.server(status: 404, code: .notFound, message: "request \(id) does not exist")
        }
        request.status = .cancelled
        request.progress = nil
        request.statusDetail = "Cancelled by you"
        request.updatedAt = .now
        requestsByID[id] = request
    }

    /// Nudges open requests along so the Requests screen visibly does something
    /// without a backend. `pending → searching → downloading → importing →
    /// available`, paced off how long the app has been running.
    private func advanceSimulatedRequests() {
        for (id, var request) in requestsByID where request.status.isOpen {
            // Only requests created during this run are simulated; the seeded
            // spread above stays put so every status stays visible.
            guard request.id > 100 else { continue }
            let age = Date().timeIntervalSince(request.createdAt)
            switch age {
            case ..<6:
                request.status = .searching
                request.progress = nil
                request.statusDetail = "Looking for a release"
            case ..<30:
                request.status = .downloading
                let fraction = min(0.99, (age - 6) / 24)
                request.progress = fraction
                let total = 10
                request.statusDetail = "\(Int(fraction * Double(total))) of \(total) tracks"
            case ..<36:
                request.status = .importing
                request.progress = nil
                request.statusDetail = "Tagging and moving into the library"
            default:
                request.status = .available
                request.progress = nil
                request.statusDetail = nil
                request.albumID = albumsByID.keys.sorted().first
            }
            request.updatedAt = .now
            requestsByID[id] = request
        }
    }

    // MARK: - Library

    func artists(limit: Int, offset: Int) async throws -> Page<Artist> {
        let all = artistsByID.values.sorted { $0.name.localizedCaseInsensitiveCompare($1.name) == .orderedAscending }
        return Page(items: Array(all.dropFirst(offset).prefix(limit)), total: all.count)
    }

    func artist(id: Int) async throws -> ArtistDetail {
        guard let artist = artistsByID[id] else {
            throw APIError.server(status: 404, code: .notFound, message: "artist \(id) does not exist")
        }
        let albums = albumsByID.values
            .filter { $0.artistID == id }
            .sorted { ($0.year ?? 0) > ($1.year ?? 0) }
        return ArtistDetail(artist: artist, albums: albums)
    }

    func albums(artistID: Int?, sort: AlbumSort, limit: Int, offset: Int) async throws -> Page<Album> {
        var all = albumsByID.values.filter { artistID == nil || $0.artistID == artistID }
        switch sort {
        case .added:
            all.sort { ($0.addedAt ?? .distantPast) > ($1.addedAt ?? .distantPast) }
        case .title:
            all.sort { $0.title.localizedCaseInsensitiveCompare($1.title) == .orderedAscending }
        case .year:
            all.sort { ($0.year ?? 0) > ($1.year ?? 0) }
        case .artist:
            all.sort { $0.artist.localizedCaseInsensitiveCompare($1.artist) == .orderedAscending }
        }
        return Page(items: Array(all.dropFirst(offset).prefix(limit)), total: all.count)
    }

    func album(id: Int) async throws -> AlbumDetail {
        guard let album = albumsByID[id] else {
            throw APIError.server(status: 404, code: .notFound, message: "album \(id) does not exist")
        }
        let tracks = (trackIDsByAlbum[id] ?? []).compactMap { tracksByID[$0] }
        return AlbumDetail(album: album, tracks: tracks)
    }

    func tracks(
        albumID: Int?, artistID: Int?, query: String?, limit: Int, offset: Int
    ) async throws -> Page<Track> {
        var all: [Track]
        if let albumID {
            all = (trackIDsByAlbum[albumID] ?? []).compactMap { tracksByID[$0] }
        } else {
            all = tracksByID.values.sorted {
                ($0.album, $0.disc, $0.number) < ($1.album, $1.disc, $1.number)
            }
        }
        if let artistID, let name = artistsByID[artistID]?.name {
            all = all.filter { $0.artist == name }
        }
        if let query, !query.isEmpty {
            let needle = query.lowercased()
            all = all.filter {
                $0.title.lowercased().contains(needle)
                    || $0.artist.lowercased().contains(needle)
                    || $0.album.lowercased().contains(needle)
            }
        }
        return Page(items: Array(all.dropFirst(offset).prefix(limit)), total: all.count)
    }

    func favorites(limit: Int, offset: Int) async throws -> Page<Track> {
        let all = tracksByID.values.filter(\.favorite).sorted { $0.title < $1.title }
        return Page(items: Array(all.dropFirst(offset).prefix(limit)), total: all.count)
    }

    func setFavorite(trackID: Int, favorite: Bool) async throws {
        guard var track = tracksByID[trackID] else {
            throw APIError.server(status: 404, code: .notFound, message: "track \(trackID) does not exist")
        }
        track.favorite = favorite
        tracksByID[trackID] = track
    }

    /// The same cascade the server performs, so demo mode and the previews
    /// show what a real delete looks like rather than a row that reappears:
    /// the track, then the album when it has no tracks left, then the artist
    /// when they have no albums left, and every playlist entry.
    func deleteTrack(id: Int) async throws {
        guard let track = tracksByID[id] else {
            throw APIError.server(status: 404, code: .notFound, message: "track \(id) does not exist")
        }
        tracksByID[id] = nil
        trackIDsByAlbum[track.albumID]?.removeAll { $0 == id }
        for playlistID in playlistTrackIDs.keys {
            playlistTrackIDs[playlistID]?.removeAll { $0 == id }
            refreshPlaylistTotals(playlistID)
        }
        pruneEmpty(albumID: track.albumID)
    }

    func deleteAlbum(id: Int) async throws {
        guard albumsByID[id] != nil else {
            throw APIError.server(status: 404, code: .notFound, message: "album \(id) does not exist")
        }
        for trackID in trackIDsByAlbum[id] ?? [] {
            tracksByID[trackID] = nil
            for playlistID in playlistTrackIDs.keys {
                playlistTrackIDs[playlistID]?.removeAll { $0 == trackID }
                refreshPlaylistTotals(playlistID)
            }
        }
        trackIDsByAlbum[id] = []
        pruneEmpty(albumID: id)
    }

    /// Drops an album with no tracks and then its artist with no albums. The
    /// server does this so the library cannot grow entries nothing can clear;
    /// the mock does it so the two behave the same.
    private func pruneEmpty(albumID: Int) {
        guard let album = albumsByID[albumID] else { return }
        guard (trackIDsByAlbum[albumID] ?? []).isEmpty else {
            refreshAlbumTotals(albumID)
            return
        }
        albumsByID[albumID] = nil
        trackIDsByAlbum[albumID] = nil

        let artistID = album.artistID
        if !albumsByID.values.contains(where: { $0.artistID == artistID }) {
            artistsByID[artistID] = nil
        } else {
            refreshArtistTotals(artistID)
        }
    }

    private func refreshAlbumTotals(_ id: Int) {
        guard var album = albumsByID[id] else { return }
        let ids = trackIDsByAlbum[id] ?? []
        album.trackCount = ids.count
        album.durationS = ids.compactMap { tracksByID[$0]?.durationS }.reduce(0, +)
        albumsByID[id] = album
        refreshArtistTotals(album.artistID)
    }

    private func refreshArtistTotals(_ id: Int) {
        guard var artist = artistsByID[id] else { return }
        let albums = albumsByID.values.filter { $0.artistID == id }
        artist.albumCount = albums.count
        artist.trackCount = albums.map(\.trackCount).reduce(0, +)
        artistsByID[id] = artist
    }

    // MARK: - Playlists

    func playlists(limit: Int, offset: Int) async throws -> Page<Playlist> {
        let all = playlistsByID.values.sorted { $0.name < $1.name }
        return Page(items: Array(all.dropFirst(offset).prefix(limit)), total: all.count)
    }

    func playlist(id: Int) async throws -> PlaylistDetail {
        guard let playlist = playlistsByID[id] else {
            throw APIError.server(status: 404, code: .notFound, message: "playlist \(id) does not exist")
        }
        let tracks = (playlistTrackIDs[id] ?? []).compactMap { tracksByID[$0] }
        return PlaylistDetail(playlist: playlist, tracks: tracks)
    }

    func createPlaylist(name: String) async throws -> Playlist {
        nextPlaylistID += 1
        let playlist = Playlist(id: nextPlaylistID, name: name, createdAt: .now, updatedAt: .now)
        playlistsByID[playlist.id] = playlist
        playlistTrackIDs[playlist.id] = []
        return playlist
    }

    func renamePlaylist(id: Int, name: String) async throws -> Playlist {
        guard var playlist = playlistsByID[id] else {
            throw APIError.server(status: 404, code: .notFound, message: "playlist \(id) does not exist")
        }
        playlist.name = name
        playlist.updatedAt = .now
        playlistsByID[id] = playlist
        return playlist
    }

    func deletePlaylist(id: Int) async throws {
        playlistsByID[id] = nil
        playlistTrackIDs[id] = nil
    }

    func addTracks(playlistID: Int, trackIDs: [Int], position: Int?) async throws {
        var existing = playlistTrackIDs[playlistID] ?? []
        let fresh = trackIDs.filter { !existing.contains($0) }
        if let position, position >= 0, position <= existing.count {
            existing.insert(contentsOf: fresh, at: position)
        } else {
            existing.append(contentsOf: fresh)
        }
        playlistTrackIDs[playlistID] = existing
        refreshPlaylistTotals(playlistID)
    }

    func removeTrack(playlistID: Int, trackID: Int) async throws {
        playlistTrackIDs[playlistID]?.removeAll { $0 == trackID }
        refreshPlaylistTotals(playlistID)
    }

    func reorderPlaylist(id: Int, trackIDs: [Int]) async throws {
        playlistTrackIDs[id] = trackIDs
        refreshPlaylistTotals(id)
    }

    private func refreshPlaylistTotals(_ id: Int) {
        guard var playlist = playlistsByID[id] else { return }
        let ids = playlistTrackIDs[id] ?? []
        playlist.trackCount = ids.count
        playlist.durationS = ids.compactMap { tracksByID[$0]?.durationS }.reduce(0, +)
        playlist.updatedAt = .now
        playlistsByID[id] = playlist
    }

    // MARK: - History

    func recordPlay(trackID: Int, playedAt: Date, msPlayed: Int) async {}

    // MARK: - Home, mixes and recommendations (§19)

    // Demo mode has no play history, so it invents a listener: these albums
    // were played last, in this order, and these artists are the favourites.
    // Fixed rather than random so screenshots and App Review see the same
    // Home every time. Ids are the sample library's, in `makeSampleLibrary`
    // order.
    private static let demoRecentlyPlayed = [3, 1, 7, 4, 8, 10, 2, 5]
    private static let demoTopArtists = [1, 2, 6, 3, 7, 9, 4, 5, 8]

    /// Who goes with whom, as the server would learn it from a household's
    /// listening sessions (§19.7). Invented, like everything else here.
    private static let demoRelated: [Int: [Int]] = [
        1: [3, 6, 9, 8], 2: [4, 7, 6], 3: [1, 6, 5], 4: [2, 7, 1], 5: [3, 9, 7],
        6: [1, 3, 2], 7: [2, 4, 5], 8: [9, 1, 6], 9: [8, 1, 5],
    ]

    private static let demoReasons = [
        "You played this 14 times, last in March",
        "Three of your favourites are on this",
        "You have never played this",
        "Not played since last summer",
    ]

    func home() async throws -> Home {
        try await Task.sleep(for: .milliseconds(250))
        advanceSimulatedRequests()
        let recent = Self.demoRecentlyPlayed.compactMap { albumsByID[$0] }
        let favourites = tracksByID.values.filter(\.favorite).count
        let open = requestsByID.values.filter(\.status.isOpen).sorted { $0.createdAt > $1.createdAt }
        let suggestions = demoSuggestions()
        return Home(
            favoritesCount: favourites,
            recentlyPlayed: Array(recent.prefix(6)),
            jumpBackIn: Array(recent.dropFirst(4)) + albumsByID.values
                .filter { !Self.demoRecentlyPlayed.contains($0.id) }
                .sorted { $0.id < $1.id },
            mixes: homeMixIDs.compactMap { try? demoMix(id: $0).mix },
            topArtists: Self.demoTopArtists.compactMap { artistsByID[$0] },
            fansAlsoLike: artistsByID[1].map { artist in
                FansAlsoLike(artist: artist, items: (Self.demoRelated[1] ?? []).compactMap { artistsByID[$0] })
            },
            rediscover: Array(demoRediscover().prefix(10)),
            recentlyAdded: albumsByID.values.sorted { ($0.addedAt ?? .distantPast) > ($1.addedAt ?? .distantPast) },
            suggestions: Array(suggestions.prefix(10)),
            suggestionsStatus: .ready,
            wanted: Array(open.prefix(10)),
            wantedOpen: open.count
        )
    }

    func mix(id: String) async throws -> MixDetail {
        try await Task.sleep(for: .milliseconds(200))
        return try demoMix(id: id)
    }

    func rediscover(limit: Int, offset: Int) async throws -> Listing<RecAlbum> {
        let all = demoRediscover()
        return Listing(items: Array(all.dropFirst(offset).prefix(limit)), total: all.count)
    }

    func suggestions(limit: Int, offset: Int) async throws -> SuggestionsPage {
        let all = demoSuggestions()
        return SuggestionsPage(items: Array(all.dropFirst(offset).prefix(limit)), total: all.count, status: .ready)
    }

    func relatedArtists(artistID: Int, limit: Int) async throws -> Listing<Artist> {
        let items = (Self.demoRelated[artistID] ?? []).compactMap { artistsByID[$0] }
        return Listing(items: Array(items.prefix(limit)))
    }

    private let homeMixIDs = ["daily-1", "daily-2", "daily-3", "on-repeat", "discover", "fresh"]

    /// A mix built from the sample library. Daily mixes are a top artist and
    /// the artists related to them; radio is the same around any artist or
    /// song; the rest are cut from the whole library.
    private func demoMix(id: String) throws -> MixDetail {
        func tracks(ofArtists ids: [Int]) -> [Track] {
            // Round-robin across the artists' albums, so a mix is a mix and
            // not one album followed by the next.
            let names = Set(ids.compactMap { artistsByID[$0]?.name })
            let albums = albumsByID.values.filter { names.contains($0.artist) }.sorted { $0.id < $1.id }
            let lists = albums.map { (trackIDsByAlbum[$0.id] ?? []).compactMap { tracksByID[$0] } }
            var out: [Track] = []
            for index in 0..<(lists.map(\.count).max() ?? 0) {
                for list in lists where index < list.count { out.append(list[index]) }
            }
            return out
        }
        func art(_ tracks: [Track]) -> [String] {
            var seen: [Int] = []
            for track in tracks where !seen.contains(track.albumID) { seen.append(track.albumID) }
            return seen.prefix(4).map { "/api/v1/albums/\($0)/art" }
        }
        func subtitle(_ ids: [Int]) -> String {
            let names = ids.prefix(3).compactMap { artistsByID[$0]?.name }
            return names.joined(separator: ", ") + " and more"
        }
        let everything = tracksByID.values.sorted { $0.id < $1.id }

        let kind: Mix.Kind
        let title: String
        let detail: String
        let songs: [Track]
        switch id {
        case let daily where daily.hasPrefix("daily-"):
            guard let n = Int(daily.dropFirst(6)), (1...3).contains(n) else { throw Self.noMix(id) }
            let seed = Self.demoTopArtists[n - 1]
            let ids = [seed] + (Self.demoRelated[seed] ?? [])
            (kind, title, detail, songs) = (.daily, "Daily Mix \(n)", subtitle(ids), tracks(ofArtists: ids))
        case "on-repeat":
            (kind, title, detail) = (.onRepeat, "On Repeat", "The songs you can't stop playing")
            songs = Self.demoRecentlyPlayed.prefix(4).flatMap { (trackIDsByAlbum[$0] ?? []).prefix(3) }
                .compactMap { tracksByID[$0] }
        case "discover":
            (kind, title, detail) = (.discover, "Discover Weekly", "Songs in the library you've never played")
            songs = everything.filter { !Self.demoRecentlyPlayed.contains($0.albumID) || $0.number > 6 }
        case "fresh":
            (kind, title, detail) = (.fresh, "Fresh Finds", "New in the library this month")
            let newest = albumsByID.values.sorted { ($0.addedAt ?? .distantPast) > ($1.addedAt ?? .distantPast) }
            songs = newest.prefix(3).flatMap { (trackIDsByAlbum[$0.id] ?? []).prefix(4) }.compactMap { tracksByID[$0] }
        case let radio where radio.hasPrefix("artist-"):
            guard let artistID = Int(radio.dropFirst(7)), let artist = artistsByID[artistID] else {
                throw Self.noMix(id)
            }
            let ids = [artistID] + (Self.demoRelated[artistID] ?? [])
            (kind, title, detail) = (.artistRadio, "\(artist.name) Radio", subtitle(ids))
            songs = tracks(ofArtists: ids).shuffled()
        case let radio where radio.hasPrefix("track-"):
            guard let trackID = Int(radio.dropFirst(6)), let seed = tracksByID[trackID],
                  let artist = artistsByID.values.first(where: { $0.name == seed.artist }) else {
                throw Self.noMix(id)
            }
            let ids = [artist.id] + (Self.demoRelated[artist.id] ?? [])
            (kind, title, detail) = (.trackRadio, "\(seed.title) Radio", subtitle(ids))
            songs = [seed] + tracks(ofArtists: ids).filter { $0.id != trackID }.shuffled()
        default:
            throw Self.noMix(id)
        }
        let list = Array(songs.prefix(50))
        let mix = Mix(id: id, kind: kind, title: title, subtitle: detail, artURLs: art(list), trackCount: list.count)
        return MixDetail(mix: mix, tracks: list)
    }

    private static func noMix(_ id: String) -> APIError {
        .server(status: 404, code: .notFound, message: "mix \(id) does not exist")
    }

    // MARK: - Radio, skips and picks (§22)

    /// A demo station: the songs it still has to hand out, and what it is.
    private struct DemoStation {
        var station: RadioStation
        var pool: [Int]
    }

    private var demoStations: [String: DemoStation] = [:]
    private var nextStationNumber = 1
    /// Every skip and pick sent, oldest first. Read by the tests.
    private(set) var signals: [ListeningSignal] = []

    /// How many songs a station keeps queued after the one playing.
    static let radioAhead = 10

    func startRadio(_ seed: RadioSeed) async throws -> RadioPage {
        let artistID: Int
        let title: String
        var seedTrackID: Int?
        switch seed {
        case .track(let id):
            guard let track = tracksByID[id],
                  let artist = artistsByID.values.first(where: { $0.name == track.artist }) else {
                throw APIError.server(status: 404, code: .notFound, message: "track \(id) does not exist")
            }
            (artistID, title, seedTrackID) = (artist.id, "\(track.title) Radio", id)
        case .artist(let id):
            guard let artist = artistsByID[id] else {
                throw APIError.server(status: 404, code: .notFound, message: "artist \(id) does not exist")
            }
            (artistID, title) = (id, "\(artist.name) Radio")
        }
        // The same neighbourhood as the radio mixes, round and round: a
        // station never runs out.
        let ids = [artistID] + (Self.demoRelated[artistID] ?? [])
        let names = Set(ids.compactMap { artistsByID[$0]?.name })
        let pool = tracksByID.values
            .filter { names.contains($0.artist) && $0.id != seedTrackID }
            .map(\.id)
            .shuffled()
        let subtitle = ids.prefix(3).compactMap { artistsByID[$0]?.name }.joined(separator: ", ") + " and more"
        let id = "demo-station-\(nextStationNumber)"
        nextStationNumber += 1
        demoStations[id] = DemoStation(
            station: RadioStation(
                id: id, title: title, subtitle: subtitle,
                seedTrackID: seedTrackID, seedArtistID: artistID
            ),
            pool: pool
        )
        return try handOut(stationID: id, ahead: 0)
    }

    func radioNext(stationID: String, ahead: Int) async throws -> RadioPage {
        try handOut(stationID: stationID, ahead: ahead)
    }

    func stopRadio(stationID: String) async {
        demoStations[stationID] = nil
    }

    func sendSignal(_ signal: ListeningSignal) async {
        signals.append(signal)
    }

    /// Whether a station is still going, for the tests.
    func hasStation(_ id: String) -> Bool { demoStations[id] != nil }

    /// Forgets a station, as a server restart would, for the tests.
    func forgetStation(_ id: String) { demoStations[id] = nil }

    private func handOut(stationID: String, ahead: Int) throws -> RadioPage {
        guard var demo = demoStations[stationID] else {
            throw APIError.server(status: 404, code: .notFound, message: "this radio station has ended")
        }
        var out: [Track] = []
        for _ in 0..<max(0, Self.radioAhead - ahead) {
            guard !demo.pool.isEmpty else { break }
            let id = demo.pool.removeFirst()
            // Back on the end, so it comes round again once everything else has.
            demo.pool.append(id)
            if let track = tracksByID[id] { out.append(track) }
        }
        var seen: [Int] = []
        for track in out where !seen.contains(track.albumID) { seen.append(track.albumID) }
        demo.station.artURLs = seen.prefix(4).map { "/api/v1/albums/\($0)/art" }
        demoStations[stationID] = demo
        return RadioPage(station: demo.station, tracks: out)
    }

    private func demoRediscover() -> [RecAlbum] {
        albumsByID.values
            .filter { !Self.demoRecentlyPlayed.prefix(4).contains($0.id) }
            .sorted { $0.id > $1.id }
            .enumerated()
            .map { index, album in RecAlbum(album: album, reason: Self.demoReasons[index % Self.demoReasons.count]) }
    }

    /// Catalogue albums not in the library and not already wanted, by artists
    /// the demo listener plays.
    private func demoSuggestions() -> [Suggestion] {
        let libraryNames = Set(artistsByID.values.map(\.name))
        let owned = Set(albumsByID.values.map { "\($0.artist)|\($0.title)".lowercased() })
        let wanted = Set(requestsByID.values.filter(\.status.isOpen).map(\.ref))
        return catalogue
            .filter { $0.type == "album" }
            .filter { libraryNames.contains($0.artist ?? "") }
            .filter { !owned.contains("\($0.artist ?? "")|\($0.title)".lowercased()) }
            .filter { !wanted.contains($0.ref) }
            .map { Suggestion(result: $0, because: $0.artist) }
    }

    // MARK: - Finding new music (§20)

    func catalogs() async throws -> CatalogList {
        let on = demoCatalogs.filter(\.enabled).map { CatalogInfo(name: $0.name, displayName: $0.displayName) }
        return CatalogList(catalogs: on, canWant: !on.isEmpty)
    }

    func catalogSearch(query: String, limit: Int) async throws -> [CatalogArtist] {
        try await Task.sleep(for: .milliseconds(250))
        try requireCatalog()
        let needle = query.lowercased().trimmingCharacters(in: .whitespacesAndNewlines)
        guard !needle.isEmpty else { return [] }
        return demoCatalogArtistNames()
            .filter { $0.lowercased().contains(needle) }
            .prefix(limit)
            .map { demoCatalogArtist($0) }
    }

    func catalogArtist(ref: String) async throws -> CatalogArtistPage {
        try await Task.sleep(for: .milliseconds(400))
        try requireCatalog()
        guard let name = demoCatalogArtistNames().first(where: { Self.demoArtistRef($0) == ref }) else {
            throw APIError.server(status: 404, code: .notFound, message: "No such artist.")
        }
        let albums = demoCatalogAlbums(by: name)
        var top: [CatalogTrack] = []
        for album in albums where album.type == "album" {
            top += demoCatalogTracks(of: album).prefix(3)
            if top.count >= 8 { break }
        }
        let libraryID = artistsByID.values.first { $0.name == name }?.id
        let relatedIDs = libraryID.flatMap { Self.demoRelated[$0] } ?? Array(Self.demoTopArtists.prefix(3))
        let related = relatedIDs.compactMap { artistsByID[$0]?.name }.filter { $0 != name }.map { demoCatalogArtist($0) }
        return CatalogArtistPage(
            artist: demoCatalogArtist(name),
            bio: "\(name) is an invented artist. Everything in demo mode is made up, covers included.",
            topTracks: Array(top.prefix(8)),
            albums: albums,
            related: related,
            canWant: true
        )
    }

    func catalogAlbum(ref: String) async throws -> CatalogAlbumPage {
        try await Task.sleep(for: .milliseconds(300))
        try requireCatalog()
        for name in demoCatalogArtistNames() {
            if let album = demoCatalogAlbums(by: name).first(where: { $0.ref == ref }) {
                return CatalogAlbumPage(album: album, tracks: demoCatalogTracks(of: album), canWant: true)
            }
        }
        throw APIError.server(status: 404, code: .notFound, message: "No such album.")
    }

    func catalogLookup(artist name: String) async throws -> CatalogArtist {
        try requireCatalog()
        guard let match = demoCatalogArtistNames().first(where: { $0 == name }) else {
            throw APIError.server(status: 404, code: .notFound, message: "No catalog has an artist called \(name).")
        }
        return demoCatalogArtist(match)
    }

    func catalogWant(_ request: CatalogWantRequest) async throws -> CatalogWantResult {
        try await Task.sleep(for: .milliseconds(900))
        try requireCatalog()
        switch request {
        case .track(let track):
            if track.libraryTrackID != nil {
                return CatalogWantResult(message: "“\(track.title)” is already in the library.")
            }
            let key = Self.demoTrackKey(artist: track.artist, title: track.title)
            if catalogWanted[key] != nil {
                return CatalogWantResult(message: "“\(track.title)” is already in Wanted.")
            }
            let made = addDemoRequest(ref: "catalog:demo:track:\(Self.slug(key))", title: track.title, artist: track.artist)
            catalogWanted[key] = made.id
            return CatalogWantResult(added: [made], message: "Added “\(track.title)” to Wanted.")
        case .ref(let ref):
            if catalogWanted[ref] != nil {
                return CatalogWantResult(message: "That is already in Wanted.")
            }
            for name in demoCatalogArtistNames() {
                if Self.demoArtistRef(name) == ref {
                    let missing = demoCatalogAlbums(by: name).filter { $0.libraryAlbumID == nil && $0.wanted == nil }
                    var added: [MusicRequest] = []
                    for album in missing {
                        let made = addDemoRequest(ref: album.ref, title: album.title, artist: name, year: album.year, art: album.artURL)
                        catalogWanted[album.ref] = made.id
                        added.append(made)
                    }
                    if let first = added.first { catalogWanted[ref] = first.id }
                    return CatalogWantResult(
                        added: added,
                        message: added.isEmpty
                            ? "The library already has everything by \(name)."
                            : "Added \(added.count) release\(added.count == 1 ? "" : "s") by \(name) to Wanted."
                    )
                }
                if let album = demoCatalogAlbums(by: name).first(where: { $0.ref == ref }) {
                    if album.libraryAlbumID != nil {
                        return CatalogWantResult(message: "“\(album.title)” is already in the library.")
                    }
                    let made = addDemoRequest(ref: ref, title: album.title, artist: name, year: album.year, art: album.artURL)
                    catalogWanted[ref] = made.id
                    return CatalogWantResult(added: [made], message: "Added “\(album.title)” to Wanted.")
                }
            }
            throw APIError.server(status: 404, code: .notFound, message: "No such artist or album.")
        case .mix(let id):
            // Demo mode makes no mixes like what you play (§21).
            throw APIError.server(status: 404, code: .notFound, message: "mix \(id) does not exist")
        }
    }

    func adminCatalogs() async throws -> [AdminCatalog] {
        try await Task.sleep(for: .milliseconds(150))
        return demoCatalogs
    }

    func setEnabledCatalogs(_ names: [String]) async throws -> [AdminCatalog] {
        try await Task.sleep(for: .milliseconds(250))
        if let blocked = demoCatalogs.first(where: { names.contains($0.name) && $0.needsSetup }) {
            throw APIError.server(status: 400, code: .badRequest, message: "\(blocked.displayName) can't be turned on yet.")
        }
        // Enabled ones first, in the order given; then the rest as they were.
        let on = names.compactMap { name in demoCatalogs.first { $0.name == name } }
            .map { var c = $0; c.enabled = true; return c }
        let off = demoCatalogs.filter { !names.contains($0.name) }
            .map { var c = $0; c.enabled = false; return c }
        demoCatalogs = on + off
        return demoCatalogs
    }

    private func requireCatalog() throws {
        guard demoCatalogs.contains(where: \.enabled) else {
            throw APIError.server(status: 404, code: .notFound, message: "No catalog is turned on.")
        }
    }

    /// Everyone in the library, and everyone the demo catalogue knows.
    private func demoCatalogArtistNames() -> [String] {
        let names = Set(artistsByID.values.map(\.name)).union(catalogue.compactMap(\.artist))
        return names.sorted()
    }

    private static func slug(_ text: String) -> String {
        String(text.lowercased().map { $0.isLetter || $0.isNumber ? $0 : "-" })
    }

    private static func demoArtistRef(_ name: String) -> String { "catalog:demo:artist:\(slug(name))" }

    private static func demoTrackKey(artist: String, title: String) -> String {
        "track:\(artist.lowercased())|\(title.lowercased())"
    }

    private func demoWanted(_ key: String) -> CatalogWanted? {
        guard let id = catalogWanted[key] else { return nil }
        return CatalogWanted(id: id, status: requestsByID[id]?.status ?? .pending)
    }

    private func demoCatalogArtist(_ name: String) -> CatalogArtist {
        let library = artistsByID.values.first { $0.name == name }
        let image = library?.artURL
            ?? catalogue.first { $0.type == "artist" && $0.title == name }?.artURL
            ?? ""
        // Made up, but the same every time.
        let fans = name.unicodeScalars.reduce(0) { ($0 * 31 + Int($1.value)) % 900_000 } + 2_000
        let ref = Self.demoArtistRef(name)
        return CatalogArtist(
            ref: ref, name: name, imageURL: image, fans: fans,
            libraryArtistID: library?.id, wanted: demoWanted(ref)
        )
    }

    /// The library's albums, the demo catalogue's, and a single, newest first.
    private func demoCatalogAlbums(by name: String) -> [CatalogAlbum] {
        let artistRef = Self.demoArtistRef(name)
        var out: [CatalogAlbum] = albumsByID.values.filter { $0.artist == name }.map { album in
            let ref = "catalog:demo:album:lib-\(album.id)"
            return CatalogAlbum(
                ref: ref, title: album.title, artist: name, artistRef: artistRef, year: album.year,
                type: "album", artURL: album.artURL ?? "", trackCount: album.trackCount,
                libraryAlbumID: album.id, wanted: demoWanted(ref)
            )
        }
        let owned = Set(out.map { $0.title.lowercased() })
        for item in catalogue where item.type == "album" && item.artist == name && !owned.contains(item.title.lowercased()) {
            let ref = "catalog:demo:album:\(item.ref.split(separator: ":").last ?? "")"
            out.append(CatalogAlbum(
                ref: ref, title: item.title, artist: name, artistRef: artistRef, year: item.year,
                type: "album", artURL: item.artURL ?? "", trackCount: 8, wanted: demoWanted(ref)
            ))
        }
        let newest = out.compactMap(\.year).max() ?? 2024
        let singleRef = "catalog:demo:album:single-\(Self.slug(name))"
        out.append(CatalogAlbum(
            ref: singleRef, title: "Blue Hour", artist: name, artistRef: artistRef, year: newest,
            type: "single", trackCount: 1, wanted: demoWanted(singleRef)
        ))
        if name.count.isMultiple(of: 2) {
            let liveRef = "catalog:demo:album:live-\(Self.slug(name))"
            out.append(CatalogAlbum(
                ref: liveRef, title: "Live at the Corn Exchange", artist: name, artistRef: artistRef,
                year: newest - 1, type: "live", trackCount: 10, wanted: demoWanted(liveRef)
            ))
        }
        return out.sorted { ($0.year ?? 0) > ($1.year ?? 0) }
    }

    private static let demoSongTitles = [
        "Opening Night", "Paper Moon", "Undertow", "Glass Coast", "Slow Signal",
        "Lantern", "Weathervane", "Northern Line", "Quiet Engine", "Last Light",
    ]

    private func demoCatalogTracks(of album: CatalogAlbum) -> [CatalogTrack] {
        if let id = album.libraryAlbumID {
            return (trackIDsByAlbum[id] ?? []).compactMap { tracksByID[$0] }.map { track in
                CatalogTrack(
                    title: track.title, artist: track.artist, album: track.album, albumRef: album.ref,
                    artURL: album.artURL, durationS: track.durationS, disc: track.disc, position: track.number,
                    libraryTrackID: track.id, libraryAlbumID: id
                )
            }
        }
        let titles = album.type == "single" ? [album.title] : Array(Self.demoSongTitles.prefix(max(album.trackCount, 1)))
        return titles.enumerated().map { index, title in
            CatalogTrack(
                title: title, artist: album.artist, album: album.title, albumRef: album.ref,
                artURL: album.artURL, durationS: 180 + index * 17, position: index + 1,
                wanted: demoWanted(Self.demoTrackKey(artist: album.artist, title: title))
            )
        }
    }

    private func addDemoRequest(ref: String, title: String, artist: String, year: Int? = nil, art: String = "") -> MusicRequest {
        nextRequestID += 1
        let request = MusicRequest(
            id: nextRequestID, ref: ref, artist: artist, title: title, year: year,
            artURL: art.isEmpty ? nil : art, status: .pending, statusDetail: "Queued"
        )
        requestsByID[request.id] = request
        return request
    }

    // MARK: - Media

    func streamURL(for track: Track) async throws -> URL {
        try await DemoAudioFactory.shared.url(for: track)
    }

    /// Covers drawn on the device by DemoArtworkFactory; there are no artwork
    /// bytes to ship for an invented library. Anything without a cover falls
    /// back to the placeholder, as the real app does on a 404.
    func artworkURL(albumID: Int, size: ArtSize) async -> URL? {
        await artworkURL(path: "/api/v1/albums/\(albumID)/art", size: size)
    }

    func artworkURL(path: String?, size: ArtSize) async -> URL? {
        guard let path, let cover = covers[path] else { return nil }
        return await DemoArtworkFactory.shared.url(for: cover)
    }
    func invalidateStreamToken() async {}

    // MARK: - Sample data

    private static func makeSampleLibrary() -> SampleLibrary {
        var library = SampleLibrary()

        struct Seed {
            let artist: String
            let album: String
            let year: Int
            let tracks: [(String, Int)]
        }

        // Every artist, album and song here is invented. Demo mode is what App
        // Review and first-time visitors see, and it must not show anyone
        // else's work; DemoArtworkFactory draws the covers.
        let seeds: [Seed] = [
            Seed(artist: "Juniper Atlas", album: "Low Tide Radio", year: 2024, tracks: [
                ("Low Tide Radio", 232), ("Salt in the Speakers", 245), ("Harbour Lights", 258),
                ("Driftwood Choir", 269), ("Seventeen Gulls", 201), ("Undertow", 194),
                ("Long Wave", 223), ("Last Ferry Home", 248),
            ]),
            Seed(artist: "Juniper Atlas", album: "Postcards From the Coast", year: 2021, tracks: [
                ("Weather Report", 228), ("Paper Boats", 215), ("August Light", 203),
                ("Lighthouse Keeper", 220), ("Sandcastles", 241), ("Coastline Static", 266),
                ("Tidepools", 189), ("Wish You Were", 254),
            ]),
            Seed(artist: "The Velvet Cartographers", album: "Maps of Small Hours", year: 2023, tracks: [
                ("3 A.M. Meridian", 148), ("Contour Lines", 282), ("Neon Atlas", 251),
                ("Compass Rose", 259), ("Elevation", 324), ("Uncharted", 236),
                ("Night Survey", 272), ("Legend", 245), ("True North", 288),
            ]),
            Seed(artist: "Mira Solenne", album: "Glasshouse", year: 2022, tracks: [
                ("Glasshouse", 316), ("Orchid", 258), ("Condensation", 290),
                ("Fern Light", 230), ("Second Bloom", 212), ("Greenhouse Effect", 284),
                ("Petals on the Floor", 273), ("Heat Haze", 232),
            ]),
            Seed(artist: "Northbound Static", album: "Signal Fires", year: 2020, tracks: [
                ("Signal Fires", 283), ("Radio Silence", 219), ("Two Towns Apart", 192),
                ("Copper Wire", 254), ("Interference", 266), ("Morse", 141),
                ("Standing Wave", 213), ("Frequency", 207), ("Overpass", 198), ("Static Bloom", 244),
            ]),
            Seed(artist: "Ostara Quartet", album: "Movements for a Quiet City", year: 2025, tracks: [
                ("I. Dawn Over Rooftops", 332), ("II. Tram Lines", 289), ("III. Market Square", 241),
                ("IV. Rain on Slate", 377), ("V. Lamplighter", 208), ("VI. The City Sleeps", 445),
            ]),
            Seed(artist: "Lumen & Vale", album: "Afterglow Theory", year: 2022, tracks: [
                ("Afterglow Theory", 227), ("Golden Hour", 205), ("Parallax", 239),
                ("Slow Burn", 216), ("Little Suns", 265), ("Prism", 282),
                ("Halo Effect", 254), ("Fade to Amber", 269),
            ]),
            Seed(artist: "Kofi Arden", album: "Night Bus Psalms", year: 2024, tracks: [
                ("Night Bus Psalms", 279), ("Route 38", 312), ("Last Stop", 337),
                ("Sodium Lamps", 261), ("Window Seat", 309), ("Conductor", 244),
                ("Morning Shift", 268),
            ]),
            Seed(artist: "Desert Orchid", album: "Mirage Season", year: 2019, tracks: [
                ("Mirage Season", 188), ("Dust Devil", 213), ("Oasis", 240),
                ("Sun Dogs", 229), ("Caravan", 196), ("Salt Flats", 254), ("Cactus Bloom", 177),
            ]),
            Seed(artist: "Hollow Pines", album: "Ember Hymnal", year: 2021, tracks: [
                ("Ember Hymnal", 93), ("Woodsmoke", 227), ("Kindling", 245),
                ("Firewatch", 216), ("Pine Needles", 203), ("Hearth", 263), ("Ashes, Gently", 231),
            ]),
        ]

        var artistID = 0
        var albumID = 0
        var trackID = 100
        var artistIDsByName: [String: Int] = [:]
        var albumCounts: [Int: Int] = [:]
        var trackCounts: [Int: Int] = [:]
        let now = Date()

        for (index, seed) in seeds.enumerated() {
            let aID: Int
            if let existing = artistIDsByName[seed.artist] {
                aID = existing
            } else {
                artistID += 1
                aID = artistID
                artistIDsByName[seed.artist] = aID
                library.artists[aID] = Artist(
                    id: aID, name: seed.artist, albumCount: 0, trackCount: 0,
                    artURL: "/api/v1/artists/\(aID)/art"
                )
                library.covers["/api/v1/artists/\(aID)/art"] =
                    DemoArtworkFactory.Cover(key: "artist-\(aID)", title: seed.artist, subtitle: "")
            }

            albumID += 1
            let duration = seed.tracks.reduce(0) { $0 + $1.1 }
            library.albums[albumID] = Album(
                id: albumID, artistID: aID, artist: seed.artist, title: seed.album,
                year: seed.year, trackCount: seed.tracks.count, durationS: duration,
                artURL: "/api/v1/albums/\(albumID)/art",
                addedAt: now.addingTimeInterval(TimeInterval(-86_400 * (index + 1)))
            )
            library.covers["/api/v1/albums/\(albumID)/art"] =
                DemoArtworkFactory.Cover(key: "album-\(albumID)", title: seed.album, subtitle: seed.artist)
            albumCounts[aID, default: 0] += 1
            trackCounts[aID, default: 0] += seed.tracks.count

            var ids: [Int] = []
            for (number, track) in seed.tracks.enumerated() {
                trackID += 1
                library.tracks[trackID] = Track(
                    id: trackID, albumID: albumID, artist: seed.artist, album: seed.album,
                    title: track.0, disc: 1, number: number + 1, durationS: track.1,
                    format: number.isMultiple(of: 3) ? "flac" : "m4a",
                    bitrate: number.isMultiple(of: 3) ? 1_004 : 256,
                    size: track.1 * (number.isMultiple(of: 3) ? 125_000 : 32_000),
                    favorite: [1, 4, 9].contains(number) && index < 4
                )
                ids.append(trackID)
            }
            library.trackIDsByAlbum[albumID] = ids
        }

        for (id, count) in albumCounts {
            library.artists[id]?.albumCount = count
            library.artists[id]?.trackCount = trackCounts[id] ?? 0
        }

        // Playlists
        let allIDs = library.tracks.keys.sorted()
        library.playlists[1] = Playlist(id: 1, name: "Late Night Drive", createdAt: now, updatedAt: now)
        library.playlistTrackIDs[1] = Array(allIDs.prefix(9))
        library.playlists[2] = Playlist(id: 2, name: "Deep Focus", createdAt: now, updatedAt: now)
        library.playlistTrackIDs[2] = Array(allIDs.dropFirst(20).prefix(12))
        library.playlists[3] = Playlist(id: 3, name: "Sunday Morning", createdAt: now, updatedAt: now)
        library.playlistTrackIDs[3] = Array(allIDs.dropFirst(45).prefix(7))
        for id in library.playlists.keys {
            let ids = library.playlistTrackIDs[id] ?? []
            library.playlists[id]?.trackCount = ids.count
            library.playlists[id]?.durationS = ids.compactMap { library.tracks[$0]?.durationS }.reduce(0, +)
        }

        // The catalogue search shows. Deliberately overlaps the library so
        // `in_library` is visible.
        func result(_ id: String, _ type: String, _ title: String, _ artist: String, _ year: Int? = nil) -> SearchResult {
            SearchResult(ref: "provider:demo:\(type):\(id)", type: type, title: title,
                         artist: artist, year: year, artURL: "/demo/catalogue/\(id)/art")
        }
        library.catalogue = [
            result("3f9c21", "album", "Low Tide Radio", "Juniper Atlas", 2024),
            result("7a1e88", "album", "Harbour Sessions", "Juniper Atlas", 2025),
            result("88d2aa", "artist", "Juniper Atlas", "Juniper Atlas"),
            result("c0ff33", "album", "Paper Lanterns", "Wren & the Lowlands", 2023),
            result("9b4421", "album", "Wild Acre", "Wren & the Lowlands", 2020),
            result("2277bc", "artist", "Wren & the Lowlands", "Wren & the Lowlands"),
            result("5512ef", "album", "Satellite Hearts", "Northbound Static", 2023),
            result("aa71c3", "album", "Signal Fires", "Northbound Static", 2020),
            result("0d19fe", "album", "Brass & Neon", "The Midnight Arcade", 2018),
            result("61ab07", "album", "Coin-Op Romance", "The Midnight Arcade", 2022),
            result("9ce440", "album", "Lantern Festival", "Mira Solenne", 2025),
            result("14cc90", "album", "Cavern Songs", "Echo Fathom", 2021),
            result("7f00aa", "album", "Deep Water Hymns", "Echo Fathom", 2023),
            result("33ba91", "album", "Orbit Season", "Kofi Arden", 2021),
            result("5de122", "album", "Velvet Weather", "Lumen & Vale", 2019),
            result("a9e301", "album", "Movements for a Quiet City", "Ostara Quartet", 2025),
            result("b7cd12", "album", "String Theory", "Ostara Quartet", 2022),
            result("ee4471", "album", "Tumbleweed Waltz", "Desert Orchid", 2023),
            result("120bcd", "album", "Copper Canyon", "Desert Orchid", 2025),
            result("7781fa", "album", "Snowline", "Hollow Pines", 2024),
        ]
        for item in library.catalogue {
            // Something already in the library wears the cover it has there.
            let owned = library.albums.values.first { $0.title == item.title && $0.artist == item.artist }
            library.covers["/demo/catalogue/\(item.ref.split(separator: ":").last ?? "")/art"] =
                DemoArtworkFactory.Cover(
                    key: owned.map { "album-\($0.id)" } ?? "catalogue-\(item.ref)",
                    title: item.title, subtitle: item.artist ?? ""
                )
        }

        // A spread of request states, including one status this build has never
        // heard of — it must render as "Queued", not crash or error.
        library.requests[41] = MusicRequest(
            id: 41, ref: "provider:demo:album:c0ff33", artist: "Wren & the Lowlands", title: "Paper Lanterns",
            year: 2023, artURL: "/demo/catalogue/c0ff33/art", status: .downloading, progress: 0.62,
            statusDetail: "6 of 10 tracks",
            createdAt: now.addingTimeInterval(-420), updatedAt: now.addingTimeInterval(-12)
        )
        library.requests[40] = MusicRequest(
            id: 40, ref: "provider:demo:album:5512ef", artist: "Northbound Static", title: "Satellite Hearts",
            year: 2023, artURL: "/demo/catalogue/5512ef/art", status: .searching,
            statusDetail: "Looking for the album",
            createdAt: now.addingTimeInterval(-900), updatedAt: now.addingTimeInterval(-60)
        )
        library.requests[39] = MusicRequest(
            id: 39, ref: "provider:demo:album:14cc90", artist: "Echo Fathom",
            title: "Cavern Songs", year: 2021, artURL: "/demo/catalogue/14cc90/art", status: .importing,
            statusDetail: "Adding to the library",
            createdAt: now.addingTimeInterval(-1_800), updatedAt: now.addingTimeInterval(-30)
        )
        library.requests[38] = MusicRequest(
            id: 38, ref: "provider:demo:album:a9e301", artist: "Ostara Quartet",
            title: "Movements for a Quiet City", year: 2025, artURL: "/api/v1/albums/6/art",
            status: .available, albumID: 6,
            createdAt: now.addingTimeInterval(-86_400), updatedAt: now.addingTimeInterval(-82_000)
        )
        library.requests[37] = MusicRequest(
            id: 37, ref: "provider:demo:album:0d19fe", artist: "The Midnight Arcade", title: "Brass & Neon",
            year: 2018, artURL: "/demo/catalogue/0d19fe/art", status: .failed,
            error: "Nothing matching this album could be found.",
            createdAt: now.addingTimeInterval(-172_800), updatedAt: now.addingTimeInterval(-160_000)
        )
        library.requests[36] = MusicRequest(
            id: 36, ref: "provider:demo-offline:album:9ce440", artist: "Mira Solenne", title: "Lantern Festival",
            year: 2025, artURL: "/demo/catalogue/9ce440/art",
            // Decoded from an unrecognised wire value; see RequestStatus.init.
            status: RequestStatus(rawValue: "negotiating") ?? .pending,
            statusDetail: "Waiting its turn",
            createdAt: now.addingTimeInterval(-240), updatedAt: now.addingTimeInterval(-20)
        )
        library.requests[35] = MusicRequest(
            id: 35, ref: "provider:demo:album:7781fa", artist: "Hollow Pines", title: "Snowline",
            year: 2024, artURL: "/demo/catalogue/7781fa/art", status: .cancelled, statusDetail: "Cancelled by you",
            createdAt: now.addingTimeInterval(-259_200), updatedAt: now.addingTimeInterval(-250_000)
        )

        return library
    }
}
