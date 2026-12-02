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

import SwiftUI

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
    @Environment(\.openWindow) private var openWindow

    @State private var selection: AppSection? = .library
    // Held here, outside the detail column, so switching sections and coming
    // back lands where the user left off — the same reason `SignedInView` holds
    // them outside its tabs.
    @State private var libraryPath = NavigationPath()
    @State private var searchPath = NavigationPath()
    @State private var requestsPath = NavigationPath()
    @State private var playlistsPath = NavigationPath()

    /// Which sections exist right now.
    ///
    /// The same rule the tab bar uses, from the same place: Search and
    /// Requests only once some provider on this server has reported that it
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

    var body: some View {
        VStack(spacing: 0) {
            NavigationSplitView {
                sidebar
            } detail: {
                detail
                    .navigationSplitViewColumnWidth(min: 520, ideal: 900)
            }

            if app.player.currentTrack != nil {
                Divider().overlay(Theme.hairline)
                MacPlaybackBar { openWindow(id: MacWindowID.nowPlaying) }
            }
        }
        .overlay(alignment: .top) {
            VStack(spacing: 8) {
                if let banner = app.banner {
                    MacBanner(message: banner) { app.banner = nil }
                }
                ListeningElsewhereBar()
                    .frame(maxWidth: 420)
            }
            .padding(.top, 8)
            .animation(.easeOut(duration: 0.2), value: app.handoff.elsewhere?.deviceID)
        }
        .animation(.easeInOut(duration: 0.2), value: app.player.currentTrack?.id)
        // A section can stop existing under the user: a provider is turned off
        // at the server, or the queue is cleared. Selection has to come back to
        // somewhere that exists, or the detail column is showing a section the
        // sidebar no longer lists.
        .onChange(of: sections) { _, available in
            if let selection, !available.contains(selection) {
                self.selection = .library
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
        switch selection ?? .library {
        case .library:
            LibraryView(path: $libraryPath)
        case .search:
            SearchView(path: $searchPath)
        case .requests:
            RequestsView(path: $requestsPath)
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
    let dismiss: () -> Void

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Image(systemName: "exclamationmark.circle.fill")
                .foregroundStyle(Theme.accent)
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
