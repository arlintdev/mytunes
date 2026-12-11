//
//  AppModel.swift
//  myTunes
//
//  Owns which API implementation is live, the signed-in user, and the player.
//  Everything in the view layer reaches dependencies through this one object.
//

import Foundation
import Observation
import OSLog
import SwiftUI

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "app")

@MainActor
@Observable
final class AppModel {

    enum Phase: Equatable {
        /// Deciding whether a stored session is still good.
        case launching
        /// There is a stored session, but the Keychain will not hand it over
        /// until the device owner has been verified.
        case locked
        /// No server URL, or no valid session.
        case signedOut
        case signedIn(User)
    }

    // MARK: Published state

    private(set) var phase: Phase = .launching
    private(set) var api: any MyTunesAPI
    private(set) var isDemoMode: Bool
    private(set) var serverURL: URL?
    private(set) var health: Health?

    /// What this server can acquire, straight from `GET /providers`, cached
    /// for the session. It is the app's only knowledge of providers, and the
    /// whole of its basis for deciding which UI exists — see docs/PLUGINS.md
    /// and `Providers.swift`.
    private(set) var providers: [ProviderInfo] = []
    /// When the list was last read, so a resume that follows launch by a
    /// second does not fetch it twice.
    private var providersReadAt: Date?

    let player: PlayerEngine

    /// Settings › Music Videos, and whether the network allows one now.
    let videoPolicy = VideoPolicy()
    /// Whether this account may ask the server for music videos, from
    /// `GET /providers`. Watching one already there needs nothing.
    private(set) var canRequestVideos = false

    /// The catalogs that are on, from `GET /catalogs` (docs/API.md §20.1).
    /// Empty — a server without them, or a child's account — means the app
    /// shows nothing from §20.
    private(set) var catalogList: CatalogList = .none

    /// Keeps this device in step with the user's others: the "listening on"
    /// indicator, and moving playback between them. Not load-bearing — every
    /// call it makes can fail without affecting playback. See PlaybackSync.
    let handoff: PlaybackSync

    /// Reloads lists that changed somewhere else. See LiveUpdates.
    let live: LiveUpdates
    /// Offline copies of favourites. Owned here because it outlives every
    /// view: a download has to keep going while the user is somewhere else in
    /// the app, or in another app entirely.
    let offline: OfflineManager
    /// Session-scoped view models. Held here rather than in each tab so the
    /// library is fetched once per session, and so nothing is re-fetched when
    /// SwiftUI rebuilds the tab tree.
    private(set) var tabs: TabViewModels

    /// Last error worth showing at the app level (e.g. a session that expired
    /// while the app was backgrounded).
    var banner: String?

    /// News rather than trouble: something the person asked for has started
    /// (a music video is being looked for). Shown like `banner`, with an
    /// information icon, and cleared by itself after a few seconds.
    var notice: String?

    /// What the device can verify the owner with, re-read whenever it matters
    /// because the user can enrol a face while the app is running.
    private(set) var biometrics: BiometricLock.Availability = .unavailable
    /// Mirrors the stored preference so SwiftUI can bind to it.
    private(set) var isBiometricUnlockEnabled = BiometricLock.isEnabled
    /// Shown on the lock screen when an unlock attempt did not work out.
    private(set) var unlockMessage: String?

    /// Guards the sign-out that a revoked refresh chain triggers, so N requests
    /// waiting on one failed refresh produce one sign-out.
    private var isHandlingExpiry = false

    // MARK: Init

    init() {
        let launchWantsMock = Self.launchArgumentsRequestMock()
        #if MOCK_API
        let compiledForMock = true
        #else
        let compiledForMock = false
        #endif

        // Resolved first, then handed to everything that needs it, so the
        // player, the offline store and the view models cannot disagree about
        // which client is live.
        let client: any MyTunesAPI
        let demo: Bool
        let server: URL?

        if launchWantsMock || compiledForMock {
            client = MockAPIClient(autoSignIn: false)
            demo = true
            server = nil
            log.notice("Launched in demo mode (mock API)")
        } else if let stored = ServerSettings.serverURL {
            // With biometric unlock on, the client starts with no credentials
            // at all: the only way to them is through a satisfied LAContext.
            client = APIClient(
                serverURL: stored,
                loadCredentialsEagerly: !BiometricLock.isEnabled
            )
            demo = false
            server = stored
        } else {
            // No server yet: park a mock behind the protocol so nothing is
            // optional downstream. The login screen is what the user sees.
            client = MockAPIClient(autoSignIn: false)
            demo = true
            server = nil
        }

        api = client
        isDemoMode = demo
        serverURL = server
        let offline = OfflineManager(api: client)
        self.offline = offline
        let engine = PlayerEngine(api: client)
        player = engine
        handoff = PlaybackSync(api: client, player: engine)
        live = LiveUpdates(api: client)
        tabs = TabViewModels(api: client, offline: offline)
        live.onChange = { [weak self] area in self?.reloadAfterRemoteChange(area) }
        engine.videoAllowed = videoPolicy.allowed
        videoPolicy.onChange = { [weak engine] allowed in engine?.videoAllowed = allowed }
    }

