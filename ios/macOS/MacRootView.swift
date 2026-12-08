//
//  MacRootView.swift
//  myTunes for Mac
//
//  The phase switch, and the sidebar that replaces the phone's tab bar.
//
//  This is the Mac counterpart of `RootView`: same four phases, same
//  `AppModel`, same screens inside. It is a separate view rather than a branch
//  inside `RootView` because the two differ in exactly the place a tab bar and
//  a sidebar differ, and nowhere else — sharing a single root would mean a
//  conditional around every piece of chrome, which is how a shared view layer
//  turns into two view layers in one file.
//

import OSLog
import SwiftUI

private let windowLog = Logger(subsystem: "dev.notdone.mytunes", category: "window")

struct MacRootView: View {
    @Environment(AppModel.self) private var app
    /// macOS's answer to `scenePhase`: whether this window is the key window,
    /// merely active, or in the background.
    @Environment(\.controlActiveState) private var activeState

    var body: some View {
        ZStack {
            Theme.background.ignoresSafeArea()
            switch app.phase {
            case .launching:
                MacLaunchView()
            case .locked:
                LockView()
                    .transition(.opacity)
            case .signedOut:
                LoginView()
                    .transition(.opacity)
            case .signedIn:
                MacLibraryView()
                    .transition(.opacity)
            }
        }
        .animation(.easeInOut(duration: 0.25), value: app.phase)
        .task { await app.start() }
        // The heartbeat, for as long as this window is up. On iOS this hangs
        // off the signed-in view; the Mac has one window that is the app.
        .task { app.handoff.start() }
        .task { app.live.start() }
        .onChange(of: app.player.currentTrack?.id) { _, _ in app.handoff.reportNow() }
        .onChange(of: app.player.isPlaying) { _, _ in app.handoff.reportNow() }
        // The phone re-reads the provider list when the app returns to the
        // foreground, because the server's configuration — and so this app's
        // own shape — can change while it is away. A Mac window is "away" when
        // it is not the active app, so the same read hangs off the same idea.
        .onChange(of: activeState) { _, state in
            guard state == .key else { return }
            Task { await app.applicationDidBecomeActive() }
            app.live.checkNow()
        }
    }
}

// MARK: - Launching

private struct MacLaunchView: View {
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

/// Sidebar, detail, and the playback bar across the bottom.
struct MacLibraryView: View {
    @Environment(AppModel.self) private var app
    @Environment(MacMainWindowState.self) private var windowState
    /// This window, for its full screen.
    @State private var window: NSWindow?
    @State private var isFullScreen = false
    /// Set between asking the window to leave full screen and it having left,
    /// so two callers asking at once do not toggle it straight back in.
    @State private var leavingFullScreen = false
    /// Esc, caught for the whole window rather than whichever view has focus.
    @State private var escapeMonitor: Any?

    // Home is where the app opens (docs/API.md §19.8).
    @State private var selection: AppSection? = .home
    // Held here, outside the detail column, so switching sections and coming
    // back lands where the user left off — the same reason `SignedInView` holds
    // them outside its tabs.
    @State private var homePath = NavigationPath()
    @State private var libraryPath = NavigationPath()
    @State private var searchPath = NavigationPath()
    @State private var wantedPath = NavigationPath()
    @State private var playlistsPath = NavigationPath()

    /// Which sections exist right now.
    ///
    /// The same rule the tab bar uses, from the same place: Search and
    /// Wanted only once some provider on this server has reported that it
    /// can search, and Queue only once there is a queue. A section that is not
    /// in this list is not built — there is no disabled row, and no row that
    /// leads to an empty screen.
    private var sections: [AppSection] {
        AppSection.available(
            for: AppSection.Conditions(
                canSearch: app.canSearch,
                hasQueue: !app.player.queue.isEmpty
            )
        )
    }

    private var player: PlayerEngine { app.player }

    /// Now Playing has the window, and there is something playing to show.
    private var showingNowPlaying: Bool {
        windowState.showingNowPlaying && player.currentTrack != nil
    }

    /// The video has the window (or the screen) to itself.
    private var showingBigVideo: Bool {
        showingNowPlaying && player.isPlayingVideo && (isFullScreen || windowState.videoFillsWindow)
    }

