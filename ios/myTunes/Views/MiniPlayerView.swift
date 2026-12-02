//
//  MiniPlayerView.swift
//  myTunes
//
//  Docked above the tab bar via `tabViewBottomAccessory`.
//

import SwiftUI

struct MiniPlayerView: View {
    let expand: () -> Void

    @Environment(AppModel.self) private var app
    @Environment(\.tabViewBottomAccessoryPlacement) private var placement

    private var player: PlayerEngine { app.player }

    var body: some View {
        if let track = player.currentTrack {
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
