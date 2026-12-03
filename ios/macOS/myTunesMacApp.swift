//
//  myTunesMacApp.swift
//  myTunes for Mac
//
//  The Mac app's entry point, and the only file that knows about windows and
//  menus.
//
//  It is a second target over the same core rather than a Catalyst build of the
//  phone app: `Core/`, `ViewModels/`, `PlayerEngine` and most of `Views/` are
//  the same files, compiled again for macOS. What is not shared is everything
//  that was shaped by the phone — the tab bar, the accessory mini player, the
//  now-playing sheet and the `AVAudioSession` layer — and this folder is what
//  stands in for it.
//
//  Three scenes, because that is how a Mac app is laid out: one main window,
//  one Now Playing window the user can leave open beside it, and Settings,
//  which on a Mac lives behind ⌘, in the app menu rather than behind a gear in
//  a navigation bar.
//

import SwiftUI

@main
struct myTunesMacApp: App {
    @State private var app = AppModel()
    @State private var mainWindow = MacMainWindowState()

    var body: some Scene {
        // `Window`, not `WindowGroup`: one library window, matching
        // `UIApplicationSupportsMultipleScenes = false` on iOS. Now Playing
        // is a view inside it, not a window of its own.
        Window("myTunes", id: MacWindowID.main) {
            MacRootView()
                .environment(app)
                .environment(mainWindow)
                .tint(Theme.accent)
                // Dark-first, the same decision the phone app makes, and for
                // the same reason: the artwork should be the brightest thing
                // on screen. `macWindow` carries it into the title bar, which
                // SwiftUI's colour scheme alone does not reach.
                .preferredColorScheme(.dark)
                .frame(minWidth: MacWindowID.minimumSize.width,
                       minHeight: MacWindowID.minimumSize.height)
                .macWindow(autosaveName: "library", minSize: MacWindowID.minimumSize)
        }
        .defaultSize(width: 1180, height: 760)
        .windowResizability(.contentMinSize)
        .commands {
            // A music player has no documents, so File > New Window is not
            // offered rather than offered and broken.
            CommandGroup(replacing: .newItem) {}
            CommandGroup(replacing: .appSettings) { MacSettingsCommand() }
            // A Mac list has no pull-to-refresh. Lists already update on their
            // own when something changes (LiveUpdates); this is for being sure.
            CommandGroup(before: .toolbar) {
                Button("Refresh") { app.live.refreshAll() }
                    .keyboardShortcut("r", modifiers: .command)
                Divider()
            }
            PlaybackCommands(app: app, mainWindow: mainWindow)
        }

        Window("Devices", id: MacWindowID.devices) {
            // The same picker the phone shows as a sheet. Its Done button
            // closes the window, because `dismiss()` in a `Window` scene is
            // what closes the window.
            DevicesSheet()
                .environment(app)
                .tint(Theme.accent)
                .preferredColorScheme(.dark)
                .frame(minWidth: 380, minHeight: 320)
        }
        .defaultSize(width: 440, height: 420)
        .windowResizability(.contentMinSize)

        Window("Settings", id: MacWindowID.settings) {
            // The same Settings screen the phone shows, in a window instead of
            // a sheet. Its Done button closes the window, because `dismiss()`
            // in a `Window` scene is what closes the window.
            SettingsView()
                .environment(app)
                .tint(Theme.accent)
                .preferredColorScheme(.dark)
                .frame(minWidth: 460, minHeight: 560)
        }
        .defaultSize(width: 520, height: 680)
        .windowResizability(.contentMinSize)
    }
}

// MARK: - Window identifiers

enum MacWindowID {
    static let main = "library"
    static let devices = "devices"
    static let settings = "settings"

    /// Below this the sidebar, the detail column and the playback bar all stop
    /// being usable at once, which is the thing a minimum size is for.
    static let minimumSize = CGSize(width: 880, height: 560)
}

// MARK: - Menu bar