    private static func launchArgumentsRequestMock() -> Bool {
        let info = ProcessInfo.processInfo
        if info.arguments.contains("-UseMockAPI") || info.arguments.contains("--mock") { return true }
        if UserDefaults.standard.string(forKey: "UseMockAPI")?.lowercased() == "yes" { return true }
        if let env = info.environment["MYTUNES_MOCK"], env == "1" || env.lowercased() == "true" {
            return true
        }
        return false
    }

    // MARK: - Session lifecycle

    /// Called once on appear. Restores a Keychain session if there is one.
    func start() async {
        biometrics = BiometricLock.availability()
        isBiometricUnlockEnabled = BiometricLock.isEnabled
        await installSessionExpiryHandler()

        if isDemoMode, serverURL == nil {
            // Demo build or no server configured: show the login screen.
            phase = .signedOut
            return
        }
        if isBiometricUnlockEnabled, let serverURL, KeychainStore().hasItem(for: serverURL) {
            // Do not even try `/me`: there is nothing to authenticate with
            // until the Keychain has been persuaded to part with the tokens.
            phase = .locked
            return
        }
        await restore()
    }

    /// One sign-out per revocation, no matter how many requests were in flight
    /// when the refresh was rejected.
    private func installSessionExpiryHandler() async {
        await api.setSessionExpiredHandler { [weak self] in
            Task { @MainActor in self?.sessionDidExpire() }
        }
    }

    private func sessionDidExpire() {
        guard !isHandlingExpiry else { return }
        isHandlingExpiry = true
        log.notice("Session revoked by the server; signing out once")
        banner = "Your session expired. Please sign in again."
        Task {
            await signOut()
            isHandlingExpiry = false
        }
    }

    private func restore() async {
        do {
            if let user = try await api.restoreSession() {
                phase = .signedIn(user)
                await refreshServerState()
            } else {
                phase = .signedOut
            }
        } catch let error as APIError where error.isUnauthorized {
            log.notice("Stored session rejected; signing out")
            phase = .signedOut
        } catch {
            // Server unreachable but we have credentials: let the user in
            // offline rather than bouncing them to a login form they cannot
            // complete.
            if let user = await api.currentUser() {
                phase = .signedIn(user)
                banner = "Could not reach \(serverURL?.host() ?? "the server"). Showing the last known library."
            } else {
                phase = .signedOut
            }
        }
    }

    // MARK: - Biometric unlock

    /// Called by the lock screen. Verifies the device owner, reads the
    /// protected Keychain item with that same evaluation, and restores.
    func unlock() async {
        guard let serverURL else {
            phase = .signedOut
            return
        }
        unlockMessage = nil
        let outcome = await BiometricLock.unlockCredentials(
            from: KeychainStore(),
            serverURL: serverURL
        )
        switch outcome {
        case .unlocked(let credentials):
            await api.adoptUnlocked(credentials)
            phase = .launching
            await restore()
        case .nothingStored:
            // Nothing to unlock after all: the password form is the way in.
            unlockMessage = nil
            phase = .signedOut
        case .cancelled:
            // The user chose the password instead of a fingerprint.
            phase = .signedOut
        case .failed(let message):
            // Biometrics and passcode both unavailable or refused: fall all
            // the way back to typing the password.
            unlockMessage = message
            biometrics = BiometricLock.availability()
            if biometrics == .unavailable {
                BiometricLock.isEnabled = false
                isBiometricUnlockEnabled = false
                phase = .signedOut
            }
        }
    }

