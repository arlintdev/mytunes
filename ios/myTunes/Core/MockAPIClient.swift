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

actor MockAPIClient: MyTunesAPI, FamilyAdminAPI, ConnectedAgentsAPI {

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
    private var nextRequestID = 100
    private var nextPlaylistID = 10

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
    }

    private static let demoUser = User(id: 1, username: "austin", displayName: "Austin", isAdmin: true)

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
                message: "You already have an open request for \(existing.title)."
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
            status: .pending,
            statusDetail: "Queued for the provider",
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

    // MARK: - Media

    func streamURL(for track: Track) async throws -> URL {
        try await DemoAudioFactory.shared.url(for: track)
    }

    /// Demo mode ships no artwork bytes, so callers fall back to the generated
    /// placeholder, which is also what the real app shows on a 404.
    func artworkURL(albumID: Int, size: ArtSize) async -> URL? { nil }
    func artworkURL(path: String?, size: ArtSize) async -> URL? { nil }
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

        let seeds: [Seed] = [
            Seed(artist: "Khruangbin", album: "Mordechai", year: 2020, tracks: [
                ("First Class", 232), ("Time (You and I)", 345), ("Connaissais de Face", 258),
                ("Father Bird, Mother Bird", 269), ("If There Is No Question", 201),
                ("Pelota", 194), ("One to Remember", 223), ("Dearest Alfred", 248),
            ]),
            Seed(artist: "Khruangbin", album: "Con Todo El Mundo", year: 2018, tracks: [
                ("Cómo Me Quieres", 228), ("Lady and Man", 215), ("August 10", 203),
                ("Maria También", 220), ("Rules", 241), ("Evan Finds the Third Room", 266),
                ("Shades of Man", 189), ("Friday Morning", 254),
            ]),
            Seed(artist: "Bonobo", album: "Fragments", year: 2022, tracks: [
                ("Polyghost", 148), ("Shadows", 282), ("Rosewood", 251),
                ("Otomo", 259), ("Linked", 324), ("Elysian", 236),
                ("Age of Phase", 272), ("From You", 245), ("Counterpart", 288),
            ]),
            Seed(artist: "Bonobo", album: "Migration", year: 2017, tracks: [
                ("Migration", 316), ("Break Apart", 258), ("Outlier", 420),
                ("Grains", 230), ("Second Sun", 212), ("Surface", 284),
                ("Bambro Koyo Ganda", 273), ("Kerala", 232),
            ]),
            Seed(artist: "Little Simz", album: "Sometimes I Might Be Introvert", year: 2021, tracks: [
                ("Introvert", 283), ("Woman", 219), ("Two Worlds Apart", 192),
                ("I Love You, I Hate You", 254), ("Little Q, Pt. 2", 266),
                ("Speed", 141), ("Standing Ovation", 213), ("Point and Kill", 207),
                ("Rollin Stone", 198), ("Miss Understood", 244),
            ]),
            Seed(artist: "Floating Points", album: "Promises", year: 2021, tracks: [
                ("Movement 1", 332), ("Movement 2", 289), ("Movement 3", 241),
                ("Movement 4", 377), ("Movement 5", 208), ("Movement 6", 445),
            ]),
            Seed(artist: "Big Thief", album: "Dragon New Warm Mountain I Believe in You", year: 2022, tracks: [
                ("Change", 227), ("Time Escaping", 205), ("Spud Infinity", 239),
                ("Certainty", 216), ("Little Things", 265), ("Sparrow", 282),
                ("Flower of Blood", 254), ("Simulation Swarm", 269),
            ]),
            Seed(artist: "Kamasi Washington", album: "Heaven and Earth", year: 2018, tracks: [
                ("Fists of Fury", 579), ("Can You Hear Him", 412), ("Hub-Tones", 437),
                ("Connections", 361), ("Tiffakonkae", 409), ("Testify", 344),
                ("One of One", 468),
            ]),
            Seed(artist: "Sault", album: "Untitled (Rise)", year: 2020, tracks: [
                ("Strong", 188), ("Fearless", 213), ("Rise", 240),
                ("I Just Want to Dance", 229), ("Street Fighter", 196),
                ("The Beginning & the End", 254), ("Son Shine", 177),
            ]),
            Seed(artist: "Hiatus Kaiyote", album: "Mood Valiant", year: 2021, tracks: [
                ("Flight of the Rose Vine", 93), ("Sip Into Something Soft", 227),
                ("Red Room", 245), ("Chivalry Is Not Dead", 216),
                ("And We Go Gentle", 203), ("Get Sun", 263), ("Stone or Lavender", 231),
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
            }

            albumID += 1
            let duration = seed.tracks.reduce(0) { $0 + $1.1 }
            library.albums[albumID] = Album(
                id: albumID, artistID: aID, artist: seed.artist, title: seed.album,
                year: seed.year, trackCount: seed.tracks.count, durationS: duration,
                artURL: "/api/v1/albums/\(albumID)/art",
                addedAt: now.addingTimeInterval(TimeInterval(-86_400 * (index + 1)))
            )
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

        // Provider library.catalogue for search. Deliberately overlaps the library so
        // `in_library` suppression is visible.
        library.catalogue = [
            SearchResult(ref: "provider:demo:album:3f9c21", type: "album", title: "In Rainbows",
                         artist: "Radiohead", year: 2007, mbid: "4b9b1f22"),
            SearchResult(ref: "provider:demo:album:7a1e88", type: "album", title: "Kid A",
                         artist: "Radiohead", year: 2000, mbid: "b1392450"),
            SearchResult(ref: "provider:demo:album:c0ff33", type: "album", title: "OK Computer",
                         artist: "Radiohead", year: 1997),
            SearchResult(ref: "provider:demo:artist:88d2aa", type: "artist", title: "Radiohead",
                         artist: "Radiohead"),
            SearchResult(ref: "provider:demo:album:9b4421", type: "album", title: "Mordechai",
                         artist: "Khruangbin", year: 2020),
            SearchResult(ref: "provider:demo:album:5512ef", type: "album", title: "A L L A",
                         artist: "Khruangbin", year: 2024),
            SearchResult(ref: "provider:demo:artist:2277bc", type: "artist", title: "Khruangbin",
                         artist: "Khruangbin"),
            SearchResult(ref: "provider:demo:album:aa71c3", type: "album", title: "Fragments",
                         artist: "Bonobo", year: 2022),
            SearchResult(ref: "provider:demo:album:0d19fe", type: "album", title: "Black Sands",
                         artist: "Bonobo", year: 2010),
            SearchResult(ref: "provider:demo:album:61ab07", type: "album", title: "Lotus",
                         artist: "Little Simz", year: 2025),
            SearchResult(ref: "provider:demo:album:9ce440", type: "album", title: "No Thank You",
                         artist: "Little Simz", year: 2022),
            SearchResult(ref: "provider:demo:album:14cc90", type: "album", title: "Cavalcade",
                         artist: "Black Country, New Road", year: 2021),
            SearchResult(ref: "provider:demo:album:7f00aa", type: "album", title: "Ants From Up There",
                         artist: "Black Country, New Road", year: 2022),
            SearchResult(ref: "provider:demo:album:33ba91", type: "album", title: "The Epic",
                         artist: "Kamasi Washington", year: 2015),
            SearchResult(ref: "provider:demo:album:5de122", type: "album", title: "Choose Your Weapon",
                         artist: "Hiatus Kaiyote", year: 2015),
            SearchResult(ref: "provider:demo:album:a9e301", type: "album", title: "Promises",
                         artist: "Floating Points", year: 2021),
            SearchResult(ref: "provider:demo:album:b7cd12", type: "album", title: "Crush",
                         artist: "Floating Points", year: 2019),
            SearchResult(ref: "provider:demo:album:ee4471", type: "album", title: "Untitled (Black Is)",
                         artist: "Sault", year: 2020),
            SearchResult(ref: "provider:demo:album:120bcd", type: "album", title: "Air",
                         artist: "Sault", year: 2022),
            SearchResult(ref: "provider:demo:album:7781fa", type: "album", title: "U.F.O.F.",
                         artist: "Big Thief", year: 2019),
        ]

        // A spread of request states, including one status this build has never
        // heard of — it must render as "Queued", not crash or error.
        library.requests[41] = MusicRequest(
            id: 41, ref: "provider:demo:album:7a1e88", artist: "Radiohead", title: "Kid A",
            year: 2000, artURL: "/api/v1/requests/41/art", status: .downloading, progress: 0.62,
            statusDetail: "6 of 10 tracks",
            createdAt: now.addingTimeInterval(-420), updatedAt: now.addingTimeInterval(-12)
        )
        library.requests[40] = MusicRequest(
            id: 40, ref: "provider:demo:album:c0ff33", artist: "Radiohead", title: "OK Computer",
            year: 1997, status: .searching, statusDetail: "Looking for a 24-bit release",
            createdAt: now.addingTimeInterval(-900), updatedAt: now.addingTimeInterval(-60)
        )
        library.requests[39] = MusicRequest(
            id: 39, ref: "provider:demo:album:14cc90", artist: "Black Country, New Road",
            title: "Cavalcade", year: 2021, status: .importing,
            statusDetail: "Tagging and moving into the library",
            createdAt: now.addingTimeInterval(-1_800), updatedAt: now.addingTimeInterval(-30)
        )
        library.requests[38] = MusicRequest(
            id: 38, ref: "provider:demo:album:a9e301", artist: "Floating Points", title: "Promises",
            year: 2021, status: .available, albumID: 6,
            createdAt: now.addingTimeInterval(-86_400), updatedAt: now.addingTimeInterval(-82_000)
        )
        library.requests[37] = MusicRequest(
            id: 37, ref: "provider:demo:album:0d19fe", artist: "Bonobo", title: "Black Sands",
            year: 2010, status: .failed,
            error: "No release matched the requested quality profile after 6 attempts.",
            createdAt: now.addingTimeInterval(-172_800), updatedAt: now.addingTimeInterval(-160_000)
        )
        library.requests[36] = MusicRequest(
            id: 36, ref: "provider:demo-offline:album:5e1104", artist: "Sault", title: "Air", year: 2022,
            // Decoded from an unrecognised wire value; see RequestStatus.init.
            status: RequestStatus(rawValue: "negotiating") ?? .pending,
            statusDetail: "Waiting on a peer",
            createdAt: now.addingTimeInterval(-240), updatedAt: now.addingTimeInterval(-20)
        )
        library.requests[35] = MusicRequest(
            id: 35, ref: "provider:demo:album:7781fa", artist: "Big Thief", title: "U.F.O.F.",
            year: 2019, status: .cancelled, statusDetail: "Cancelled by you",
            createdAt: now.addingTimeInterval(-259_200), updatedAt: now.addingTimeInterval(-250_000)
        )

        return library
    }
}
