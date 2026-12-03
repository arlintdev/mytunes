//
//  MacWindow.swift
//  myTunes for Mac
//
//  Two things SwiftUI does not express about a window, reached through the
//  `NSWindow` behind it.
//
//  * **Where it was.** AppKit will remember a window's size and position
//    across launches, but only for a window that has been given a frame
//    autosave name. Nothing in SwiftUI's `Scene` API sets one.
//  * **The title bar's appearance.** `preferredColorScheme(.dark)` colours the
//    SwiftUI content; the title bar belongs to the window, so a dark app in a
//    light system ends up with a light bar over a near-black library.
//
//  A minimum size is set here too, beside the frame it restores, so the two
//  cannot disagree — a restored frame smaller than the minimum is how a window
//  comes back unusable.
//

import AppKit
import SwiftUI

extension View {

    /// Names the hosting window so AppKit saves its frame, holds it to a
    /// minimum size, and makes its title bar dark.
    func macWindow(autosaveName: String, minSize: CGSize) -> some View {
        background(
            MacWindowConfigurator(autosaveName: autosaveName, minSize: minSize)
                .frame(width: 0, height: 0)
                .accessibilityHidden(true)
        )
    }
}

/// A zero-sized view whose only purpose is to have a `window`.
private struct MacWindowConfigurator: NSViewRepresentable {
    let autosaveName: String
    let minSize: CGSize

    func makeNSView(context: Context) -> NSView {
        let view = NSView(frame: .zero)
        // The view is not in a window yet at this point, and `updateNSView`
        // can run before it is attached as well, so the work is queued onto
        // the main actor — where this view already lives — rather than done
        // once and hoped about.
        Task { @MainActor in configure(view.window) }
        return view
    }

    func updateNSView(_ view: NSView, context: Context) {
        configure(view.window)
    }

    @MainActor
    private func configure(_ window: NSWindow?) {
        guard let window else { return }
        window.appearance = NSAppearance(named: .darkAqua)
        window.minSize = minSize
        // `setFrameAutosaveName` restores the saved frame as a side effect of
        // naming the window, so it is only called once — calling it on every
        // update would fight the user's own resizing.
        if window.frameAutosaveName != autosaveName {
            _ = window.setFrameAutosaveName(autosaveName)
        }
    }
}

// MARK: - Finding the window

/// Hands back the `NSWindow` a view is in.
///
/// Told by AppKit the moment the view joins a window, rather than asked: at
/// `makeNSView` the view is in no window yet, and SwiftUI calls
/// `updateNSView` only when something it passed in changes — so asking from
/// either can find nothing.
struct WindowReader: NSViewRepresentable {
    @Binding var window: NSWindow?

    func makeNSView(context: Context) -> ReportingView {
        let view = ReportingView()
        view.onWindow = { found in
            Task { @MainActor in
                if window !== found { window = found }
            }
        }
        return view
    }

    func updateNSView(_ view: ReportingView, context: Context) {}

    final class ReportingView: NSView {
        var onWindow: ((NSWindow?) -> Void)?

        override func viewDidMoveToWindow() {
            super.viewDidMoveToWindow()
            // Only ever a window, never its absence: SwiftUI takes the view
            // out of its window for a moment while the window goes full
            // screen, and passing that nil on lost the window for good.
            if let window { onWindow?(window) }
        }
    }
}

// MARK: - Main window state

/// What the main window is showing that more than one view, or a menu, needs
/// to know: whether Now Playing has the window.
///
/// Now Playing is part of the main window rather than a window of its own. A
/// second window that pops up over the library is one more thing to move
/// out of the way; this is the library window turning to the song, the way it
/// turns to an album, with the playback bar still underneath.
@MainActor @Observable
final class MacMainWindowState {
    var showingNowPlaying = false
    /// The video has the whole window — no details beside it, no playback
    /// bar — without the window going full screen.
    var videoFillsWindow = false
}
