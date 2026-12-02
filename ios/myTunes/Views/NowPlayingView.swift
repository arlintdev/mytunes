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

    private var player: PlayerEngine { app.player }

    var body: some View {
        ZStack {
            background
            if let track = player.currentTrack {
                VStack(spacing: 0) {
                    Spacer(minLength: 8)
                    artwork(track)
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
                }
            )
            .tint(Theme.accent)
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
            .foregroundStyle(Theme.tertiaryText)
            .accessibilityHidden(true)
        }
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