    /// The settings toggle. Turning it on re-writes the existing Keychain item
    /// behind an access control; turning it off re-writes it without one. No
    /// new secret is stored either way.
    func setBiometricUnlock(_ enabled: Bool) async {
        biometrics = BiometricLock.availability()
        if enabled, biometrics == .unavailable {
            banner = "This \(Platform.deviceName) has no biometrics and no "
                + "\(BiometricLock.Availability.fallbackName) set up."
            isBiometricUnlockEnabled = false
            BiometricLock.isEnabled = false
            return
        }
        BiometricLock.isEnabled = enabled
        isBiometricUnlockEnabled = enabled
        let rewritten = await api.setBiometricProtection(enabled)
        if !rewritten, !isDemoMode {
            // No stored item yet (or the write failed); the preference still
            // applies to the next save, so this is not an error worth a banner
            // unless we are signed in and expected an item to be there.
            log.notice("No credential item to re-protect yet")
        }
    }

    /// Re-reads what the device can verify with. Cheap, and worth doing
    /// whenever the setting is on screen: the user can go and enrol a face in
    /// iOS Settings and come straight back.
    func refreshBiometricAvailability() {
        biometrics = BiometricLock.availability()
        isBiometricUnlockEnabled = BiometricLock.isEnabled
    }

    /// Puts the app back behind the lock without signing out.
    func lockNow() {
        guard isBiometricUnlockEnabled, !isDemoMode, serverURL != nil else { return }
        phase = .locked
    }

    /// Points the app at `server` and signs in. Persists the URL only once the
    /// credentials are known good.
    func signIn(server: String, username: String, password: String) async throws {
        guard let url = ServerSettings.normalise(server) else {
            throw APIError.transport("“\(server)” is not a server address this app understands.")
        }
        let client = APIClient(serverURL: url)
        let user = try await client.login(username: username, password: password)
        await adopt(client, at: url, as: user)
    }

    /// How a server can be signed in to, for the sign-in screen's buttons.
    ///
    /// Nil when the address does not parse or the server cannot be reached —
    /// which the sign-in screen treats as "password only", the one method
    /// every myTunes server supports. A server that cannot be reached will
    /// say so properly when the person taps Sign In.
    static func authMethods(forServer server: String) async -> AuthMethods? {
        guard let url = ServerSettings.normalise(server) else { return nil }
        return try? await APIClient(serverURL: url).authMethods()
    }

    /// The address the OIDC start URL is built from, or nil if `server` does
    /// not parse.
    static func serverURL(for server: String) -> URL? {
        ServerSettings.normalise(server)
    }

    /// Finishes signing in through an OIDC provider.
    ///
    /// `callback` is where the authentication browser came back to; `pkce` is
    /// the pair generated for this one attempt, whose verifier is what makes
    /// the one-time code in the callback usable.
    func completeOIDCSignIn(server url: URL, callback: URL, pkce: OIDCSignIn.PKCE) async throws {
        switch OIDCSignIn.outcome(of: callback) {
        case .cancelled:
            throw CancellationError()
        case .failed(_, let message):
            throw APIError.transport(message)
        case .code(let code):
            let client = APIClient(serverURL: url)
            let user = try await client.exchangeOIDC(code: code, verifier: pkce.verifier)
            await adopt(client, at: url, as: user)
        }
    }

    /// Everything that happens once a client holds a good session, however it
    /// got one. Password and OIDC sign-in both end here, so there is one place
    /// that decides what "signed in" means — and nothing a second path could
    /// forget to point at the new client.
    private func adopt(_ client: APIClient, at url: URL, as user: User) async {
        ServerSettings.serverURL = url
        serverURL = url
        isDemoMode = false
        api = client
        tabs = TabViewModels(api: client, offline: offline)
        player.replaceAPI(client)
        offline.replaceAPI(client)
        handoff.replaceAPI(client)
        live.replaceAPI(client)
        isHandlingExpiry = false
        await installSessionExpiryHandler()
        // Honour an already-on preference for the item login just wrote.
        if BiometricLock.isEnabled {
            await client.setBiometricProtection(true)
        }
        phase = .signedIn(user)
        await refreshServerState()
    }

    /// Enters demo mode from the login screen, so the app is explorable with no
    /// backend at all.
    func enterDemoMode() async {
        let mock = MockAPIClient(autoSignIn: true)
        api = mock
        isDemoMode = true
        serverURL = nil
        tabs = TabViewModels(api: mock, offline: offline)
        player.replaceAPI(mock)
        offline.replaceAPI(mock)
        handoff.replaceAPI(mock)
        live.replaceAPI(mock)
        phase = .signedIn(User(id: 1, username: "demo", displayName: "Demo", isAdmin: true))
        await refreshServerState()
    }