    var body: some View {
        Group {
            if showingBigVideo {
                bigVideo
            } else {
                windowContent
            }
        }
        .background(WindowReader(window: $window).frame(width: 0, height: 0))
        .onReceive(NotificationCenter.default.publisher(for: NSWindow.didEnterFullScreenNotification)) { note in
            if (note.object as? NSWindow) === window { isFullScreen = true }
        }
        .onReceive(NotificationCenter.default.publisher(for: NSWindow.didExitFullScreenNotification)) { note in
            if (note.object as? NSWindow) === window {
                isFullScreen = false
                leavingFullScreen = false
            }
        }
        // Esc leaves full screen, and then Now Playing. Caught for the whole
        // window: a key handler on a view only hears it while that view has
        // focus, which a video that was just clicked does not reliably have.
        .onAppear(perform: installEscapeMonitor)
        // Back to audio while the window is full screen for the video — Audio
        // Only, a song with no video, the network changing: a full-screen
        // window of album art is not what anyone asked for. Watched here, not
        // in the full-screen view, which is gone by the time this changes.
        .onChange(of: player.isPlayingVideo) { _, playing in
            guard !playing else { return }
            windowState.videoFillsWindow = false
            if showingNowPlaying { exitFullScreen() }
        }
        .onChange(of: showingNowPlaying) { _, showing in
            if !showing { windowState.videoFillsWindow = false }
        }
        .onDisappear {
            if let escapeMonitor { NSEvent.removeMonitor(escapeMonitor) }
            escapeMonitor = nil
        }
        // Nothing playing, nothing to show: back to the library.
        .onChange(of: player.currentTrack == nil) { _, stopped in
            if stopped { windowState.showingNowPlaying = false }
        }
        .overlay(alignment: .top) {
            if let banner = app.banner {
                MacBanner(message: banner) { app.banner = nil }
                    .padding(.top, 8)
            } else if let notice = app.notice {
                MacBanner(message: notice, isError: false) { app.notice = nil }
                    .padding(.top, 8)
                    .task(id: notice) {
                        try? await Task.sleep(for: .seconds(4))
                        if app.notice == notice { withAnimation { app.notice = nil } }
                    }
            }
        }
        .animation(.easeInOut(duration: 0.2), value: app.handoff.playingElsewhere?.deviceID)
        .animation(.easeInOut(duration: 0.2), value: app.player.currentTrack?.id)
        // A section can stop existing under the user: a provider is turned off
        // at the server, or the queue is cleared. Selection has to come back to
        // somewhere that exists, or the detail column is showing a section the
        // sidebar no longer lists.
        // Picking a section is asking for the library.
        .onChange(of: selection) { _, _ in windowState.showingNowPlaying = false }
        .onChange(of: sections) { _, available in
            if let selection, !available.contains(selection) {
                self.selection = .home
            }
        }
    }

    private func enterFullScreen() {
        guard let window, !isFullScreen else { return }
        window.collectionBehavior.remove([.fullScreenNone, .fullScreenAuxiliary])
        window.collectionBehavior.insert(.fullScreenPrimary)
        window.toggleFullScreen(nil)
    }

    /// Out of the big video by one step: full screen goes back to whatever
    /// it came from (the filled window or Now Playing), the filled window
    /// back to Now Playing.
    private func leaveBigVideo() {
        if isFullScreen {
            exitFullScreen()
        } else {
            windowState.videoFillsWindow = false
        }
    }

    private func exitFullScreen() {
        windowLog.notice("Leave full screen: window \(window == nil ? "missing" : "known", privacy: .public), full screen \(window?.styleMask.contains(.fullScreen) == true, privacy: .public), tracked \(isFullScreen, privacy: .public), already leaving \(leavingFullScreen, privacy: .public)")
        guard let window, window.styleMask.contains(.fullScreen), !leavingFullScreen else { return }
        leavingFullScreen = true
        window.toggleFullScreen(nil)
        // Should the window refuse, Esc must not be ignored from then on.
        Task {
            try? await Task.sleep(for: .seconds(2))
            leavingFullScreen = false
        }
    }

    private func installEscapeMonitor() {
        guard escapeMonitor == nil else { return }
        escapeMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { event in
            // 53 is Esc. Anything else, or Esc in another window (Settings,
            // Devices) or while typing in a field, goes on as usual.
            guard event.keyCode == 53, let window, event.window === window,
                  !(window.firstResponder is NSTextView) else { return event }
            // One step back each time: full screen, the filled window, Now
            // Playing, the library.
            if window.styleMask.contains(.fullScreen) {
                exitFullScreen()
                return nil
            }
            if windowState.videoFillsWindow, showingNowPlaying, player.isPlayingVideo {
                windowState.videoFillsWindow = false
                return nil
            }
            if showingNowPlaying {
                windowState.showingNowPlaying = false
                return nil
            }
            return event
        }
    }

