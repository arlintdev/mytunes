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

    let player: PlayerEngine
    /// Session-scoped view models. Held here rather than in each tab so the
    /// library is fetched once per session, and so nothing is re-fetched when
    /// SwiftUI rebuilds the tab tree.
    private(set) var tabs: TabViewModels

    /// Last error worth showing at the app level (e.g. a session that expired
    /// while the app was backgrounded).
    var banner: String?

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

        if launchWantsMock || compiledForMock {
            let mock = MockAPIClient(autoSignIn: false)
            api = mock
            isDemoMode = true
            serverURL = nil
            player = PlayerEngine(api: mock)
            tabs = TabViewModels(api: mock)
            log.notice("Launched in demo mode (mock API)")
        } else if let stored = ServerSettings.serverURL {
            // With biometric unlock on, the client starts with no credentials
            // at all: the only way to them is through a satisfied LAContext.
            let client = APIClient(
                serverURL: stored,
                loadCredentialsEagerly: !BiometricLock.isEnabled
            )
            api = client
            isDemoMode = false
            serverURL = stored
            player = PlayerEngine(api: client)
            tabs = TabViewModels(api: client)
        } else {
            // No server yet: park a mock behind the protocol so nothing is
            // optional downstream. The login screen is what the user sees.
            let mock = MockAPIClient(autoSignIn: false)
            api = mock
            isDemoMode = true
            serverURL = nil
            player = PlayerEngine(api: mock)
            tabs = TabViewModels(api: mock)
        }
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
                await refreshHealth()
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
            banner = "This device has no Face ID, Touch ID or passcode set up."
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

        ServerSettings.serverURL = url
        serverURL = url
        isDemoMode = false
        api = client
        tabs = TabViewModels(api: client)
        player.replaceAPI(client)
        isHandlingExpiry = false
        await installSessionExpiryHandler()
        // Honour an already-on preference for the item login just wrote.
        if BiometricLock.isEnabled {
            await client.setBiometricProtection(true)
        }
        phase = .signedIn(user)
        await refreshHealth()
    }

    /// Enters demo mode from the login screen, so the app is explorable with no
    /// backend at all.
    func enterDemoMode() async {
        let mock = MockAPIClient(autoSignIn: true)
        api = mock
        isDemoMode = true
        serverURL = nil
        tabs = TabViewModels(api: mock)
        player.replaceAPI(mock)
        phase = .signedIn(User(id: 1, username: "demo", displayName: "Demo", isAdmin: true))
        await refreshHealth()
    }

    func signOut() async {
        await player.stopAndClear()
        await api.logout()
        if !isDemoMode { ServerSettings.serverURL = nil }
        serverURL = nil
        health = nil
        let mock = MockAPIClient(autoSignIn: false)
        api = mock
        isDemoMode = true
        tabs = TabViewModels(api: mock)
        player.replaceAPI(mock)
        phase = .signedOut
    }

    func refreshHealth() async {
        health = try? await api.health()
    }

    /// Centralised handling for an error that means the session is gone. The
    /// API client reports a revocation directly through its handler, so this is
    /// only a safety net for a `sessionExpired` that reaches a view model; it
    /// goes through the same once-only path.
    func handle(_ error: any Error) {
        guard let apiError = error as? APIError else { return }
        if case .sessionExpired = apiError { sessionDidExpire() }
    }

    var currentUser: User? {
        if case .signedIn(let user) = phase { return user }
        return nil
    }
}


/// The four tab view models, created together so they share one API client.
@MainActor
@Observable
final class TabViewModels {
    let library: LibraryViewModel
    let search: SearchViewModel
    let requests: RequestsViewModel
    let playlists: PlaylistsViewModel

    init(api: any MyTunesAPI) {
        library = LibraryViewModel(api: api)
        search = SearchViewModel(api: api)
        requests = RequestsViewModel(api: api)
        playlists = PlaylistsViewModel(api: api)
    }
}