    /// Deletes the signed-in account on the server, then leaves exactly as
    /// signing out does. Throws, leaving everything as it was, when the server
    /// refuses — the message says why (a child account, the only admin).
    func deleteAccount() async throws {
        try await api.deleteAccount()
        await signOut()
    }

    func signOut() async {
        await player.stopAndClear()
        // Both the track ids and the bytes belong to the server being left.
        offline.purge()
        await api.logout()
        if !isDemoMode { ServerSettings.serverURL = nil }
        serverURL = nil
        health = nil
        // The next server may have an entirely different set of providers, so
        // nothing about this one survives a sign-out.
        providers = []
        providersReadAt = nil
        canRequestVideos = false
        catalogList = .none
        let mock = MockAPIClient(autoSignIn: false)
        api = mock
        isDemoMode = true
        tabs = TabViewModels(api: mock, offline: offline)
        player.replaceAPI(mock)
        offline.replaceAPI(mock)
        handoff.replaceAPI(mock)
        live.replaceAPI(mock)
        phase = .signedOut
    }

    func refreshHealth() async {
        health = try? await api.health()
    }

    // MARK: - Provider discovery

    /// Sources that can be searched. Everything the search and request UI
    /// exists for is here: if this is empty, that UI is not built at all.
    var searchSources: [ProviderInfo] {
        providers.filter(\.capabilities.search)
    }

    /// Whether this server can search for anything. False on a server with no
    /// providers, or with none that has a catalogue — in which case myTunes is
    /// a library browser and player, which is the whole product.
    var canSearch: Bool { !searchSources.isEmpty }

    /// Reads `GET /providers` and caches it.
    ///
    /// A failed read keeps the list we already had: a resume on a flaky
    /// connection must not make the search UI flicker out of existence.
    /// Nothing here can affect the library, which is the point — a dead
    /// provider, or a provider endpoint that cannot be reached at all, leaves
    /// a working library client.
    func refreshProviders() async {
        do {
            providers = try await api.providers()
            providersReadAt = Date()
            canRequestVideos = await api.canRequestVideos()
        } catch {
            log.notice("Could not read the provider list: \(error.localizedDescription, privacy: .public)")
        }
        tabs.search.updateSources(searchSources)
    }

    // MARK: - Finding new music (docs/API.md §20)

    /// Whether to show anything from §20: the Artists row in Search, the
    /// Discography button. Never for a child, whom the server refuses anyway.
    var hasCatalogs: Bool { !catalogList.catalogs.isEmpty && role != .child }

    /// Reads `GET /catalogs`. A failed read keeps what we had, as providers do.
    func refreshCatalogs() async {
        do {
            catalogList = try await api.catalogs()
        } catch {
            log.notice("Could not read the catalog list: \(error.localizedDescription, privacy: .public)")
        }
        tabs.search.searchesCatalogs = hasCatalogs
    }

    /// Settings › Find New Music, for an admin whose client can do it.
    var catalogAdmin: (any CatalogAdminAPI)? {
        guard isAdmin else { return nil }
        return api as? any CatalogAdminAPI
    }

    /// Plays a library song a catalog page pointed at, with the rest of its
    /// album after it.
    func playLibraryTrack(id: Int, albumID: Int?, title: String) async {
        do {
            if let albumID {
                let detail = try await api.album(id: albumID)
                if let index = detail.tracks.firstIndex(where: { $0.id == id }) {
                    player.play(detail.tracks, startingAt: index, source: detail.album.title, picked: true)
                    return
                }
            }
            let page = try await api.tracks(albumID: nil, artistID: nil, query: title, limit: 50, offset: 0)
            if let track = page.items.first(where: { $0.id == id }) {
                player.play(track, source: track.album, picked: true)
                return
            }
            banner = "Couldn't find “\\(title)” in the library."
        } catch {
            handle(error)
            banner = "Couldn't play “\(title)”: \((error as? LocalizedError)?.errorDescription ?? error.localizedDescription)"
        }
    }

    /// Everything the app re-reads about the server when a session begins.
    func refreshServerState() async {
        await refreshHealth()
        await refreshProviders()
        await refreshCatalogs()
        // Favourites can have changed on another device, or while this one was
        // offline, so the kept set is reconciled whenever a session begins or
        // resumes. It is a no-op unless the setting is on.
        await offline.synchronise()
    }