    /// The window — or, full screen, the whole display — given to the video
    /// alone: no sidebar, no playback bar, the controls over the picture.
    private var bigVideo: some View {
        let goFullScreen: (() -> Void)? = isFullScreen ? nil : { enterFullScreen() }
        return VideoFullScreenView(
            close: { leaveBigVideo() },
            enterFullScreen: goFullScreen
        )
    }

    /// The library, or Now Playing in its place, over the playback bar.
    private var windowContent: some View {
        VStack(spacing: 0) {
            ZStack {
                NavigationSplitView {
                    sidebar
                } detail: {
                    detail
                        .navigationSplitViewColumnWidth(min: 520, ideal: 900)
                }
                // Kept underneath rather than taken down, so the library
                // comes back where it was left — the album still open, the
                // list still scrolled.
                .opacity(showingNowPlaying ? 0 : 1)
                .allowsHitTesting(!showingNowPlaying)
                .accessibilityHidden(showingNowPlaying)

                if showingNowPlaying {
                    MacNowPlayingView(
                        close: { windowState.showingNowPlaying = false },
                        fillWindow: { windowState.videoFillsWindow = true },
                        enterFullScreen: enterFullScreen
                    )
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                }
            }
            .animation(.easeInOut(duration: 0.25), value: showingNowPlaying)

            if app.player.currentTrack != nil || app.handoff.playingElsewhere != nil {
                Divider().overlay(Theme.hairline)
                MacPlaybackBar { windowState.showingNowPlaying.toggle() }
            }
        }
    }

    // MARK: Sidebar

    private var sidebar: some View {
        List(selection: $selection) {
            // `ForEach` over what exists, never a fixed list of rows: this is
            // the tab-bar rule, drawn sideways.
            //
            // `id: \.self` rather than the `Identifiable` conformance on
            // purpose. A `List`'s selection is typed by the row identity, and
            // `AppSection.id` is a `String`; with the default identity the
            // rows would be identified by string while this binding is an
            // `AppSection?`, and selection would silently never take — the
            // rows highlight on hover and clicking one does nothing.
            ForEach(sections, id: \.self) { section in
                Label(section.title, systemImage: section.systemImage)
                    .tag(section)
                    .badge(badge(for: section))
            }
        }
        // A real source list, so it gets the sidebar's own styling and — the
        // part that matters for a keyboard — up and down arrows move between
        // sections without a click.
        .listStyle(.sidebar)
        .navigationSplitViewColumnWidth(min: 184, ideal: 208, max: 280)
        .navigationTitle("myTunes")
        .accessibilityLabel("Sections")
    }

    /// The queue's length, where there is one. Nothing else carries a count.
    private func badge(for section: AppSection) -> Int {
        switch section {
        case .queue: app.player.queue.count
        default: 0
        }
    }

    // MARK: Detail

    @ViewBuilder
    private var detail: some View {
        // Every one of these is the phone's screen, unchanged, with its own
        // navigation stack for drilling into an album or an artist.
        switch selection ?? .home {
        case .home:
            HomeView(path: $homePath, openWanted: { selection = .wanted })
        case .library:
            LibraryView(path: $libraryPath)
        case .search:
            SearchView(path: $searchPath)
        case .wanted:
            WantedView(path: $wantedPath)
        case .playlists:
            PlaylistsView(path: $playlistsPath)
        case .queue:
            MacQueueView()
        }
    }
}

// MARK: - Banner

/// The app-level message, over the window rather than under a status bar.
private struct MacBanner: View {
    let message: String
    var isError = true
    let dismiss: () -> Void

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Image(systemName: isError ? "exclamationmark.circle.fill" : "info.circle.fill")
                .foregroundStyle(isError ? Theme.accent : Theme.secondaryText)
            Text(message)
                .font(.callout)
                .foregroundStyle(Theme.primaryText)
                .fixedSize(horizontal: false, vertical: true)
            Button("Dismiss", systemImage: "xmark") { dismiss() }
                .labelStyle(.iconOnly)
                .buttonStyle(.plain)
                .foregroundStyle(Theme.secondaryText)
                .accessibilityLabel("Dismiss message")
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(Theme.surfaceRaised, in: .rect(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.hairline))
        .shadow(color: .black.opacity(0.45), radius: 14, y: 6)
        .frame(maxWidth: 520)
        .transition(.move(edge: .top).combined(with: .opacity))
    }
}