/// The Playback menu.
///
/// It exists for two reasons. The obvious one is that a Mac app's capabilities
/// are expected to be in its menus, discoverable and bound to keys. The less
/// obvious one is that the menu is where a Mac user looks to find out what the
/// media keys on their keyboard will do — and those arrive through
/// `MPRemoteCommandCenter`, which `PlayerEngine` already configures for the
/// lock screen on iOS. On macOS the same commands make this the system's Now
/// Playing app, so F7/F8/F9 and the Control Centre player drive it with
/// nothing extra written here.
struct PlaybackCommands: Commands {
    let app: AppModel
    let mainWindow: MacMainWindowState

    var body: some Commands {
        CommandMenu("Playback") {
            Button(app.player.isPlaying ? "Pause" : "Play") {
                app.player.togglePlayPause()
            }
            // ⌘↵ rather than Space: a bare Space menu shortcut is matched
            // before the window's first responder sees it, which would mean
            // the search field could not accept a space.
            .keyboardShortcut(.return, modifiers: .command)
            .disabled(app.player.currentTrack == nil)

            Button("Next") { app.player.next() }
                .keyboardShortcut(.rightArrow, modifiers: .command)
                .disabled(!app.player.hasNext)

            Button("Previous") { app.player.previous() }
                .keyboardShortcut(.leftArrow, modifiers: .command)
                .disabled(!app.player.hasPrevious)

            Divider()

            Toggle("Shuffle", isOn: Binding(
                get: { app.player.isShuffled },
                set: { _ in app.player.toggleShuffle() }
            ))
            .keyboardShortcut("s", modifiers: [.command, .shift])

            Button(repeatTitle) { app.player.cycleRepeatMode() }
                .keyboardShortcut("r", modifiers: [.command, .shift])

            Divider()

            // The app's own volume, which macOS has nowhere else: the system
            // volume turns down the whole Mac, not myTunes. ⌘↑/⌘↓ rather than
            // the bare arrows so the list keeps them for selection.
            Button("Louder") { app.player.volume = min(1, app.player.volume + 0.05) }
                .keyboardShortcut(.upArrow, modifiers: .command)
                .disabled(app.player.volume >= 1)

            Button("Quieter") { app.player.volume = max(0, app.player.volume - 0.05) }
                .keyboardShortcut(.downArrow, modifiers: .command)
                .disabled(app.player.volume <= 0)

            Toggle("Volume Equalisation", isOn: Binding(
                get: { app.player.volumeEqualization },
                set: { app.player.volumeEqualization = $0 }
            ))

            Divider()

            MacDevicesCommand()

            MacNowPlayingCommand(app: app, mainWindow: mainWindow)
        }
    }

    /// The menu says what the next press will do, since one item cycles three
    /// states.
    private var repeatTitle: String {
        switch app.player.repeatMode {
        case .off: "Repeat Queue"
        case .all: "Repeat One Track"
        case .one: "Repeat Off"
        }
    }
}

/// Menu items that open a window.
///
/// Views rather than plain buttons in the `Commands` body, because
/// `@Environment(\.openWindow)` needs a view to be read from, and menu content
/// is a view builder.
/// The device picker, in the menu because that is where a Mac user looks for
/// a capability rather than on a toolbar they have to notice.
private struct MacDevicesCommand: View {
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Button("Devices…") { openWindow(id: MacWindowID.devices) }
            .keyboardShortcut("d", modifiers: [.command, .shift])
    }
}

/// Turns the main window to Now Playing and back, the same as clicking the
/// song in the playback bar. Brings the main window forward first, in case it
/// was closed or behind Settings.
private struct MacNowPlayingCommand: View {
    let app: AppModel
    let mainWindow: MacMainWindowState
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Button(mainWindow.showingNowPlaying ? "Show Library" : "Now Playing") {
            openWindow(id: MacWindowID.main)
            mainWindow.showingNowPlaying.toggle()
        }
        .keyboardShortcut("0", modifiers: [.command, .shift])
        .disabled(app.player.currentTrack == nil)
    }
}

private struct MacSettingsCommand: View {
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Button("Settings…") { openWindow(id: MacWindowID.settings) }
            .keyboardShortcut(",", modifiers: .command)
    }
}
