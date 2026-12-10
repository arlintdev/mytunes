//
//  NowPlayingView.swift
//  myTunes
//
//  Full-screen player: artwork, scrubber, transport, queue.
//

import AVKit
import MediaPlayer
import SwiftUI

struct NowPlayingView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss
    @State private var showingQueue = false
    @State private var showingDevices = false
    @State private var fullScreenVideo = false
    /// Set when full screen is left by its own button while the phone is
    /// still sideways, so turning sideways does not put it straight back.
    /// Cleared once the phone is upright again.
    @State private var stayOutOfFullScreen = false
    @Environment(\.verticalSizeClass) private var verticalSizeClass

    private var player: PlayerEngine { app.player }

    /// An iPhone on its side.
    private var isSideways: Bool { verticalSizeClass == .compact }

    var body: some View {
        ZStack {
            background
            if let track = player.currentTrack {
                if isSideways {
                    sidewaysLayout(track)
                } else {
                    uprightLayout(track)
                }
            } else {
                EmptyStateView(
                    icon: "music.note",
                    title: "Nothing playing",
                    message: "Pick something from your library."
                )
            }
        }
        .presentationDragIndicator(.visible)
        .sheet(isPresented: $showingQueue) { QueueView() }
        .sheet(isPresented: $showingDevices) { DevicesSheet() }
        .fullScreenCover(isPresented: $fullScreenVideo) {
            VideoFullScreenView(close: leaveFullScreen)
        }
        // Turning the phone sideways while a video plays is asking to watch
        // it: the picture takes the whole screen, as it does in every video
        // app. Turning it back is handled by the full-screen view.
        .onChange(of: isSideways) { _, sideways in
            if sideways {
                if player.isPlayingVideo, !stayOutOfFullScreen { fullScreenVideo = true }
            } else {
                stayOutOfFullScreen = false
            }
        }
        .onChange(of: player.isPlayingVideo) { _, playing in
            if playing, isSideways, !stayOutOfFullScreen { fullScreenVideo = true }
        }
        .onAppear {
            if isSideways, player.isPlayingVideo { fullScreenVideo = true }
        }
        .overlay(alignment: .top) {
            if let error = player.lastError {
                Text(error)
                    .font(.caption)
                    .padding(10)
                    .background(Color.red.opacity(0.2), in: .rect(cornerRadius: 10))
                    .padding(.horizontal, 20)
                    .padding(.top, 8)
            }
        }
    }

    // MARK: Layouts

    private func uprightLayout(_ track: Track) -> some View {
                VStack(spacing: 0) {
                    Spacer(minLength: 8)
                    media(track)
                    videoSwitch(track)
                        .padding(.top, 12)
                    Spacer(minLength: 16)
                    titleBlock(track)
                        .padding(.horizontal, 32)
                    scrubber
                        .padding(.horizontal, 32)
                        .padding(.top, 18)
                    transport
                        .padding(.top, 14)
                    volume
                        .padding(.horizontal, 32)
                        .padding(.top, 18)
                    secondaryControls
                        .padding(.top, 20)
                        .padding(.horizontal, 36)
                    Spacer(minLength: 16)
                }
                .padding(.bottom, 12)
    }

    /// Side by side: the picture on the left at the height the screen has,
    /// everything you press on the right. Stacked, as upright, the artwork
    /// would be a thumbnail above a column of controls running off the bottom.
    private func sidewaysLayout(_ track: Track) -> some View {
        HStack(spacing: 24) {
            VStack(spacing: 10) {
                media(track)
                    .frame(maxHeight: .infinity)
                videoSwitch(track)
            }
            .frame(maxWidth: .infinity)

            VStack(spacing: 0) {
                Spacer(minLength: 0)
                titleBlock(track)
                scrubber
                    .padding(.top, 10)
                transport
                    .padding(.top, 2)
                volume
                    .padding(.top, 4)
                secondaryControls
                    .padding(.top, 2)
                Spacer(minLength: 0)
            }
            .frame(maxWidth: 400)
        }
        .padding(.horizontal, 20)
        .padding(.vertical, 10)
    }

    private func enterFullScreen() {
        stayOutOfFullScreen = false
        fullScreenVideo = true
        // Pressed with the phone upright: turn the picture sideways, which
        // is what the button is for.
        if !isSideways, let track = player.currentTrack, track.videoAspect > 1 {
            InterfaceOrientation.request(.landscape)
        }
    }

    private func leaveFullScreen() {
        guard fullScreenVideo else { return }
        fullScreenVideo = false
        // Only while the video is still playing: one that ended — Audio
        // Only, a next song without one — leaves the phone as it is held,
        // showing the sideways Now Playing.
        if isSideways, player.isPlayingVideo {
            // Left with a button, not by turning the phone: back upright, as
            // the video apps do, and not straight back into full screen if
            // the phone is still held sideways.
            stayOutOfFullScreen = true
            InterfaceOrientation.request(.portrait)
        }
    }

    // MARK: Pieces

    /// The device's own volume, as the hardware buttons set it. iOS gives an
    /// app no other volume worth offering: a second, app-level slider would
    /// only fight these buttons.
    private var volume: some View {
        HStack(spacing: 10) {
            Image(systemName: "speaker.fill")
            #if targetEnvironment(simulator)
            // The simulator has no system volume, so MPVolumeView draws
            // nothing there. A still picture of the slider keeps the layout
            // (and screenshots taken in the simulator) as a phone shows it.
            GeometryReader { proxy in
                ZStack(alignment: .leading) {
                    Capsule().fill(Theme.tertiaryText.opacity(0.35))
                    Capsule().fill(Theme.secondaryText).frame(width: proxy.size.width * 0.6)
                }
                .frame(height: 6)
                .frame(maxHeight: .infinity)
            }
            .frame(height: 34)
            #else
            SystemVolumeSlider()
                .frame(height: 34)
            #endif
            Image(systemName: "speaker.wave.3.fill")
        }
        .font(.caption)
        .foregroundStyle(Theme.tertiaryText)
        .accessibilityElement(children: .contain)
    }

    private var background: some View {
        ZStack {
            Theme.background
            if let track = player.currentTrack {
                Theme.placeholderGradient(for: "\(track.artist) \(track.album)")
                    .opacity(0.5)
                    .blur(radius: 70)
                    .ignoresSafeArea()
            }
        }
        .ignoresSafeArea()
    }

    /// The video, while one is playing; the artwork otherwise.
    @ViewBuilder private func media(_ track: Track) -> some View {
        if player.isPlayingVideo {
            Group {
                // One picture at a time: while full screen shows the video,
                // this spot holds its shape in black.
                if fullScreenVideo {
                    Color.black
                } else {
                    VideoSurface(player: player.videoPlayer)
                }
            }
            .aspectRatio(track.videoAspect, contentMode: .fit)
            .background(.black)
            .clipShape(.rect(cornerRadius: 14, style: .continuous))
            .shadow(color: .black.opacity(0.6), radius: 28, y: 14)
            .overlay { if player.isBuffering { bufferingOverlay } }
            .overlay(alignment: .bottomTrailing) { expandButton }
            .contentShape(.rect)
            .onTapGesture { enterFullScreen() }
            // Bounds the picture; the frame itself stays clear, so a 4:3
            // video is not boxed into the 16:9-ish space around it.
            .frame(maxWidth: isSideways ? .infinity : 520, maxHeight: isSideways ? .infinity : 340)
            .padding(.horizontal, isSideways ? 0 : 16)
            .accessibilityElement(children: .contain)
            .accessibilityLabel("Music video for \(track.title)")
            .transition(.opacity)
        } else {
            artwork(track)
                .transition(.opacity)
        }
    }

    private var expandButton: some View {
        Button { enterFullScreen() } label: {
            Image(systemName: "arrow.up.left.and.arrow.down.right")
                .font(.footnote.weight(.bold))
                .foregroundStyle(.white)
                .frame(width: 32, height: 32)
                .background(.black.opacity(0.45), in: .circle)
                .frame(width: 44, height: 44)
                .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .padding(4)
        .accessibilityLabel("Full screen")
        .accessibilityHint("Shows the music video on the whole screen")
    }

    /// Video or audio, for a song that has a video — and, when the network
    /// is what keeps it from playing, a word saying so. Nothing at all for a
    /// song without one, or with videos turned off in Settings.
    @ViewBuilder private func videoSwitch(_ track: Track) -> some View {
        if track.hasVideo, app.videoPolicy.setting != .off {
            if app.videoPolicy.allowed {
                Button {
                    withAnimation(.easeInOut(duration: 0.25)) { player.prefersVideo.toggle() }
                } label: {
                    Label(
                        player.isPlayingVideo ? "Audio Only" : "Watch Video",
                        systemImage: player.isPlayingVideo ? "music.note" : "play.rectangle"
                    )
                    .font(.footnote.weight(.semibold))
                    .padding(.horizontal, 14)
                    .padding(.vertical, 7)
                    .background(Theme.surfaceRaised.opacity(0.8), in: .capsule)
                }
                .buttonStyle(.plain)
                .foregroundStyle(Theme.primaryText)
                .accessibilityHint(player.isPlayingVideo
                    ? "Plays the song without its video"
                    : "Plays the song's music video")
            } else if app.videoPolicy.blockedByNetwork {
                Label("Music video plays on Wi-Fi", systemImage: "wifi")
                    .font(.caption)
                    .foregroundStyle(Theme.tertiaryText)
            }
        }
    }

    private var bufferingOverlay: some View {
        ProgressView()
            .controlSize(.large)
            .tint(.white)
            .padding(18)
            .background(.black.opacity(0.35), in: .circle)
    }

    private func artwork(_ track: Track) -> some View {
        ArtworkView(
            source: .album(id: track.albumID),
            seed: "\(track.artist) \(track.album)",
            size: .lg,
            shape: .hero
        )
        .aspectRatio(1, contentMode: .fit)
        .frame(maxWidth: 340, maxHeight: 340)
        .padding(.horizontal, 32)
        .shadow(color: .black.opacity(0.6), radius: 28, y: 14)
        .scaleEffect(player.isPlaying ? 1 : 0.94)
        .animation(.spring(response: 0.45, dampingFraction: 0.8), value: player.isPlaying)
        .overlay {
            if player.isBuffering {
                VStack(spacing: 14) {
                    ProgressView()
                        .controlSize(.large)
                        .tint(.white)
                        .padding(18)
                        .background(.black.opacity(0.35), in: .circle)
                    // Only once the engine decides the wait is abnormal. A
                    // spinner alone is fine for a second or two; past that it
                    // has to say something, or a starved stream is
                    // indistinguishable from playback.
                    if let message = player.stallMessage {
                        Text(message)
                            .font(.footnote)
                            .multilineTextAlignment(.center)
                            .foregroundStyle(.white.opacity(0.9))
                            .padding(.horizontal, 18)
                            .padding(.vertical, 10)
                            .background(.black.opacity(0.55), in: .rect(cornerRadius: 12, style: .continuous))
                            .padding(.horizontal, 24)
                            .transition(.opacity)
                    }
                }
                .animation(.easeOut(duration: 0.25), value: player.stallMessage)
            }
        }
    }

    private func titleBlock(_ track: Track) -> some View {
        HStack(alignment: .top, spacing: 12) {
            VStack(alignment: .leading, spacing: 4) {
                Text(track.title)
                    .font(.title3.bold())
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(2)
                Text(track.artist)
                    .font(.subheadline)
                    .foregroundStyle(Theme.secondaryText)
                    .lineLimit(1)
                if let source = player.queueSource {
                    Text(source)
                        .font(.caption2)
                        .foregroundStyle(Theme.tertiaryText)
                        .lineLimit(1)
                }
            }
            Spacer(minLength: 0)
            if app.hasMixes {
                Menu {
                    Button("Start Radio", systemImage: "dot.radiowaves.left.and.right") {
                        Task { await app.startRadio(on: track) }
                    }
                    if player.station != nil {
                        Button("Stop Radio", systemImage: "stop.circle") { player.stopRadio() }
                    }
                } label: {
                    Image(systemName: "ellipsis.circle")
                        .font(.title3)
                        .foregroundStyle(Theme.secondaryText)
                        .frame(width: 40, height: 40)
                        .contentShape(.rect)
                }
                .accessibilityLabel("More")
            }
            Button {
                Task { await toggleFavorite(track) }
            } label: {
                Image(systemName: track.favorite ? "heart.fill" : "heart")
                    .font(.title3)
                    .foregroundStyle(track.favorite ? Theme.accent : Theme.secondaryText)
                    .frame(width: 40, height: 40)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(track.favorite ? "Remove from favourites" : "Add to favourites")
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    private var scrubber: some View {
        PlaybackScrubber(player: player)
    }

    private var transport: some View {
        HStack(spacing: 28) {
            Button { player.previous() } label: {
                Image(systemName: "backward.fill")
                    .font(.title)
                    .frame(width: 54, height: 54)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(Theme.primaryText)
            .accessibilityLabel("Previous track")

            Button { player.togglePlayPause() } label: {
                ZStack {
                    Circle().fill(Theme.accentGradient)
                        .frame(width: 76, height: 76)
                    Image(systemName: player.isPlaying ? "pause.fill" : "play.fill")
                        .font(.system(size: 30, weight: .bold))
                        .foregroundStyle(.white)
                }
                .shadow(color: Theme.accent.opacity(0.4), radius: 14, y: 6)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(player.isPlaying ? "Pause" : "Play")

            Button { player.next() } label: {
                Image(systemName: "forward.fill")
                    .font(.title)
                    .frame(width: 54, height: 54)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(player.hasNext ? Theme.primaryText : Theme.tertiaryText)
            .disabled(!player.hasNext)
            .accessibilityLabel("Next track")
        }
    }

    private var secondaryControls: some View {
        HStack {
            Button { player.toggleShuffle() } label: {
                Image(systemName: "shuffle")
                    .font(.subheadline.weight(.semibold))
                    .frame(width: 44, height: 44)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(player.isShuffled ? Theme.accent : Theme.secondaryText)
            .accessibilityLabel("Shuffle")
            .accessibilityValue(player.isShuffled ? "On" : "Off")

            Spacer()

            AirPlayButton()
                .frame(width: 44, height: 44)
                .accessibilityLabel("AirPlay and output device")

            // Next to AirPlay, because they answer neighbouring questions —
            // "which speaker" and "which device" — and a user looking for one
            // is in the right place for the other. Shown only when there is
            // somewhere else to send it.
            if app.handoff.canTransfer {
                Spacer()
                Button { showingDevices = true } label: {
                    Image(systemName: "rectangle.on.rectangle")
                        .font(.subheadline.weight(.semibold))
                        .frame(width: 44, height: 44)
                        .contentShape(.rect)
                }
                .buttonStyle(.plain)
                .foregroundStyle(app.handoff.elsewhere != nil ? Theme.accent : Theme.secondaryText)
                .accessibilityLabel("Play on another device")
            }

            Spacer()

            Button { showingQueue = true } label: {
                Image(systemName: "list.bullet")
                    .font(.subheadline.weight(.semibold))
                    .frame(width: 44, height: 44)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(Theme.secondaryText)
            .accessibilityLabel("Up next")
            .accessibilityHint("\(player.upNext.count) tracks queued")

            Spacer()

            Button { player.cycleRepeatMode() } label: {
                Image(systemName: player.repeatMode.systemImage)
                    .font(.subheadline.weight(.semibold))
                    .frame(width: 44, height: 44)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(player.repeatMode == .off ? Theme.secondaryText : Theme.accent)
            .accessibilityLabel(player.repeatMode.accessibilityLabel)
        }
    }

    private func toggleFavorite(_ track: Track) async {
        let newValue = !track.favorite
        do {
            try await app.api.setFavorite(trackID: track.id, favorite: newValue)
        } catch {
            return
        }
        player.updateFavorite(trackID: track.id, favorite: newValue)
        var updated = track
        updated.favorite = newValue
        app.offline.favoriteChanged(updated, isFavorite: newValue)
    }
}

// MARK: - Queue

/// The queue as a sheet, for the Now Playing screen.
///
/// The list itself is `QueueList` (Views/QueueTabView.swift), shared with the
/// Queue tab, so there is one definition of what the queue looks like and one
/// set of gestures regardless of how it was opened.
struct QueueView: View {
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            QueueList()
                .myTunesBackground()
                .navigationTitle("Queue")
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .topBarLeading) { EditButton() }
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done") { dismiss() }
                    }
                }
        }
    }
}

// MARK: - Volume

/// `MPVolumeView`: the one control allowed to set the system volume.
struct SystemVolumeSlider: UIViewRepresentable {
    func makeUIView(context: Context) -> MPVolumeView {
        let view = MPVolumeView(frame: .zero)
        view.tintColor = UIColor(Theme.secondaryText)
        return view
    }

    func updateUIView(_ uiView: MPVolumeView, context: Context) {}
}

// MARK: - AirPlay

/// `AVRoutePickerView` has no SwiftUI equivalent.
struct AirPlayButton: UIViewRepresentable {
    func makeUIView(context: Context) -> AVRoutePickerView {
        let view = AVRoutePickerView()
        view.activeTintColor = UIColor(Theme.accent)
        view.tintColor = UIColor(Theme.secondaryText)
        view.prioritizesVideoDevices = false
        return view
    }

    func updateUIView(_ uiView: AVRoutePickerView, context: Context) {}
}
