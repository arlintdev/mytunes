//
//  MiniPlayerView.swift
//  myTunes
//
//  Docked above the tab bar via `tabViewBottomAccessory`.
//

import SwiftUI

struct MiniPlayerView: View {
    let expand: () -> Void
    /// Opens the device picker. Tapping the bar while it shows another
    /// device's music goes here rather than to Now Playing, which is about
    /// this device's player.
    let showDevices: () -> Void

    @Environment(AppModel.self) private var app
    @Environment(\.tabViewBottomAccessoryPlacement) private var placement

    private var player: PlayerEngine { app.player }

    var body: some View {
        // Another device owning playback wins, even if this one still has a
        // paused song loaded: the bar shows where the music *is*. The handoff
        // used to be a banner at the top of the screen; it lives here now,
        // because "what is playing" is the play bar's whole job.
        if let remote = app.handoff.playingElsewhere, let track = remote.track {
            switch placement {
            case .inline:
                remoteInline(remote, track)
            default:
                remoteExpanded(remote, track)
            }
        } else if let track = player.currentTrack {
            switch placement {
            case .inline:
                inline(track)
            default:
                expanded(track)
            }
        } else {
            EmptyView()
        }
    }

    // MARK: Playing on another device

    private func remoteExpanded(_ device: PlaybackDevice, _ track: Track) -> some View {
        HStack(spacing: 12) {
            Button(action: showDevices) {
                HStack(spacing: 12) {
                    ArtworkView(
                        source: .album(id: track.albumID),
                        seed: "\(track.artist) \(track.album)",
                        size: .sm,
                        shape: .thumbnail
                    )
                    .frame(width: 38, height: 38)
                    .opacity(device.isPlaying ? 1 : 0.6)

                    VStack(alignment: .leading, spacing: 1) {
                        Text(track.title)
                            .font(.subheadline.weight(.medium))
                            .foregroundStyle(Theme.primaryText)
                            .lineLimit(1)
                        // Where it is, in the accent colour: the one line that
                        // says this bar is not this device's player.
                        Label(
                            device.isPlaying ? "Playing on \(device.name)" : "Paused on \(device.name)",
                            systemImage: device.systemImage
                        )
                        .font(.caption2.weight(.medium))
                        .foregroundStyle(Theme.accent)
                        .lineLimit(1)
                    }
                    Spacer(minLength: 0)
                }
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(
                "\(track.title) by \(track.artist), \(device.isPlaying ? "playing" : "paused") on \(device.name)"
            )
            .accessibilityHint("Shows your devices")

            playHereButton
        }
        .padding(.horizontal, 12)
        .overlay(alignment: .bottom) { remoteProgress(device, track) }
    }

    private func remoteInline(_ device: PlaybackDevice, _ track: Track) -> some View {
        HStack(spacing: 8) {
            Button(action: showDevices) {
                HStack(spacing: 8) {
                    Image(systemName: device.systemImage)
                        .font(.caption2)
                        .foregroundStyle(Theme.accent)
                    Text(track.title)
                        .font(.caption.weight(.medium))
                        .foregroundStyle(Theme.primaryText)
                        .lineLimit(1)
                }
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("\(track.title), on \(device.name)")

            playHereButton
        }
        .padding(.horizontal, 10)
    }

    /// Brings the music here, at the second it is at on the other device.
    private var playHereButton: some View {
        Button {
            Task { await app.handoff.takeOver() }
        } label: {
            Group {
                if app.handoff.isTransferring {
                    ProgressView().controlSize(.small)
                } else {
                    Text("Play Here")
                        .font(.caption.weight(.semibold))
                        .padding(.horizontal, 10)
                        .padding(.vertical, 5)
                        .background(Theme.accent, in: .capsule)
                        .foregroundStyle(.white)
                }
            }
            .frame(minWidth: 32, minHeight: 32)
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .disabled(app.handoff.isTransferring)
        .accessibilityLabel("Play here instead")
    }

    /// The other device's progress, carried forward between heartbeats so it
    /// moves smoothly rather than jumping every few seconds.
    private func remoteProgress(_ device: PlaybackDevice, _ track: Track) -> some View {
        TimelineView(.periodic(from: .now, by: 1)) { context in
            GeometryReader { proxy in
                let length = Double(max(track.durationS, 1))
                Rectangle()
                    .fill(Theme.accent.opacity(0.8))
                    .frame(width: proxy.size.width * min(1, device.position(at: context.date) / length), height: 2)
            }
        }
        .frame(height: 2)
        .accessibilityHidden(true)
    }

    // MARK: Expanded (the resting state above the tab bar)

    private func expanded(_ track: Track) -> some View {
        HStack(spacing: 12) {
            Button(action: expand) {
                HStack(spacing: 12) {
                    ArtworkView(
                        source: .album(id: track.albumID),
                        seed: "\(track.artist) \(track.album)",
                        size: .sm,
                        shape: .thumbnail
                    )
                    .frame(width: 38, height: 38)

                    VStack(alignment: .leading, spacing: 1) {
                        Text(track.title)
                            .font(.subheadline.weight(.medium))
                            .foregroundStyle(Theme.primaryText)
                            .lineLimit(1)
                        Text(track.artist)
                            .font(.caption2)
                            .foregroundStyle(Theme.secondaryText)
                            .lineLimit(1)
                    }
                    Spacer(minLength: 0)
                }
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("Now playing: \(track.title) by \(track.artist)")
            .accessibilityHint("Opens the full player")

            Button {
                player.togglePlayPause()
            } label: {
                Group {
                    // A pause icon while nothing is coming out of the speaker
                    // is a lie. Buffering gets a spinner here too, not only on
                    // the now-playing screen, because this bar is what the
                    // user is looking at most of the time.
                    if player.isBuffering {
                        ProgressView().controlSize(.small).tint(Theme.secondaryText)
                    } else {
                        Image(systemName: player.isPlaying ? "pause.fill" : "play.fill")
                            .font(.title3)
                    }
                }
                .frame(width: 32, height: 32)
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(Theme.primaryText)
            .accessibilityLabel(
                player.isBuffering ? "Buffering" : (player.isPlaying ? "Pause" : "Play")
            )

            Button {
                player.next()
            } label: {
                Image(systemName: "forward.fill")
                    .font(.subheadline)
                    .frame(width: 30, height: 32)
                    .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(player.hasNext ? Theme.primaryText : Theme.tertiaryText)
            .disabled(!player.hasNext)
            .accessibilityLabel("Next track")
        }
        .padding(.horizontal, 12)
        .overlay(alignment: .bottom) {
            // A hairline progress line, so the mini player says how far in you are.
            GeometryReader { proxy in
                Rectangle()
                    .fill(Theme.accent)
                    .frame(width: proxy.size.width * player.progressFraction, height: 2)
            }
            .frame(height: 2)
            .accessibilityHidden(true)
        }
    }

    // MARK: Inline (the compact state beside the tab bar)

    private func inline(_ track: Track) -> some View {
        HStack(spacing: 8) {
            Button(action: expand) {
                HStack(spacing: 8) {
                    ArtworkView(
                        source: .album(id: track.albumID),
                        seed: "\(track.artist) \(track.album)",
                        size: .sm,
                        shape: .micro
                    )
                    .frame(width: 24, height: 24)
                    Text(track.title)
                        .font(.caption.weight(.medium))
                        .foregroundStyle(Theme.primaryText)
                        .lineLimit(1)
                }
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("Now playing: \(track.title)")

            Button {
                player.togglePlayPause()
            } label: {
                Image(systemName: player.isPlaying ? "pause.fill" : "play.fill")
                    .font(.footnote)
            }
            .buttonStyle(.plain)
            .foregroundStyle(Theme.primaryText)
            .accessibilityLabel(player.isPlaying ? "Pause" : "Play")
        }
        .padding(.horizontal, 10)
    }
}