    /// Called when the app comes back to the foreground. The provider set is
    /// server-side configuration: enabling one there changes this app's UI
    /// here, with nothing shipped to the device.
    func applicationDidBecomeActive() async {
        guard case .signedIn = phase else { return }
        if let providersReadAt, Date().timeIntervalSince(providersReadAt) < 5 {
            // The cold-launch read just happened; this is the same event.
            return
        }
        await refreshServerState()
    }

    /// Centralised handling for an error that means the session is gone. The
    /// API client reports a revocation directly through its handler, so this is
    /// only a safety net for a `sessionExpired` that reaches a view model; it
    /// goes through the same once-only path.
    func handle(_ error: any Error) {
        guard let apiError = error as? APIError else { return }
        if case .sessionExpired = apiError { sessionDidExpire() }
    }

    // MARK: Changes made elsewhere

    /// Reloads the long-lived lists for an area that changed elsewhere. Only
    /// ones that have loaded: a screen never opened will load fresh when it
    /// is, and fetching it now would be work nobody asked for.
    private func reloadAfterRemoteChange(_ area: LiveUpdates.Area) {
        let tabs = self.tabs
        Task {
            // Home is made of the library, favourites and Wanted, so any of
            // the three moving is a reason to re-read it. Playlists are not on
            // it, so a playlist edit costs Home nothing.
            if area != .playlists, tabs.home.hasLoadedOnce { await tabs.home.refresh() }
            switch area {
            case .library, .favorites:
                if tabs.library.hasLoadedOnce { await tabs.library.reload() }
                if area == .library { await refreshPlayingVideo() }
            case .playlists:
                if tabs.playlists.hasLoadedOnce { await tabs.playlists.reload() }
            case .wanted:
                if tabs.wanted.hasLoadedOnce { await tabs.wanted.reload() }
            }
        }
    }

    // MARK: Radio (docs/API.md §22)

    /// Whether this server makes mixes, so whether to offer radio at all. A
    /// server from before §19 answers Home with a 404, and Home remembers it;
    /// until Home has been asked, assume yes — every current server does.
    var hasMixes: Bool { tabs.home.serverHasMixes }

    /// Start Radio on a song: a station that starts with it, or carries on
    /// from it when it is the one playing.
    func startRadio(on track: Track) async {
        await startRadio(.track(track.id), song: track, name: track.title)
    }

    /// An artist page's Radio button.
    func startRadio(artistID: Int, name: String) async {
        await startRadio(.artist(artistID), song: nil, name: name)
    }

    /// Starts a station (§22.1) and plays it. It keeps the queue ten songs
    /// ahead from then on; see `PlayerEngine.playRadio`.
    ///
    /// A server from before §22 has no stations, only the radio mixes of
    /// §19.3: a fixed list, which is played instead.
    private func startRadio(_ seed: RadioSeed, song track: Track?, name: String) async {
        do {
            let page = try await api.startRadio(seed)
            guard track != nil || !page.tracks.isEmpty else {
                notice = "There is not enough to make a radio for “\(name)” yet."
                return
            }
            player.playRadio(page, from: track)
        } catch let error as APIError where error.isMissingEndpoint {
            let mixID = switch seed {
            case .track(let id): Mix.trackRadioID(id)
            case .artist(let id): Mix.artistRadioID(id)
            }
            await playRadioMix(mixID, for: name)
        } catch {
            handle(error)
            banner = "Could not start the radio: \((error as? LocalizedError)?.errorDescription ?? error.localizedDescription)"
        }
    }

    /// A §19.3 radio mix, played straight away.
    private func playRadioMix(_ mixID: String, for name: String) async {
        do {
            let detail = try await api.mix(id: mixID)
            guard !detail.tracks.isEmpty else {
                notice = "There is not enough to make a radio for “\(name)” yet."
                return
            }
            player.play(detail.tracks, source: detail.mix.title)
        } catch {
            handle(error)
            banner = "Could not start the radio: \((error as? LocalizedError)?.errorDescription ?? error.localizedDescription)"
        }
    }

    // MARK: Music videos (docs/API.md §18)

