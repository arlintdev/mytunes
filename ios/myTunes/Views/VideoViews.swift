//
//  VideoViews.swift
//  myTunes
//
//  The music video's picture, and the full-screen player around it. Shared by
//  the iPhone and Mac apps.
//
//  Full screen is the video and nothing else, the way every video app does
//  it: the controls sit over the picture and get out of the way after a few
//  seconds. A tap brings them back. On a phone a double tap on either side
//  skips ten seconds, a double tap in the middle (or a pinch) fills the
//  screen, and turning the phone back upright leaves. On a Mac it is the
//  window's own full screen, with the pointer and keyboard in place of the
//  touches.
//

import AVFoundation
import SwiftUI
#if os(iOS)
import UIKit
#else
import AppKit
#endif

// MARK: - Picture

/// Draws the player's picture. A layer, not `VideoPlayer`: the app draws its
/// own transport, and a second set over the video would be two controls for
/// every action.
#if os(iOS)
struct VideoSurface: UIViewRepresentable {
    let player: AVPlayer
    var gravity: AVLayerVideoGravity = .resizeAspect

    func makeUIView(context: Context) -> PlayerLayerView {
        let view = PlayerLayerView()
        view.playerLayer.videoGravity = gravity
        view.playerLayer.player = player
        return view
    }

    func updateUIView(_ view: PlayerLayerView, context: Context) {
        if view.playerLayer.player !== player { view.playerLayer.player = player }
        if view.playerLayer.videoGravity != gravity { view.playerLayer.videoGravity = gravity }
    }

    static func dismantleUIView(_ view: PlayerLayerView, coordinator: ()) {
        // Detached, so the player is free to carry on as audio alone.
        view.playerLayer.player = nil
    }

    final class PlayerLayerView: UIView {
        override static var layerClass: AnyClass { AVPlayerLayer.self }
        var playerLayer: AVPlayerLayer { layer as! AVPlayerLayer }
    }
}
#else
struct VideoSurface: NSViewRepresentable {
    let player: AVPlayer
    var gravity: AVLayerVideoGravity = .resizeAspect

    func makeNSView(context: Context) -> PlayerLayerView {
        let view = PlayerLayerView()
        view.playerLayer.videoGravity = gravity
        view.playerLayer.player = player
        return view
    }

    func updateNSView(_ view: PlayerLayerView, context: Context) {
        if view.playerLayer.player !== player { view.playerLayer.player = player }
        if view.playerLayer.videoGravity != gravity { view.playerLayer.videoGravity = gravity }
    }

    static func dismantleNSView(_ view: PlayerLayerView, coordinator: ()) {
        view.playerLayer.player = nil
    }

    final class PlayerLayerView: NSView {
        let playerLayer = AVPlayerLayer()

        override init(frame: NSRect) {
            super.init(frame: frame)
            playerLayer.backgroundColor = NSColor.black.cgColor
            layer = playerLayer
            wantsLayer = true
        }

        required init?(coder: NSCoder) { fatalError("init(coder:) is not used") }
    }
}
#endif

extension Track {
    /// Width over height of the music video, or 16:9 when the server did not
    /// say.
    var videoAspect: CGFloat {
        guard let w = video?.width, let h = video?.height, w > 0, h > 0 else { return 16 / 9 }
        return CGFloat(w) / CGFloat(h)
    }
}

// MARK: - Scrubber

/// The playback position, draggable. Shared by Now Playing and the full-screen
/// video, so a seek behaves the same from either.
struct PlaybackScrubber: View {
    let player: PlayerEngine
    var tint: Color = Theme.accent
    var timeColor: Color = Theme.tertiaryText
    /// Told when a drag starts and ends, so an overlay can stay up meanwhile.
    var onEditing: (Bool) -> Void = { _ in }

    var body: some View {
        VStack(spacing: 4) {
            Slider(
                value: Binding(
                    get: { player.displayTime },
                    set: { player.scrubTime = $0 }
                ),
                in: 0...max(player.duration, 1),
                onEditingChanged: { editing in
                    if editing {
                        player.scrubTime = player.currentTime
                        player.isScrubbing = true
                    } else {
                        let target = player.scrubTime
                        player.isScrubbing = false
                        player.seek(to: target)
                    }
                    onEditing(editing)
                }
            )
            .tint(tint)
            .accessibilityLabel("Playback position")
            .accessibilityValue(
                "\(Int(player.displayTime)) seconds of \(Int(player.duration)) seconds"
            )

            HStack {
                Text(player.displayTime.asPlaybackDuration)
                Spacer()
                Text("-" + max(0, player.duration - player.displayTime).asPlaybackDuration)
            }
            .font(.caption2.monospacedDigit())
            .foregroundStyle(timeColor)
            .accessibilityHidden(true)
        }
    }
}

