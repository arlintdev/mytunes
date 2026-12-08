//
//  RootView.swift
//  myTunes
//
//  Phase switch, the tab bar, and the mini player docked above it.
//

import SwiftUI

struct RootView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.scenePhase) private var scenePhase

    var body: some View {
        ZStack {
            Theme.background.ignoresSafeArea()
            switch app.phase {
            case .launching:
                LaunchView()
            case .locked:
                LockView()
                    .transition(.opacity)
            case .signedOut:
                LoginView()
                    .transition(.opacity)
            case .signedIn:
                SignedInView()
                    .transition(.opacity)
            }
        }
        .animation(.easeInOut(duration: 0.25), value: app.phase)
        .task { await app.start() }
        // The provider list is re-read on resume as well as after login: the
        // server's configuration can change while the app is backgrounded, and
        // the app's own shape follows from it.
        .onChange(of: scenePhase) { _, phase in
            // A video nobody can see is data spent for nothing: in the
            // background the song carries on as audio.
            app.player.isInForeground = phase != .background
            guard phase == .active else { return }
            Task { await app.applicationDidBecomeActive() }
            // Anything that changed while the app was away shows up now, not
            // up to 15 seconds after the person is already looking at it.
            app.live.checkNow()
        }
    }
}

private struct LaunchView: View {
    var body: some View {
        VStack(spacing: 20) {
            Image(systemName: "music.note.list")
                .font(.system(size: 54, weight: .semibold))
                .foregroundStyle(Theme.accentGradient)
            ProgressView()
                .tint(Theme.secondaryText)
        }
        .accessibilityLabel("Starting myTunes")
    }
}

// MARK: - Signed in

struct SignedInView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.horizontalSizeClass) private var horizontalSizeClass
    // Home is where the app opens (docs/API.md §19.8).
    @State private var selection: TabIdentifier = .home
    @State private var showingNowPlaying = false
    @State private var showingDevices = false
    // Held here so a rebuild of the tab tree (which happens once, when the
    // mini player first appears) does not throw away where the user was.
    @State private var homePath = NavigationPath()
    @State private var libraryPath = NavigationPath()
    @State private var searchPath = NavigationPath()
    @State private var wantedPath = NavigationPath()
    @State private var playlistsPath = NavigationPath()
    @State private var queuePath = NavigationPath()

    enum TabIdentifier: Hashable {
        case home, library, search, wanted, playlists, queue
    }

    /// The queue is a tab only when there is a queue, and room for it.
    ///
    /// Same rule as Wanted above: when there is nothing to show,
    /// the tab is **not constructed** rather than hidden or disabled. An empty
    /// Queue tab would be a permanent extra item in the bottom bar whose only
    /// content is the words "nothing queued".
    ///
    /// Room: an iPhone tab bar holds five before iOS folds the rest into a
    /// More tab, and Home, Library, Search, Wanted and Playlists are already
    /// five. There the queue stays where it also always is — the Now Playing
    /// screen's queue sheet — rather than pushing Playlists behind "More".
    /// A regular-width iPad has room, and a server without Wanted leaves it.
    private var hasQueue: Bool {
        guard !app.player.queue.isEmpty else { return false }
        return horizontalSizeClass == .regular || !app.canSearch
    }

    var body: some View {
        TabView(selection: $selection) {
            Tab("Home", systemImage: "house", value: TabIdentifier.home) {
                HomeView(path: $homePath, openWanted: { selection = .wanted })
            }
            Tab("Library", systemImage: "square.stack", value: TabIdentifier.library) {
                LibraryView(path: $libraryPath)
            }
            // Search searches the library on every server; on one with a
            // provider that can search it also finds something new.
            Tab("Search", systemImage: "magnifyingglass", value: TabIdentifier.search) {
                SearchView(path: $searchPath)
            }
            // Wanting exists only because some provider on this server can
            // search. With none that can, this tab is never constructed — not
            // hidden, not disabled, not present. A myTunes server with no
            // providers is a personal media server and its client, and this is
            // the app being exactly that: a complete library browser and player
            // with nothing missing from it.
            //
            // Nothing here names a provider or asks which one it is; the only
            // question is whether any of them reported `search`.
            if app.canSearch {
                Tab("Wanted", systemImage: "arrow.down.circle", value: TabIdentifier.wanted) {
                    WantedView(path: $wantedPath)
                }
            }
            Tab("Playlists", systemImage: "music.note.list", value: TabIdentifier.playlists) {
                PlaylistsView(path: $playlistsPath)
            }
            if hasQueue {
                Tab("Queue", systemImage: "list.bullet", value: TabIdentifier.queue) {
                    QueueTabView(path: $queuePath)
                }
            }
        }
        // A tab going away while the app is open must not leave the user
        // staring at one that no longer exists. The queue empties far more
        // often than a provider disappears — it happens every time playback
        // runs out — so this is the common case, not the defensive one.
        .onChange(of: app.canSearch) { _, canSearch in
            if !canSearch, selection == .wanted {
                selection = .home
            }
        }
        .onChange(of: hasQueue) { _, queued in
            if !queued, selection == .queue {
                selection = .home
                // The path goes too: a destination pushed from the queue is
                // reachable from Library, but coming back to a stack that was
                // built under a tab that no longer exists is not a state
                // worth keeping.
                queuePath = NavigationPath()
            }
        }
        // An accessory with empty content still draws its glass capsule, so
        // the modifier itself is applied conditionally. That changes the
        // TabView's identity when playback first starts, which is why the
        // navigation paths above and the view models on AppModel live outside
        // this subtree.
        .modifier(MiniPlayerAccessory(
            isActive: app.player.currentTrack != nil || app.handoff.playingElsewhere != nil,
            expand: { showingNowPlaying = true },
            showDevices: { showingDevices = true }
        ))
        .sheet(isPresented: $showingDevices) { DevicesSheet() }
        .sheet(isPresented: $showingNowPlaying) {
            NowPlayingView()
        }
        .overlay(alignment: .top) {
            if let banner = app.banner {
                BannerView(message: banner) { app.banner = nil }
            } else if let notice = app.notice {
                BannerView(message: notice, style: .info) { app.notice = nil }
                    .task(id: notice) {
                        try? await Task.sleep(for: .seconds(4))
                        if app.notice == notice { withAnimation { app.notice = nil } }
                    }
            }
        }
        // Started here rather than in AppModel because this view exists only
        // while signed in, which is exactly the lifetime the heartbeat should
        // have: there is no device to report before a session and none after
        // one. `.task` cancels on disappear, so signing out stops it.
        .task {
            app.handoff.start()
            app.live.start()
        }
        // Reported immediately on the transitions that matter, not just on the
        // loop's rhythm. Waiting up to five seconds to report a track change
        // means another device offering to take over the previous song.
        .onChange(of: app.player.currentTrack?.id) { _, _ in app.handoff.reportNow() }
        .onChange(of: app.player.isPlaying) { _, _ in app.handoff.reportNow() }
    }
}

