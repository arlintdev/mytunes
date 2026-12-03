//
//  MacPlaybackBar.swift
//  myTunes for Mac
//
//  The transport, across the bottom of the window.
//
//  The phone's mini player is docked to the tab bar by
//  `tabViewBottomAccessory`, which is a tab-bar feature and has no Mac
//  counterpart. A Mac window has room for the whole transport at once, so
//  rather than a tappable strip that opens a full-screen player, this is the
//  player: scrubber, times, previous / play / next, shuffle and repeat, all in
//  reach with no mode to enter.
//

import SwiftUI

struct MacPlaybackBar: View {
    /// Opens the Now Playing window — the one thing this bar cannot show.
    let showNowPlaying: () -> Void

    @Environment(AppModel.self) private var app

    private var player: PlayerEngine { app.player }

    /// Where the slider was before the speaker icon muted it, so unmuting
    /// restores the level rather than guessing at it.
    @State private var volumeBeforeMute: Double = 1

    @Environment(\.openWindow) private var openWindow

    var body: some View {
        // Another device owning playback wins: the bar shows where the music
        // is, and offers to bring it here. This replaced a banner at the top
        // of the window — "what is playing" is the bar's whole job.
        if let remote = app.handoff.playingElsewhere, let track = remote.track {
            remoteBar(remote, track)
        } else if let track = player.currentTrack {
            HStack(spacing: 18) {
                nowPlaying(track)
                    .frame(width: 260, alignment: .leading)

                VStack(spacing: 4) {
                    transport
                    scrubber
                }
                .frame(maxWidth: 560)

                HStack(spacing: 6) {
                    Spacer(minLength: 0)
                    toggle(
                        systemImage: "shuffle",
                        isOn: player.isShuffled,
                        label: "Shuffle",
                        value: player.isShuffled ? "On" : "Off"
                    ) { player.toggleShuffle() }

                    toggle(
                        systemImage: player.repeatMode.systemImage,
                        isOn: player.repeatMode != .off,
                        label: player.repeatMode.accessibilityLabel,
                        value: nil
                    ) { player.cycleRepeatMode() }

                    // AirPlay, next to the volume it competes with: once the
                    // music is on a HomePod, that speaker's own volume is the
                    // one that matters.
                    MacAirPlayButton(player: player.routingPlayer)
                        .frame(width: 24, height: 22)
                        .help("AirPlay")
                        .accessibilityLabel("AirPlay and output device")

                    volume
                }
                .frame(width: 262)
            }
            .padding(.horizontal, 18)
            .padding(.vertical, 10)
            .background(Theme.surface)
            .overlay(alignment: .top) {
                if let message = player.stallMessage {
                    // The engine only sets this once a buffer has gone on long
                    // enough that a spinner would be a lie. It belongs here as
                    // much as on the Now Playing screen, because this bar is
                    // what is on screen the rest of the time.
                    Text(message)
                        .font(.caption)
                        .foregroundStyle(Theme.primaryText)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                        .background(Theme.surfaceRaised, in: .capsule)
                        .overlay(Capsule().stroke(Theme.hairline))
                        .offset(y: -14)
                        .transition(.opacity)
                }
            }
            .animation(.easeOut(duration: 0.25), value: player.stallMessage)
        }
    }

    // MARK: Pieces

    // MARK: Playing on another device

