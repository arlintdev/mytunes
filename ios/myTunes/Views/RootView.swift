//
//  RootView.swift
//  myTunes
//
//  Phase switch, the tab bar, and the mini player docked above it.
//

import SwiftUI

struct RootView: View {
    @Environment(AppModel.self) private var app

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
    @State private var selection: TabIdentifier = .library
    @State private var showingNowPlaying = false
    // Held here so a rebuild of the tab tree (which happens once, when the
    // mini player first appears) does not throw away where the user was.
    @State private var libraryPath = NavigationPath()
    @State private var searchPath = NavigationPath()
    @State private var requestsPath = NavigationPath()
    @State private var playlistsPath = NavigationPath()

    enum TabIdentifier: Hashable {
        case library, search, requests, playlists
    }

    var body: some View {
        TabView(selection: $selection) {
            Tab("Library", systemImage: "square.stack", value: TabIdentifier.library) {
                LibraryView(path: $libraryPath)
            }
            Tab("Search", systemImage: "magnifyingglass", value: TabIdentifier.search) {
                SearchView(path: $searchPath)
            }
            Tab("Requests", systemImage: "arrow.down.circle", value: TabIdentifier.requests) {
                RequestsView(path: $requestsPath)
            }
            Tab("Playlists", systemImage: "music.note.list", value: TabIdentifier.playlists) {
                PlaylistsView(path: $playlistsPath)
            }
        }
        // An accessory with empty content still draws its glass capsule, so
        // the modifier itself is applied conditionally. That changes the
        // TabView's identity when playback first starts, which is why the
        // navigation paths above and the view models on AppModel live outside
        // this subtree.
        .modifier(MiniPlayerAccessory(isActive: app.player.currentTrack != nil) {
            showingNowPlaying = true
        })
        .sheet(isPresented: $showingNowPlaying) {
            NowPlayingView()
        }
        .overlay(alignment: .top) {
            if let banner = app.banner {
                BannerView(message: banner) { app.banner = nil }
            }
        }
    }
}

// MARK: - Mini player accessory

private struct MiniPlayerAccessory: ViewModifier {
    let isActive: Bool
    let expand: () -> Void

    func body(content: Content) -> some View {
        if isActive {
            content.tabViewBottomAccessory { MiniPlayerView(expand: expand) }
        } else {
            content
        }
    }
}

// MARK: - Banner

struct BannerView: View {
    let message: String
    let dismiss: () -> Void

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Image(systemName: "exclamationmark.circle.fill")
                .foregroundStyle(Theme.accent)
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