    /// Asks the server for a song's music video. It is found and fetched in
    /// the background; the library fingerprint moves when it lands, and the
    /// song picks it up from there, mid-play if it is the one playing.
    func findVideo(for track: Track) async {
        do {
            let video = try await api.requestVideo(trackID: track.id)
            switch video?.status {
            case .available?:
                notice = "“\(track.title)” already has its music video."
            case .notFound?, .failed?:
                banner = video?.error ?? "No music video could be found for “\(track.title)”."
            default:
                notice = "Looking for the music video for “\(track.title)”. It will appear when it is ready."
            }
            live.checkNow()
        } catch {
            handle(error)
            banner = "Could not ask for the music video: \((error as? LocalizedError)?.errorDescription ?? error.localizedDescription)"
        }
    }

    /// The same for every song on an album.
    func findVideos(forAlbum album: Album) async {
        do {
            let started = try await api.requestAlbumVideos(albumID: album.id)
            notice = started == 0
                ? "Every song on “\(album.title)” already has its video, or is being looked for."
                : "Looking for \(started) music video\(started == 1 ? "" : "s") on “\(album.title)”."
            live.checkNow()
        } catch {
            handle(error)
            banner = "Could not ask for the music videos: \((error as? LocalizedError)?.errorDescription ?? error.localizedDescription)"
        }
    }

    /// Takes a song's video away and keeps the song.
    func removeVideo(for track: Track) async -> Bool {
        do {
            try await api.removeVideo(trackID: track.id)
        } catch {
            handle(error)
            banner = "Could not remove the music video: \((error as? LocalizedError)?.errorDescription ?? error.localizedDescription)"
            return false
        }
        var updated = track
        updated.video = nil
        player.updateVideos(from: [updated])
        live.checkNow()
        return true
    }

    /// Re-reads the playing song's album, so a video that finished while the
    /// song was queued or playing reaches the player.
    private func refreshPlayingVideo() async {
        guard let track = player.currentTrack,
              let detail = try? await api.album(id: track.albumID) else { return }
        player.updateVideos(from: detail.tracks)
    }

    // MARK: What this account may do

    /// The signed-in account's role. Read by the UI only to decide what to
    /// *offer*: the server enforces every limit, and hiding a button is
    /// courtesy, not security.
    var role: Role { currentUser?.role ?? .member }

    var isAdmin: Bool { role == .admin }

    /// Children cannot delete from the library. The server refuses it; this
    /// keeps the app from offering a button that would only be refused.
    var canDelete: Bool { role != .child }

    /// The admin-only account and sharing API, when this account is an admin
    /// and the client can do it. Nil for everyone else, which is what keeps
    /// the Family screen and every "Share with…" item out of their app.
    var familyAdmin: (any FamilyAdminAPI)? {
        guard isAdmin else { return nil }
        return api as? any FamilyAdminAPI
    }

    /// Agents connected over MCP, for Settings. Every account has its own,
    /// children included — an agent can do only what its account can.
    var agentsAPI: (any ConnectedAgentsAPI)? {
        api as? any ConnectedAgentsAPI
    }

    var currentUser: User? {
        if case .signedIn(let user) = phase { return user }
        return nil
    }

    // MARK: - Favourites

    /// Sets a track's favourite flag everywhere it is remembered: on the
    /// server, in the player's queue so Now Playing does not go stale, and in
    /// the offline library.
    ///
    /// Here rather than in a view because the offline half is the easy half to
    /// forget — favouriting *is* the gesture that means "keep this with me",
    /// so a favourite that never reached `OfflineManager` is a download that
    /// never happens — and because more than one screen now needs it.
    ///
    /// Returns whether the server accepted it, so the caller can leave the UI
    /// alone when it did not.
    @discardableResult
    func setFavorite(_ track: Track, to isFavorite: Bool) async -> Bool {
        do {
            try await api.setFavorite(trackID: track.id, favorite: isFavorite)
        } catch {
            handle(error)
            return false
        }
        player.updateFavorite(trackID: track.id, favorite: isFavorite)
        var updated = track
        updated.favorite = isFavorite
        offline.favoriteChanged(updated, isFavorite: isFavorite)
        return true
    }
}


/// The tab view models, created together so they share one API client.
@MainActor
@Observable
final class TabViewModels {
    let home: HomeViewModel
    let library: LibraryViewModel
    let search: SearchViewModel
    let wanted: WantedViewModel
    let playlists: PlaylistsViewModel

    init(api: any MyTunesAPI, offline: OfflineManager? = nil) {
        home = HomeViewModel(api: api)
        library = LibraryViewModel(api: api, offline: offline)
        search = SearchViewModel(api: api)
        wanted = WantedViewModel(api: api)
        playlists = PlaylistsViewModel(api: api)
    }
}
