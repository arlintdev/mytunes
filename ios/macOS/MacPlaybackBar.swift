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

    var body: some View {
        if let track = player.currentTrack {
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
                }
                .frame(width: 120)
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
        .help("Open Now Playing")
        .accessibilityLabel("Now playing: \(track.title) by \(track.artist)")
        .accessibilityHint("Opens the Now Playing window")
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