// MARK: - Full screen

struct VideoFullScreenView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.accessibilityVoiceOverEnabled) private var voiceOver
    #if os(iOS)
    @Environment(\.verticalSizeClass) private var verticalSizeClass
    #endif

    /// Leaves full screen: dismisses the cover on a phone, ends the window's
    /// full screen on a Mac — or, when the video only fills the window, goes
    /// back to Now Playing.
    let close: () -> Void
    /// A Mac video that fills the window rather than the screen offers to go
    /// the rest of the way. `nil` when it is already full screen, and always
    /// on a phone.
    var enterFullScreen: (() -> Void)? = nil

    @State private var controlsVisible = true
    @State private var fill = false
    /// Bumped by every touch on the controls, which restarts the countdown to
    /// hiding them.
    @State private var lastInteraction = 0
    @State private var isScrubbing = false
    @State private var skip: Skip?
    #if os(macOS)
    @FocusState private var focused: Bool
    #endif

    private enum Skip: Equatable {
        case back(Int), forward(Int)
    }

    private static let skipSeconds = 10.0

    private var player: PlayerEngine { app.player }

    var body: some View {
        GeometryReader { proxy in
            ZStack {
                Color.black.ignoresSafeArea()

                VideoSurface(player: player.videoPlayer, gravity: fill ? .resizeAspectFill : .resizeAspect)
                    .ignoresSafeArea()
                    .accessibilityLabel(player.currentTrack.map { "Music video for \($0.title)" } ?? "Music video")

                // The touches on the picture, on a layer of their own under
                // the controls: on the controls' container they would compete
                // with the buttons, and a press on Play could come out as a
                // tap on the video.
                Color.clear
                    .contentShape(.rect)
                    .ignoresSafeArea()
                    .gesture(taps(width: proxy.size.width))
                    #if os(iOS)
                    .simultaneousGesture(
                        MagnifyGesture().onEnded { value in
                            withAnimation(.easeInOut(duration: 0.2)) { fill = value.magnification > 1 }
                        }
                    )
                    #endif
                    .accessibilityHidden(true)

                if player.isBuffering {
                    ProgressView()
                        .controlSize(.large)
                        .tint(.white)
                        .padding(18)
                        .background(.black.opacity(0.35), in: .circle)
                        .allowsHitTesting(false)
                }

                skipFlash

                if controlsVisible, let track = player.currentTrack {
                    controls(track)
                        .transition(.opacity)
                }
            }
        }
        .preferredColorScheme(.dark)
        #if os(iOS)
        .statusBarHidden(true)
        .persistentSystemOverlays(.hidden)
        #else
        .onContinuousHover { phase in
            if case .active = phase { reveal() }
        }
        .focusable()
        .focusEffectDisabled()
        .focused($focused)
        .onAppear { focused = true }
        .onKeyPress(.escape) { close(); return .handled }
        .onKeyPress(.space) { player.togglePlayPause(); reveal(); return .handled }
        .onKeyPress(.leftArrow) { skipBy(-Self.skipSeconds); return .handled }
        .onKeyPress(.rightArrow) { skipBy(Self.skipSeconds); return .handled }
        #endif
        .animation(.easeInOut(duration: 0.25), value: controlsVisible)
        // Hide the controls a few seconds after the last touch, while the
        // video plays. Paused, they stay: a paused video with no way to see
        // how to resume it is a frozen picture.
        .task(id: HideKey(visible: controlsVisible, playing: player.isPlaying,
                          scrubbing: isScrubbing, touch: lastInteraction)) {
            guard controlsVisible, player.isPlaying, !isScrubbing, !voiceOver else { return }
            try? await Task.sleep(for: .seconds(3))
            guard !Task.isCancelled else { return }
            controlsVisible = false
        }
        .task(id: skip) {
            guard skip != nil else { return }
            try? await Task.sleep(for: .milliseconds(650))
            guard !Task.isCancelled else { return }
            withAnimation(.easeOut(duration: 0.2)) { skip = nil }
        }
        // Back to audio — Audio Only, a song with no video, the network
        // changing — and there is nothing left to show here.
        .onChange(of: player.isPlayingVideo) { _, playing in
            if !playing { close() }
        }
        #if os(iOS)
        // Turned back upright: the full screen was the sideways view of Now
        // Playing, so upright is Now Playing again.
        .onChange(of: verticalSizeClass) { old, new in
            if old == .compact, new == .regular { close() }
        }
        #endif
        .accessibilityAction(named: "Back \(Int(Self.skipSeconds)) seconds") { skipBy(-Self.skipSeconds) }
        .accessibilityAction(named: "Forward \(Int(Self.skipSeconds)) seconds") { skipBy(Self.skipSeconds) }
        .accessibilityAction(.escape) { close() }
    }

    private struct HideKey: Equatable {
        let visible: Bool
        let playing: Bool
        let scrubbing: Bool
        let touch: Int
    }

    // MARK: Gestures

    private func taps(width: CGFloat) -> some Gesture {
        SpatialTapGesture(count: 2)
            .onEnded { value in doubleTap(at: value.location.x, width: width) }
            .exclusively(before: SpatialTapGesture().onEnded { _ in
                withAnimation { controlsVisible.toggle() }
                if controlsVisible { lastInteraction += 1 }
            })
    }

    private func doubleTap(at x: CGFloat, width: CGFloat) {
        #if os(iOS)
        // Thirds, as on every phone video player: the outer two skip, the
        // middle one fills the screen.
        if x < width / 3 {
            skipBy(-Self.skipSeconds)
        } else if x > width * 2 / 3 {
            skipBy(Self.skipSeconds)
        } else {
            withAnimation(.easeInOut(duration: 0.2)) { fill.toggle() }
        }
        #else
        // A double click on a Mac video leaves full screen, as QuickTime's does.
        close()
        #endif
    }

    private func skipBy(_ seconds: Double) {
        let target = min(max(0, player.currentTime + seconds), max(player.duration - 1, 0))
        player.seek(to: target)
        // Taps in a row add up — "20", "30" — the way they do on YouTube.
        switch (skip, seconds < 0) {
        case (.back(let n)?, true): skip = .back(n + Int(-seconds))
        case (.forward(let n)?, false): skip = .forward(n + Int(seconds))
        default: skip = seconds < 0 ? .back(Int(-seconds)) : .forward(Int(seconds))
        }
    }

    private func reveal() {
        if !controlsVisible { controlsVisible = true }
        lastInteraction += 1
    }

    /// Runs a control's action and keeps the controls up for a while longer.
    private func act(_ action: () -> Void) {
        action()
        lastInteraction += 1
    }

    @ViewBuilder private var skipFlash: some View {
        if let skip {
            let back = if case .back = skip { true } else { false }
            let seconds = switch skip { case .back(let n), .forward(let n): n }
            HStack {
                if !back { Spacer() }
                Label("\(seconds) seconds", systemImage: back ? "gobackward" : "goforward")
                    .labelStyle(.iconOnly)
                    .font(.title.weight(.semibold))
                    .overlay(alignment: .bottom) {
                        Text("\(seconds)s")
                            .font(.caption.weight(.bold))
                            .offset(y: 26)
                    }
                    .foregroundStyle(.white)
                    .frame(width: 96, height: 96)
                    .background(.black.opacity(0.4), in: .circle)
                    .padding(.horizontal, 60)
                if back { Spacer() }
            }
            .allowsHitTesting(false)
            .transition(.opacity)
            .accessibilityHidden(true)
        }
    }

    // MARK: Controls

    private func controls(_ track: Track) -> some View {
        ZStack {
            // A wash, top and bottom, so white controls read over a white
            // frame of video.
            LinearGradient(
                stops: [
                    .init(color: .black.opacity(0.65), location: 0),
                    .init(color: .black.opacity(0.0), location: 0.3),
                    .init(color: .black.opacity(0.0), location: 0.6),
                    .init(color: .black.opacity(0.75), location: 1),
                ],
                startPoint: .top, endPoint: .bottom
            )
            .ignoresSafeArea()
            .allowsHitTesting(false)

            VStack(spacing: 0) {
                topBar(track)
                Spacer(minLength: 0)
                transport
                Spacer(minLength: 0)
                PlaybackScrubber(
                    player: player,
                    tint: .white,
                    timeColor: .white.opacity(0.8),
                    onEditing: { editing in
                        isScrubbing = editing
                        lastInteraction += 1
                    }
                )
            }
            .padding(.horizontal, 24)
            .padding(.vertical, 14)
        }
        .foregroundStyle(.white)
    }

    private func topBar(_ track: Track) -> some View {
        HStack(alignment: .center, spacing: 14) {
            Button(action: close) {
                Image(systemName: "chevron.down")
                    .font(.title3.weight(.semibold))
                    .frame(width: 44, height: 44)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(enterFullScreen == nil ? "Exit full screen" : "Back to Now Playing")
            #if os(macOS)
            .help(enterFullScreen == nil ? "Exit Full Screen (Esc)" : "Back to Now Playing (Esc)")
            #endif

            VStack(alignment: .leading, spacing: 2) {
                Text(track.title)
                    .font(.headline)
                    .lineLimit(1)
                Text(track.artist)
                    .font(.subheadline)
                    .foregroundStyle(.white.opacity(0.75))
                    .lineLimit(1)
            }

            Spacer(minLength: 8)

            Button {
                act { withAnimation(.easeInOut(duration: 0.2)) { fill.toggle() } }
            } label: {
                Image(systemName: fill
                      ? "arrow.down.right.and.arrow.up.left.rectangle"
                      : "arrow.up.left.and.arrow.down.right.rectangle")
                    .font(.title3)
                    .frame(width: 44, height: 44)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(fill ? "Fit video to screen" : "Fill screen with video")
            #if os(macOS)
            .help(fill ? "Fit to Screen" : "Fill Screen")
            #endif

            if let enterFullScreen {
                Button {
                    act(enterFullScreen)
                } label: {
                    Image(systemName: "arrow.up.left.and.arrow.down.right")
                        .font(.title3.weight(.semibold))
                        .frame(width: 44, height: 44)
                        .contentShape(.rect)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Full screen")
                #if os(macOS)
                .help("Full Screen")
                #endif
            }

            Button {
                act { player.prefersVideo = false }
            } label: {
                Label("Audio Only", systemImage: "music.note")
                    .font(.footnote.weight(.semibold))
                    .padding(.horizontal, 12)
                    .padding(.vertical, 7)
                    .background(.white.opacity(0.18), in: .capsule)
            }
            .buttonStyle(.plain)
            .accessibilityHint("Plays the song without its video")
        }
    }

    private var transport: some View {
        HStack(spacing: 48) {
            Button { act { player.previous() } } label: {
                Image(systemName: "backward.fill")
                    .font(.title)
                    .frame(width: 60, height: 60)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("Previous track")

            Button { act { player.togglePlayPause() } } label: {
                Image(systemName: player.isPlaying ? "pause.fill" : "play.fill")
                    .font(.system(size: 34, weight: .bold))
                    .frame(width: 76, height: 76)
                    .background(.black.opacity(0.35), in: .circle)
                    .contentShape(.circle)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(player.isPlaying ? "Pause" : "Play")

            Button { act { player.next() } } label: {
                Image(systemName: "forward.fill")
                    .font(.title)
                    .frame(width: 60, height: 60)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .opacity(player.hasNext ? 1 : 0.4)
            .disabled(!player.hasNext)
            .accessibilityLabel("Next track")
        }
    }
}

// MARK: - Turning the phone

#if os(iOS)
/// Turns the interface without waiting for the phone to be turned, the way a
/// video app's full-screen button does. Phones only: an iPad's video fits
/// either way up.
@MainActor
enum InterfaceOrientation {
    static func request(_ orientations: UIInterfaceOrientationMask) {
        guard UIDevice.current.userInterfaceIdiom == .phone else { return }
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
        guard let scene = scenes.first(where: { $0.activationState == .foregroundActive }) ?? scenes.first
        else { return }
        scene.requestGeometryUpdate(.iOS(interfaceOrientations: orientations)) { _ in
            // Refused only when the app does not support the orientation,
            // which Info.plist rules out. Nothing to tell anyone.
        }
    }
}
#endif