// MARK: - Mini player accessory

private struct MiniPlayerAccessory: ViewModifier {
    let isActive: Bool
    let expand: () -> Void
    let showDevices: () -> Void

    func body(content: Content) -> some View {
        // From iOS 26.1 the accessory can be switched on and off in place, so
        // the TabView keeps its identity when playback starts. Rebuilding it
        // (the 26.0 path below) keeps the navigation paths, which live outside
        // it, but resets every screen's own state: an album page you pressed
        // Play on flashed its placeholder artwork and reloaded. `#available`
        // is decided once per launch, so this branch never changes identity.
        if #available(iOS 26.1, *) {
            content.tabViewBottomAccessory(isEnabled: isActive) {
                MiniPlayerView(expand: expand, showDevices: showDevices)
            }
        } else if isActive {
            content.tabViewBottomAccessory { MiniPlayerView(expand: expand, showDevices: showDevices) }
        } else {
            content
        }
    }
}

// MARK: - Banner

struct BannerView: View {
    enum Style { case error, info }

    let message: String
    var style: Style = .error
    let dismiss: () -> Void

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Image(systemName: style == .error ? "exclamationmark.circle.fill" : "info.circle.fill")
                .foregroundStyle(style == .error ? Theme.accent : Theme.secondaryText)
            Text(message)
                .font(.footnote)
                .foregroundStyle(Theme.primaryText)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
            Button("Dismiss", systemImage: "xmark") { dismiss() }
                .labelStyle(.iconOnly)
                .buttonStyle(.plain)
                .foregroundStyle(Theme.secondaryText)
                .accessibilityLabel("Dismiss message")
        }
        .padding(12)
        .background(Theme.surfaceRaised, in: .rect(cornerRadius: 14))
        .overlay(RoundedRectangle(cornerRadius: 14).stroke(Theme.hairline))
        .padding(.horizontal, 16)
        .shadow(color: .black.opacity(0.4), radius: 12, y: 6)
        .transition(.move(edge: .top).combined(with: .opacity))
    }
}
