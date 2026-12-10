//
//  APIClient.swift
//  myTunes
//
//  The one place in the app that knows about HTTP, bearer tokens, JSON and the
//  stream-token query parameter. An actor, so the stream-token cache needs no
//  locks; the token pair itself lives in `TokenStore`, which owns the
//  single-flight refresh.
//
//  Implements docs/API.md v1.
//

import Foundation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "api")

actor APIClient: MyTunesAPI, FamilyAdminAPI, ConnectedAgentsAPI, CatalogAdminAPI {

    // MARK: Stored state

    private let serverURL: URL
    private let apiBase: URL
    private let session: URLSession
    private let credentialStore: any CredentialPersisting
    /// Holds the token pair and guarantees one refresh at a time. See
    /// TokenStore.swift for why that guarantee is the whole point.
    private let tokens: TokenStore

    private var streamToken: String?
    private var streamTokenExpiry: Date?
    private var streamTokenTask: Task<String, Error>?
    /// From the last `GET /providers`: whether this account may ask for music videos.
    private var videosEnabled = false

    // MARK: Init

    init(
        serverURL: URL,
        credentialStore: any CredentialPersisting = KeychainStore(),
        session: URLSession? = nil,
        loadCredentialsEagerly: Bool = true
    ) {
        self.serverURL = serverURL
        let apiBase = serverURL.apiBase
        self.apiBase = apiBase
        self.credentialStore = credentialStore
        let session: URLSession = {
            if let session { return session }
            let config = URLSessionConfiguration.default
            config.waitsForConnectivity = true
            config.timeoutIntervalForRequest = 30
            config.httpAdditionalHeaders = ["Accept": "application/json"]
            return URLSession(configuration: config)
        }()
        self.session = session
        // The exchange closure captures only the session and the base URL, so
        // `TokenStore` performs the refresh without reaching back into this
        // actor (which would deadlock nothing but would reintroduce the
        // reentrancy the single-flight guarantee depends on).
        self.tokens = TokenStore(
            serverURL: serverURL,
            persistence: credentialStore,
            loadEagerly: loadCredentialsEagerly
        ) { refreshToken in
            try await Self.exchange(refreshToken: refreshToken, apiBase: apiBase, session: session)
        }
    }

    // MARK: - Coders

    /// Internal rather than private so tests decode fixtures exactly as the
    /// app decodes the server, dates included.
    static let decoder: JSONDecoder = {
        let d = JSONDecoder()
        d.dateDecodingStrategy = .custom { decoder in
            let container = try decoder.singleValueContainer()
            let raw = try container.decode(String.self)
            guard let date = RFC3339.date(from: raw) else {
                throw DecodingError.dataCorruptedError(
                    in: container,
                    debugDescription: "Not an RFC 3339 timestamp: \(raw)"
                )
            }
            return date
        }
        return d
    }()

    private static let encoder: JSONEncoder = {
        let e = JSONEncoder()
        e.dateEncodingStrategy = .custom { date, encoder in
            var c = encoder.singleValueContainer()
            try c.encode(RFC3339.string(from: date))
        }
        return e
    }()

    // MARK: - Request plumbing

    private enum Method: String {
        case get = "GET", post = "POST", put = "PUT", patch = "PATCH", delete = "DELETE"
    }

    private func makeURL(_ path: String, query: [URLQueryItem] = []) -> URL {
        Self.url(apiBase, path, query: query)
    }

    /// The URL for `path` with `query`, every name and value percent-encoded
    /// down to the unreserved characters.
    ///
    /// Stricter than `URL.appending(queryItems:)`, which leaves `+` alone — and
    /// a server reads a bare `+` in a query as a space. Catalog refs are
    /// opaque, and can hold `:`, `=`, `&` and `+` (§20.2); a search for
    /// "C++" can too. Empty values are left out, as they always have been.
    nonisolated static func url(_ base: URL, _ path: String, query: [URLQueryItem] = []) -> URL {
        let url = base.appending(path: path)
        let items = query.filter { $0.value?.isEmpty == false }
        guard !items.isEmpty,
              var components = URLComponents(url: url, resolvingAgainstBaseURL: false)
        else { return url }
        components.percentEncodedQueryItems = items.map {
            URLQueryItem(
                name: CatalogRef.percentEncoded($0.name),
                value: $0.value.map(CatalogRef.percentEncoded)
            )
        }
        return components.url ?? url
    }

    /// Performs the request, refreshing the access token and retrying exactly
    /// once on a 401.
    ///
    /// `bearer` is how the retry is handed the *new* token: the waiter cannot
    /// fall back on re-reading state and picking up the stale one it captured
    /// before it suspended. `allowRetry` going false on the retry is what keeps
    /// a persistent 401 from becoming an infinite loop.
    private func perform(
        _ method: Method,
        _ path: String,
        query: [URLQueryItem] = [],
        body: (any Encodable & Sendable)? = nil,
        authorized: Bool = true,
        allowRetry: Bool = true,
        bearer: TokenStore.Grant? = nil
    ) async throws -> (Data, HTTPURLResponse) {

        var request = URLRequest(url: makeURL(path, query: query))
        request.httpMethod = method.rawValue
        if let body {
            request.httpBody = try Self.encoder.encode(body)
            request.setValue("application/json; charset=utf-8", forHTTPHeaderField: "Content-Type")
        }
        var grant: TokenStore.Grant?
        if authorized {
            let used: TokenStore.Grant
            if let bearer {
                used = bearer
            } else {
                used = try await tokens.grant()
            }
            grant = used
            request.setValue("Bearer \(used.accessToken)", forHTTPHeaderField: "Authorization")
        }

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch let error as URLError where error.code == .cancelled {
            throw APIError.cancelled
        } catch {
            throw APIError.transport(error.localizedDescription)
        }

        guard let http = response as? HTTPURLResponse else {
            throw APIError.transport("Non-HTTP response")
        }

        if http.statusCode == 401, authorized, allowRetry, let grant {
            log.debug("401 on \(path, privacy: .public) with generation \(grant.generation)")
            // Either joins the one refresh in flight, or finds the token has
            // already moved on and refreshes nothing at all.
            let fresh = try await tokens.grant(invalidating: grant.generation)
            return try await perform(
                method, path, query: query, body: body,
                authorized: authorized, allowRetry: false, bearer: fresh
            )
        }

        guard (200..<300).contains(http.statusCode) else {
            throw Self.error(from: data, status: http.statusCode)
        }
        return (data, http)
    }

    private static func error(from data: Data, status: Int) -> APIError {
        if let envelope = try? decoder.decode(ServerErrorEnvelope.self, from: data) {
            return .server(
                status: status,
                code: APIErrorCode(rawValue: envelope.error.code) ?? .unknown,
                message: envelope.error.message
            )
        }
        return .unexpectedStatus(status)
    }

    private func decode<T: Decodable>(_ type: T.Type, from data: Data) throws -> T {
        do {
            return try Self.decoder.decode(type, from: data)
        } catch {
            log.error("Decode failure for \(String(describing: type), privacy: .public): \(error)")
            throw APIError.decoding(String(describing: error))
        }
    }

    private func send<T: Decodable>(
        _ method: Method,
        _ path: String,
        query: [URLQueryItem] = [],
        body: (any Encodable & Sendable)? = nil,
        authorized: Bool = true,
        as type: T.Type
    ) async throws -> T {
        let (data, _) = try await perform(method, path, query: query, body: body, authorized: authorized)
        return try decode(type, from: data)
    }

    @discardableResult
    private func sendNoContent(
        _ method: Method,
        _ path: String,
        query: [URLQueryItem] = [],
        body: (any Encodable & Sendable)? = nil
    ) async throws -> HTTPURLResponse {
        let (_, http) = try await perform(method, path, query: query, body: body)
        return http
    }

    // MARK: - Token lifecycle

    /// `POST /auth/refresh`. The only network call in the token path, and the
    /// one `TokenStore` serialises; it deliberately does not touch this actor's
    /// state so there is no second route to it.
    private static func exchange(
        refreshToken: String,
        apiBase: URL,
        session: URLSession
    ) async throws -> AuthSession {
        struct Payload: Encodable, Sendable { let refresh_token: String }
        var request = URLRequest(url: apiBase.appending(path: "auth/refresh"))
        request.httpMethod = "POST"
        request.setValue("application/json; charset=utf-8", forHTTPHeaderField: "Content-Type")
        request.httpBody = try encoder.encode(Payload(refresh_token: refreshToken))

        let data: Data
        let response: URLResponse
        do {
            (data, response) = try await session.data(for: request)
        } catch let error as URLError where error.code == .cancelled {
            throw APIError.cancelled
        } catch {
            throw APIError.transport(error.localizedDescription)
        }
        guard let http = response as? HTTPURLResponse else {
            throw APIError.transport("Non-HTTP response")
        }
        guard (200..<300).contains(http.statusCode) else {
            // A rejected refresh token is terminal: the user must sign in.
            throw http.statusCode == 401 || http.statusCode == 403
                ? APIError.sessionExpired
                : error(from: data, status: http.statusCode)
        }
        return try decoder.decode(AuthSession.self, from: data)
    }

    /// Installed by `AppModel` so a revoked chain signs the user out once,
    /// rather than once per request that was waiting on the refresh.
    func setSessionExpiredHandler(_ handler: (@Sendable () -> Void)?) async {
        await tokens.setSessionExpiredHandler(handler)
    }

    private func clearCredentials() async {
        streamToken = nil
        streamTokenExpiry = nil
        await tokens.clear()
    }

    // MARK: - Biometric gate

    /// Hands over the token pair that a successful biometric (or passcode)
    /// evaluation just read out of the protected Keychain item. The client is
    /// built with eager loading off in that case, so this is the only way in.
    func adoptUnlocked(_ credentials: StoredCredentials) async {
        await tokens.adopt(credentials)
    }

    /// Re-writes the stored item with, or without, the Keychain access control.
    /// The secret does not change; only what the Keychain demands to hand it
    /// back. Returns `false` when there is nothing stored to re-protect.
    @discardableResult
    func setBiometricProtection(_ enabled: Bool) async -> Bool {
        guard let credentials = await tokens.snapshot,
              let keychain = credentialStore as? KeychainStore
        else { return false }
        return keychain.reprotect(
            credentials,
            for: serverURL,
            as: enabled ? .userPresence : .afterFirstUnlock
        )
    }

    // MARK: - MyTunesAPI: auth

    func login(username: String, password: String) async throws -> User {
        struct Payload: Encodable, Sendable {
            let username: String
            let password: String
        }
        let (data, _) = try await perform(
            .post, "auth/login",
            body: Payload(username: username, password: password),
            authorized: false
        )
        let session = try decode(AuthSession.self, from: data)
        await tokens.adopt(StoredCredentials(session: session))
        // Warm the stream token so the first tap on a track plays immediately.
        Task { [weak self] in _ = try? await self?.currentStreamToken() }
        return session.user
    }

    func authMethods() async throws -> AuthMethods {
        do {
            return try await send(.get, "auth/methods", authorized: false, as: AuthMethods.self)
        } catch let APIError.server(status, _, _) where status == 404 {
            // A server from before OIDC has no such endpoint, and signs in by
            // password only — so that is the honest answer, not an error.
            return AuthMethods()
        }
    }

    func syncState() async throws -> SyncState {
        try await send(.get, "sync", as: SyncState.self)
    }

    func exchangeOIDC(code: String, verifier: String) async throws -> User {
        struct Payload: Encodable, Sendable {
            let code: String
            let code_verifier: String
        }
        let (data, _) = try await perform(
            .post, "auth/oidc/exchange",
            body: Payload(code: code, code_verifier: verifier),
            authorized: false
        )
        // From here on this is indistinguishable from a password sign-in: the
        // same session shape, the same Keychain item, the same refresh.
        let session = try decode(AuthSession.self, from: data)
        await tokens.adopt(StoredCredentials(session: session))
        Task { [weak self] in _ = try? await self?.currentStreamToken() }
        return session.user
    }

    func logout() async {
        if let refreshToken = await tokens.refreshToken {
            struct Payload: Encodable, Sendable { let refresh_token: String }
            _ = try? await perform(
                .post, "auth/logout",
                body: Payload(refresh_token: refreshToken),
                authorized: true, allowRetry: false
            )
        }
        await clearCredentials()
    }

    func deleteAccount() async throws {
        try await sendNoContent(.delete, "me")
        // The tokens died with the account; there is nothing to revoke.
        await clearCredentials()
    }

    func currentUser() async -> User? { await tokens.user }

    func restoreSession() async throws -> User? {
        guard await tokens.hasCredentials else { return nil }
        let user = try await send(.get, "me", as: User.self)
        await tokens.updateUser(user)
        return user
    }

    func health() async throws -> Health {
        try await send(.get, "healthz", authorized: false, as: Health.self)
    }

    // MARK: - MyTunesAPI: provider discovery

    /// `GET /providers`. The app's entire knowledge of what the server can
    /// acquire, and the only reason it draws a search UI at all.
    func providers() async throws -> [ProviderInfo] {
        let envelope = try await send(.get, "providers", as: ProvidersEnvelope.self)
        videosEnabled = envelope.videos
        return envelope.providers
    }

    func canRequestVideos() async -> Bool { videosEnabled }

    // MARK: - MyTunesAPI: music videos

    func requestVideo(trackID: Int) async throws -> TrackVideo? {
        struct Envelope: Decodable, Sendable { let video: TrackVideo? }
        return try await send(.post, "library/tracks/\(trackID)/video", as: Envelope.self).video
    }

    func requestAlbumVideos(albumID: Int) async throws -> Int {
        struct Envelope: Decodable, Sendable { let requested: Int }
        return try await send(.post, "library/albums/\(albumID)/videos", as: Envelope.self).requested
    }

    func removeVideo(trackID: Int) async throws {
        try await sendNoContent(.delete, "library/tracks/\(trackID)/video")
    }

    func videoURL(for track: Track) async throws -> URL {
        let token = try await currentStreamToken()
        guard let path = track.video?.streamURL,
              let url = mediaURL(forPath: path, token: token, size: nil) else {
            throw APIError.transport("Track \(track.id) has no video to play")
        }
        return url
    }

    // MARK: - MyTunesAPI: search & requests

    func search(query: String, scope: SearchScope, limit: Int, source: String?) async throws -> [SearchResult] {
        let items = [
            URLQueryItem(name: "q", value: query),
            URLQueryItem(name: "type", value: scope.rawValue),
            URLQueryItem(name: "limit", value: String(min(max(limit, 1), 100))),
            // A `name` from /providers, handed back exactly as it arrived.
            URLQueryItem(name: "provider", value: source),
        ]
        return try await send(.get, "search", query: items, as: SearchEnvelope.self).results
    }

    func createRequest(ref: String, note: String?) async throws -> MusicRequest {
        struct Payload: Encodable, Sendable {
            let ref: String
            let note: String?
        }
        return try await send(
            .post, "requests",
            body: Payload(ref: ref, note: note),
            as: MusicRequest.self
        )
    }

    func createReplacementRequest(ref: String, replacing trackID: Int) async throws -> MusicRequest {
        struct Payload: Encodable, Sendable {
            let ref: String
            let replaces_track_id: Int
        }
        return try await send(
            .post, "requests",
            body: Payload(ref: ref, replaces_track_id: trackID),
            as: MusicRequest.self
        )
    }

    func alternatives(trackID: Int, limit: Int, source: String?) async throws -> Alternatives {
        struct Envelope: Decodable, Sendable {
            let track: Track
            let query: String?
            let provider: String?
            let results: [SearchResult]?
        }
        let items = [
            URLQueryItem(name: "limit", value: String(min(max(limit, 1), 50))),
            // A `name` from /providers, handed back exactly as it arrived.
            URLQueryItem(name: "provider", value: source),
        ]
        let env = try await send(
            .get, "library/tracks/\(trackID)/alternatives", query: items, as: Envelope.self
        )
        return Alternatives(
            track: env.track,
            query: env.query ?? "",
            provider: env.provider,
            results: env.results ?? []
        )
    }

    // MARK: Playback handoff

    func reportPlayback(_ report: PlaybackReport) async throws -> PlaybackState {
        struct Envelope: Decodable, Sendable {
            let is_active: Bool?
            let devices: [PlaybackDevice]?
            let active_device: PlaybackDevice?
            let resume: Resume?

            struct Resume: Decodable, Sendable {
                let track: Track
                let position_ms: Int?
            }
        }
        let env = try await send(.put, "playback/state", body: report, as: Envelope.self)
        return PlaybackState(
            isActive: env.is_active ?? true,
            devices: env.devices ?? [],
            activeDevice: env.active_device,
            resume: env.resume.map {
                PlaybackResume(track: $0.track, positionMS: $0.position_ms ?? 0)
            }
        )
    }

    func playbackDevices() async throws -> [PlaybackDevice] {
        struct Envelope: Decodable, Sendable { let devices: [PlaybackDevice]? }
        let items = [URLQueryItem(name: "device_id", value: DeviceIdentity.id)]
        return try await send(.get, "playback/devices", query: items, as: Envelope.self).devices ?? []
    }

    func takePlayback() async throws -> PlaybackTransfer {
        struct Payload: Encodable, Sendable {
            let to_device_id: String
            let from_device_id: String
        }
        let me = DeviceIdentity.id
        return try await transfer(Payload(to_device_id: me, from_device_id: me))
    }

    func sendPlayback(to deviceID: String, trackID: Int, positionMS: Int) async throws -> PlaybackTransfer {
        struct Payload: Encodable, Sendable {
            let to_device_id: String
            let from_device_id: String
            let track_id: Int
            // Sent explicitly rather than left to the last heartbeat: a client
            // transferring playback knows its position better than a report
            // from up to five seconds ago does.
            let position_ms: Int
        }
        return try await transfer(Payload(
            to_device_id: deviceID,
            from_device_id: DeviceIdentity.id,
            track_id: trackID,
            position_ms: positionMS
        ))
    }

    private func transfer(_ body: any Encodable & Sendable) async throws -> PlaybackTransfer {
        let env = try await send(.post, "playback/transfer", body: body, as: TransferEnvelope.self)
        return PlaybackTransfer(
            isActive: env.is_active ?? false,
            track: env.track,
            positionMS: env.position_ms ?? 0
        )
    }

    /// Top-level rather than nested in `transfer`, because a type cannot be
    /// nested in a generic function.
    private struct TransferEnvelope: Decodable, Sendable {
        let is_active: Bool?
        let track: Track?
        let position_ms: Int?
    }

    func forgetDevice(_ deviceID: String) async throws {
        try await sendNoContent(.delete, "playback/devices/\(deviceID)")
    }

    // MARK: Connected agents

    func connectedAgents() async throws -> [ConnectedAgent] {
        struct Envelope: Decodable, Sendable { let agents: [ConnectedAgent]? }
        return try await send(.get, "me/agents", as: Envelope.self).agents ?? []
    }

    func disconnectAgent(id: Int) async throws {
        try await sendNoContent(.delete, "me/agents/\(id)")
    }

    // MARK: Family accounts (admin)

    func accounts() async throws -> [Account] {
        struct Envelope: Decodable, Sendable { let accounts: [Account]? }
        return try await send(.get, "admin/users", as: Envelope.self).accounts ?? []
    }

    func createAccount(_ draft: AccountDraft) async throws -> User {
        try await send(.post, "admin/users", body: draft, as: User.self)
    }

    func updateAccount(id: Int, _ change: AccountChange) async throws -> User {
        try await send(.patch, "admin/users/\(id)", body: change, as: User.self)
    }

    func deleteAccount(id: Int) async throws {
        try await sendNoContent(.delete, "admin/users/\(id)")
    }

    func unlinkIdentity(accountID: Int, provider: String) async throws {
        try await sendNoContent(.delete, "admin/users/\(accountID)/identities/\(provider)")
    }

    func shares(accountID: Int) async throws -> [AccountShare] {
        struct Envelope: Decodable, Sendable { let shares: [AccountShare]? }
        return try await send(.get, "admin/users/\(accountID)/shares", as: Envelope.self).shares ?? []
    }

    func share(_ kind: ShareKind, id: Int, with accountID: Int) async throws {
        struct Payload: Encodable, Sendable {
            let kind: ShareKind
            let id: Int
        }
        try await sendNoContent(.post, "admin/users/\(accountID)/shares", body: Payload(kind: kind, id: id))
    }

    func unshare(_ kind: ShareKind, id: Int, from accountID: Int) async throws {
        try await sendNoContent(.delete, "admin/users/\(accountID)/shares/\(kind.rawValue)/\(id)")
    }

    func sharedWith(_ kind: ShareKind, id: Int) async throws -> Set<Int> {
        struct Envelope: Decodable, Sendable { let user_ids: [Int]? }
        let items = [
            URLQueryItem(name: "kind", value: kind.rawValue),
            URLQueryItem(name: "id", value: String(id)),
        ]
        return Set(try await send(.get, "admin/shares", query: items, as: Envelope.self).user_ids ?? [])
    }

    func requests(status: RequestStatus?, limit: Int, offset: Int) async throws -> Page<MusicRequest> {
        let items = [
            URLQueryItem(name: "status", value: status?.rawValue),
            URLQueryItem(name: "limit", value: String(limit)),
            URLQueryItem(name: "offset", value: String(offset)),
        ]
        let envelope = try await send(.get, "requests", query: items, as: RequestsEnvelope.self)
        return Page(items: envelope.requests, total: envelope.total)
    }

    func cancelRequest(id: Int) async throws {
        try await sendNoContent(.delete, "requests/\(id)")
    }

    // MARK: - MyTunesAPI: home, mixes and recommendations (§19)

    func home() async throws -> Home {
        try await send(.get, "home", as: Home.self)
    }

    func mix(id: String) async throws -> MixDetail {
        try await send(.get, "mixes/\(id)", as: MixDetail.self)
    }

    func rediscover(limit: Int, offset: Int) async throws -> Listing<RecAlbum> {
        try await send(
            .get, "recommendations/rediscover", query: paging(limit, offset), as: Listing<RecAlbum>.self
        )
    }

    func suggestions(limit: Int, offset: Int) async throws -> SuggestionsPage {
        try await send(
            .get, "recommendations/suggestions", query: paging(limit, offset), as: SuggestionsPage.self
        )
    }

    func relatedArtists(artistID: Int, limit: Int) async throws -> Listing<Artist> {
        try await send(
            .get, "library/artists/\(artistID)/related",
            query: [URLQueryItem(name: "limit", value: String(limit))],
            as: Listing<Artist>.self
        )
    }

    // MARK: - MyTunesAPI: radio, skips and picks (§22)

    func startRadio(_ seed: RadioSeed) async throws -> RadioPage {
        struct Payload: Encodable, Sendable {
            var track_id: Int?
            var artist_id: Int?
        }
        let body: Payload = switch seed {
        case .track(let id): Payload(track_id: id)
        case .artist(let id): Payload(artist_id: id)
        }
        return try await send(.post, "radio", body: body, as: RadioPage.self)
    }

    func radioNext(stationID: String, ahead: Int) async throws -> RadioPage {
        struct Payload: Encodable, Sendable { let ahead: Int }
        return try await send(
            .post, "radio/\(stationID)/next", body: Payload(ahead: max(0, ahead)), as: RadioPage.self
        )
    }

    func stopRadio(stationID: String) async {
        // Fire and forget: a station not stopped is forgotten by the server
        // after twelve hours on its own.
        _ = try? await perform(.delete, "radio/\(stationID)")
    }

    func sendSignal(_ signal: ListeningSignal) async {
        // Fire and forget by contract, like history: never surfaces.
        _ = try? await perform(.post, "signals", body: signal)
    }

    // MARK: - MyTunesAPI: finding new music (§20)

    func catalogs() async throws -> CatalogList {
        do {
            return try await send(.get, "catalogs", as: CatalogList.self)
        } catch let error as APIError where error.isNotFound {
            // A server from before §20: no catalogs, which is what it has.
            return .none
        }
    }

    func catalogSearch(query: String, limit: Int) async throws -> [CatalogArtist] {
        struct Envelope: Decodable, Sendable {
            let artists: [CatalogArtist]
            init(from decoder: any Decoder) throws {
                artists = try decoder.container(keyedBy: Keys.self).lossyList(CatalogArtist.self, forKey: .artists)
            }
            enum Keys: String, CodingKey { case artists }
        }
        let items = [
            URLQueryItem(name: "q", value: query),
            URLQueryItem(name: "limit", value: String(min(max(limit, 1), 30))),
        ]
        return try await send(.get, "catalog/search", query: items, as: Envelope.self).artists
    }

    func catalogArtist(ref: String) async throws -> CatalogArtistPage {
        try await send(
            .get, "catalog/artist", query: [URLQueryItem(name: "ref", value: ref)], as: CatalogArtistPage.self
        )
    }

    func catalogAlbum(ref: String) async throws -> CatalogAlbumPage {
        try await send(
            .get, "catalog/album", query: [URLQueryItem(name: "ref", value: ref)], as: CatalogAlbumPage.self
        )
    }

    func catalogLookup(artist name: String) async throws -> CatalogArtist {
        struct Envelope: Decodable, Sendable { let artist: CatalogArtist }
        return try await send(
            .get, "catalog/lookup", query: [URLQueryItem(name: "artist", value: name)], as: Envelope.self
        ).artist
    }

    func catalogWant(_ request: CatalogWantRequest) async throws -> CatalogWantResult {
        try await send(.post, "catalog/want", body: request, as: CatalogWantResult.self)
    }

    // MARK: - MyTunesAPI: music like what you play (§21)

    func discoverMix(id: String) async throws -> DiscoverMixDetail {
        try await send(.get, "discover/mixes/\(id)", as: DiscoverMixDetail.self)
    }

    // MARK: Catalogs (admin)

    func adminCatalogs() async throws -> [AdminCatalog] {
        try await send(.get, "admin/catalogs", as: AdminCatalogList.self).catalogs
    }

    func setEnabledCatalogs(_ names: [String]) async throws -> [AdminCatalog] {
        struct Payload: Encodable, Sendable { let enabled: [String] }
        return try await send(.put, "admin/catalogs", body: Payload(enabled: names), as: AdminCatalogList.self).catalogs
    }

    // MARK: - MyTunesAPI: library

    func artists(limit: Int, offset: Int) async throws -> Page<Artist> {
        try await send(.get, "library/artists", query: paging(limit, offset), as: Page<Artist>.self)
    }

    func artist(id: Int) async throws -> ArtistDetail {
        try await send(.get, "library/artists/\(id)", as: ArtistDetail.self)
    }

    func albums(artistID: Int?, sort: AlbumSort, limit: Int, offset: Int) async throws -> Page<Album> {
        var items = paging(limit, offset)
        items.append(URLQueryItem(name: "sort", value: sort.rawValue))
        if let artistID { items.append(URLQueryItem(name: "artist_id", value: String(artistID))) }
        return try await send(.get, "library/albums", query: items, as: Page<Album>.self)
    }

    func album(id: Int) async throws -> AlbumDetail {
        try await send(.get, "library/albums/\(id)", as: AlbumDetail.self)
    }

    func tracks(
        albumID: Int?, artistID: Int?, query: String?, limit: Int, offset: Int
    ) async throws -> Page<Track> {
        var items = paging(limit, offset)
        if let albumID { items.append(URLQueryItem(name: "album_id", value: String(albumID))) }
        if let artistID { items.append(URLQueryItem(name: "artist_id", value: String(artistID))) }
        if let query, !query.isEmpty { items.append(URLQueryItem(name: "q", value: query)) }
        return try await send(.get, "library/tracks", query: items, as: Page<Track>.self)
    }

    func favorites(limit: Int, offset: Int) async throws -> Page<Track> {
        try await send(.get, "library/favorites", query: paging(limit, offset), as: Page<Track>.self)
    }

    func setFavorite(trackID: Int, favorite: Bool) async throws {
        struct Payload: Encodable, Sendable { let favorite: Bool }
        try await sendNoContent(.put, "tracks/\(trackID)/favorite", body: Payload(favorite: favorite))
    }

    func deleteTrack(id: Int) async throws {
        try await sendNoContent(.delete, "library/tracks/\(id)")
    }

    func deleteAlbum(id: Int) async throws {
        try await sendNoContent(.delete, "library/albums/\(id)")
    }

    // MARK: - MyTunesAPI: playlists

    func playlists(limit: Int, offset: Int) async throws -> Page<Playlist> {
        try await send(.get, "playlists", query: paging(limit, offset), as: Page<Playlist>.self)
    }

    func playlist(id: Int) async throws -> PlaylistDetail {
        try await send(.get, "playlists/\(id)", as: PlaylistDetail.self)
    }

    func createPlaylist(name: String) async throws -> Playlist {
        struct Payload: Encodable, Sendable { let name: String }
        return try await send(.post, "playlists", body: Payload(name: name), as: Playlist.self)
    }

    func renamePlaylist(id: Int, name: String) async throws -> Playlist {
        struct Payload: Encodable, Sendable { let name: String }
        return try await send(.patch, "playlists/\(id)", body: Payload(name: name), as: Playlist.self)
    }

    func deletePlaylist(id: Int) async throws {
        try await sendNoContent(.delete, "playlists/\(id)")
    }

    func addTracks(playlistID: Int, trackIDs: [Int], position: Int?) async throws {
        struct Payload: Encodable, Sendable {
            let track_ids: [Int]
            let position: Int?
        }
        try await sendNoContent(
            .post, "playlists/\(playlistID)/tracks",
            body: Payload(track_ids: trackIDs, position: position)
        )
    }

    func removeTrack(playlistID: Int, trackID: Int) async throws {
        try await sendNoContent(.delete, "playlists/\(playlistID)/tracks/\(trackID)")
    }

    func reorderPlaylist(id: Int, trackIDs: [Int]) async throws {
        struct Payload: Encodable, Sendable { let track_ids: [Int] }
        try await sendNoContent(.put, "playlists/\(id)/order", body: Payload(track_ids: trackIDs))
    }

    // MARK: - MyTunesAPI: history

    func recordPlay(trackID: Int, playedAt: Date, msPlayed: Int) async {
        struct Payload: Encodable, Sendable {
            let track_id: Int
            let played_at: Date
            let ms_played: Int
        }
        // Fire and forget by contract; a dropped scrobble must never surface.
        _ = try? await perform(
            .post, "history",
            body: Payload(track_id: trackID, played_at: playedAt, ms_played: msPlayed)
        )
    }

    // MARK: - MyTunesAPI: media URLs

    /// `POST /stream-token`, cached until shortly before expiry.
    ///
    /// `minimumRemaining` is how much of the token's hour a caller needs to
    /// still be there. A minute is plenty for playback, which re-fetches on a
    /// 401 and resumes where it was; a background download that 401s halfway
    /// has to start the whole file again, so it asks for more.
    private func currentStreamToken(minimumRemaining: TimeInterval = 60) async throws -> String {
        if let streamToken, let streamTokenExpiry,
           streamTokenExpiry.timeIntervalSinceNow > minimumRemaining {
            return streamToken
        }
        if let streamTokenTask {
            let token = try await streamTokenTask.value
            // The flight we joined may have been started by a caller with a
            // shorter need than ours, so the expiry is re-checked rather than
            // assumed. In practice a fresh token has the full hour and this is
            // always satisfied; it falls through to minting one if it is not.
            if let streamTokenExpiry, streamTokenExpiry.timeIntervalSinceNow > minimumRemaining {
                return token
            }
        }

        let task = Task<String, Error> { [weak self] in
            guard let self else { throw APIError.cancelled }
            let response = try await self.send(.post, "stream-token", as: StreamTokenResponse.self)
            return await self.adopt(response)
        }
        streamTokenTask = task
        defer { streamTokenTask = nil }
        return try await task.value
    }

    private func adopt(_ response: StreamTokenResponse) -> String {
        streamToken = response.token
        streamTokenExpiry = Date().addingTimeInterval(TimeInterval(response.expiresIn))
        return response.token
    }

    func invalidateStreamToken() async {
        streamToken = nil
        streamTokenExpiry = nil
    }

    func streamURL(for track: Track) async throws -> URL {
        let token = try await currentStreamToken()
        guard let url = mediaURL(forPath: track.streamURL, token: token, size: nil) else {
            throw APIError.transport("Could not build a stream URL for track \(track.id)")
        }
        return url
    }

    /// Ten minutes of token life, which is long enough for any single track at
    /// the bitrates this library holds, on a connection worth downloading over.
    func downloadURL(for track: Track) async throws -> URL {
        let token = try await currentStreamToken(minimumRemaining: 600)
        guard let url = mediaURL(forPath: track.streamURL, token: token, size: nil) else {
            throw APIError.transport("Could not build a stream URL for track \(track.id)")
        }
        return url
    }

    func artworkURL(albumID: Int, size: ArtSize) async -> URL? {
        guard let token = try? await currentStreamToken() else { return nil }
        return mediaURL(forPath: "/api/v1/albums/\(albumID)/art", token: token, size: size)
    }

    func artworkURL(path: String?, size: ArtSize) async -> URL? {
        guard let path, !path.isEmpty else { return nil }
        // Provider artwork (search results) is an absolute third-party URL and
        // takes no myTunes token.
        if path.hasPrefix("http://") || path.hasPrefix("https://") {
            return URL(string: path)
        }
        guard let token = try? await currentStreamToken() else { return nil }
        return mediaURL(forPath: path, token: token, size: size)
    }

    /// Media paths in the contract are server-root relative (they already carry
    /// `/api/v1`), so they hang off the server URL rather than the API base.
    private func mediaURL(forPath path: String, token: String, size: ArtSize?) -> URL? {
        guard var components = URLComponents(
            url: serverURL.appending(path: path.hasPrefix("/") ? String(path.dropFirst()) : path),
            resolvingAgainstBaseURL: false
        ) else { return nil }
        var query = components.queryItems ?? []
        query.append(URLQueryItem(name: "token", value: token))
        if let size { query.append(URLQueryItem(name: "size", value: size.rawValue)) }
        components.queryItems = query
        return components.url
    }

    private func paging(_ limit: Int, _ offset: Int) -> [URLQueryItem] {
        [
            URLQueryItem(name: "limit", value: String(limit)),
            URLQueryItem(name: "offset", value: String(offset)),
        ]
    }
}

// MARK: - Date handling

/// RFC 3339 timestamps, with and without fractional seconds. `ISO8601DateFormatter`
/// is not `Sendable`, so we use the value-type format styles instead.
enum RFC3339 {
    private static let withFraction = Date.ISO8601FormatStyle(includingFractionalSeconds: true)
    private static let plain = Date.ISO8601FormatStyle()

    static func date(from string: String) -> Date? {
        if let date = try? withFraction.parse(string) { return date }
        return try? plain.parse(string)
    }

    static func string(from date: Date) -> String {
        withFraction.format(date)
    }
}