    private func remoteBar(_ device: PlaybackDevice, _ track: Track) -> some View {
        HStack(spacing: 18) {
            Button { openWindow(id: MacWindowID.devices) } label: {
                HStack(spacing: 10) {
                    ArtworkView(
                        source: .album(id: track.albumID),
                        seed: "\(track.artist) \(track.album)",
                        size: .sm,
                        shape: .thumbnail
                    )
                    .frame(width: 42, height: 42)
                    .opacity(device.isPlaying ? 1 : 0.6)

                    VStack(alignment: .leading, spacing: 1) {
                        Text(track.title)
                            .font(.subheadline.weight(.medium))
                            .foregroundStyle(Theme.primaryText)
                            .lineLimit(1)
                        Text(track.artist)
                            .font(.caption)
                            .foregroundStyle(Theme.secondaryText)
                            .lineLimit(1)
                    }
                    Spacer(minLength: 0)
                }
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .frame(width: 260, alignment: .leading)
            .help("Show devices")
            .accessibilityLabel("\(track.title) by \(track.artist), on \(device.name)")

            VStack(spacing: 6) {
                HStack(spacing: 10) {
                    // Where it is, in the accent colour: the one line that
                    // says this bar is not this Mac's player.
                    Label(
                        device.isPlaying ? "Playing on \(device.name)" : "Paused on \(device.name)",
                        systemImage: device.systemImage
                    )
                    .font(.caption.weight(.medium))
                    .foregroundStyle(Theme.accent)

                    Button {
                        Task { await app.handoff.takeOver() }
                    } label: {
                        if app.handoff.isTransferring {
                            ProgressView().controlSize(.small)
                        } else {
                            Label("Play on This Mac", systemImage: "laptopcomputer.and.arrow.down")
                                .font(.caption.weight(.semibold))
                        }
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    .tint(Theme.accent)
                    .disabled(app.handoff.isTransferring)
                    .help("Bring the music to this Mac, at the same spot")
                }
                remoteProgress(device, track)
            }
            .frame(maxWidth: 560)

            Spacer(minLength: 0)
                .frame(width: 262)
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 10)
        .background(Theme.surface)
    }

    /// The other device's position, read-only — this Mac cannot seek a song
    /// another device is playing — and carried forward between heartbeats so
    /// it moves smoothly.
    private func remoteProgress(_ device: PlaybackDevice, _ track: Track) -> some View {
        TimelineView(.periodic(from: .now, by: 1)) { context in
            let now = device.position(at: context.date)
            let length = Double(max(track.durationS, 1))
            HStack(spacing: 8) {
                Text(now.asPlaybackDuration)
                ProgressView(value: min(now, length), total: length)
                    .progressViewStyle(.linear)
                    .tint(Theme.accent)
                Text("-" + max(0, length - now).asPlaybackDuration)
            }
            .font(.caption2.monospacedDigit())
            .foregroundStyle(Theme.tertiaryText)
        }
        .accessibilityHidden(true)
    }

    private func nowPlaying(_ track: Track) -> some View {
        Button(action: showNowPlaying) {
            HStack(spacing: 10) {
                ArtworkView(
                    source: .album(id: track.albumID),
                    seed: "\(track.artist) \(track.album)",
                    size: .sm,
                    shape: .thumbnail
                )
                .frame(width: 42, height: 42)

                VStack(alignment: .leading, spacing: 1) {
                    Text(track.title)
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(Theme.primaryText)
                        .lineLimit(1)
                    Text(subtitle(track))
                        .font(.caption)
                        .foregroundStyle(Theme.secondaryText)
                        .lineLimit(1)
                }
                Spacer(minLength: 0)
            }
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .help("Now Playing (⇧⌘0). Click again for the library.")
        .accessibilityLabel("Now playing: \(track.title) by \(track.artist)")
        .accessibilityHint("Switches the window between Now Playing and the library")
    }

    private func subtitle(_ track: Track) -> String {
        guard !track.album.isEmpty, track.album != track.title else { return track.artist }
        guard !track.artist.isEmpty else { return track.album }
        return "\(track.artist) · \(track.album)"
    }

    private var transport: some View {
        HStack(spacing: 20) {
            Button { player.previous() } label: {
                Image(systemName: "backward.fill").font(.body)
            }
            .buttonStyle(.plain)
            .foregroundStyle(player.hasPrevious ? Theme.primaryText : Theme.tertiaryText)
            .disabled(!player.hasPrevious)
            .help("Previous (⌘←)")
            .accessibilityLabel("Previous track")

            Button { player.togglePlayPause() } label: {
                ZStack {
                    Circle().fill(Theme.accentGradient).frame(width: 34, height: 34)
                    if player.isBuffering {
                        ProgressView().controlSize(.small).tint(.white)
                    } else {
                        Image(systemName: player.isPlaying ? "pause.fill" : "play.fill")
                            .font(.system(size: 14, weight: .bold))
                            .foregroundStyle(.white)
                    }
                }
            }
            .buttonStyle(.plain)
            .help(player.isPlaying ? "Pause (⌘↵)" : "Play (⌘↵)")
            .accessibilityLabel(
                player.isBuffering ? "Buffering" : (player.isPlaying ? "Pause" : "Play")
            )

            Button { player.next() } label: {
                Image(systemName: "forward.fill").font(.body)
            }
            .buttonStyle(.plain)
            .foregroundStyle(player.hasNext ? Theme.primaryText : Theme.tertiaryText)
            .disabled(!player.hasNext)
            .help("Next (⌘→)")
            .accessibilityLabel("Next track")
        }
    }

    /// The app's own volume.
    ///
    /// iOS does not have this and should not: the hardware buttons and Control
    /// Centre are the volume control there, and a second slider inside the app
    /// would be a second answer to the same question. macOS has no per-app
    /// volume anywhere in the system, so without this there is no way to make
    /// myTunes quieter than everything else on the machine — you can only turn
    /// down the whole Mac.
    ///
    /// The speaker icon is a mute toggle that remembers where the slider was,
    /// because dragging back to roughly the old level is not the same as
    /// getting it back.
    private var volume: some View {
        HStack(spacing: 4) {
            Button {
                if player.volume > 0 {
                    volumeBeforeMute = player.volume
                    player.volume = 0
                } else {
                    player.volume = volumeBeforeMute > 0 ? volumeBeforeMute : 1
                }
            } label: {
                Image(systemName: volumeIcon)
                    .font(.caption)
                    // A fixed width, so the icon changing between one and three
                    // waves does not shuffle the slider sideways.
                    .frame(width: 18, height: 22)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(Theme.secondaryText)
            .help(player.volume > 0 ? "Mute" : "Unmute")
            .accessibilityLabel(player.volume > 0 ? "Mute" : "Unmute")

            Slider(value: Binding(
                get: { player.volume },
                set: { player.volume = $0 }
            ), in: 0...1)
            .controlSize(.mini)
            .tint(Theme.accent)
            .frame(width: 74)
            .accessibilityLabel("Volume")
            .accessibilityValue("\(Int(player.volume * 100)) percent")
        }
    }

    private var volumeIcon: String {
        switch player.volume {
        case ..<0.001: "speaker.slash.fill"
        case ..<0.34: "speaker.wave.1.fill"
        case ..<0.67: "speaker.wave.2.fill"
        default: "speaker.wave.3.fill"
        }
    }

    private var scrubber: some View {
        HStack(spacing: 8) {
            Text(player.displayTime.asPlaybackDuration)
                .accessibilityHidden(true)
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
            .controlSize(.small)
            .tint(Theme.accent)
            .accessibilityLabel("Playback position")
            .accessibilityValue(
                "\(Int(player.displayTime)) seconds of \(Int(player.duration)) seconds"
            )
            Text("-" + max(0, player.duration - player.displayTime).asPlaybackDuration)
                .accessibilityHidden(true)
        }
        .font(.caption2.monospacedDigit())
        .foregroundStyle(Theme.tertiaryText)
    }

    private func toggle(
        systemImage: String,
        isOn: Bool,
        label: String,
        value: String?,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            Image(systemName: systemImage)
                .font(.footnote.weight(.semibold))
                .frame(width: 26, height: 26)
                .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .foregroundStyle(isOn ? Theme.accent : Theme.secondaryText)
        .help(label)
        .accessibilityLabel(label)
        .accessibilityValue(value ?? "")
    }
}
