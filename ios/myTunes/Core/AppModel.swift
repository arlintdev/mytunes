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
            let client = APIClient(serverURL: stored)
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
        if isDemoMode, serverURL == nil {
            // Demo build or no server configured: show the login screen.
            phase = .signedOut
            return
        }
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

    /// Centralised handling for an error that means the session is gone.
    func handle(_ error: any Error) {
        guard let apiError = error as? APIError else { return }
        if case .sessionExpired = apiError {
            banner = "Your session expired. Please sign in again."
            Task { await signOut() }
        }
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
