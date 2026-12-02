//
//  MacNowPlayingView.swift
//  myTunes for Mac
//
//  The Now Playing window: artwork, what it is, where it came from, and the
//  controls that do not fit in the playback bar.
//
//  Deliberately a window rather than a sheet. The phone's `NowPlayingView` is
//  modal because a phone has one screen and it has to be given over to the
//  thing you are doing; a Mac does not, and a player you have to dismiss
//  before you can go back to browsing is a phone habit. Leave it open on a
//  second display, or never open it at all — the playback bar is complete
//  without it.
//
//  Nothing here talks to AVFoundation or the API directly: it reads
//  `PlayerEngine` and calls `AppModel`, the same as the phone's screen does.
//

import SwiftUI

struct MacNowPlayingView: View {
    @Environment(AppModel.self) private var app

    private var player: PlayerEngine { app.player }

    var body: some View {
        ZStack {
            background
            if let track = player.currentTrack {
                VStack(spacing: 0) {
                    artwork(track)
                        .padding(.horizontal, 28)
                        .padding(.top, 24)
                    titleBlock(track)
                        .padding(.horizontal, 28)
                        .padding(.top, 22)
                    Spacer(minLength: 12)
                    upNext
                        .padding(.horizontal, 20)
                        .padding(.bottom, 16)
                }
            } else {
                EmptyStateView(
                    icon: "music.note",
                    title: "Nothing playing",
                    message: "Pick something from your library."
                )
            }
        }
        .frame(minWidth: 340, minHeight: 520)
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

    private var background: some View {
        ZStack {
            Theme.background
            if let track = player.currentTrack {
                Theme.placeholderGradient(for: "\(track.artist) \(track.album)")
                    .opacity(0.45)
                    .blur(radius: 70)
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
        .shadow(color: .black.opacity(0.6), radius: 26, y: 12)
        .overlay {
            if player.isBuffering {
                ProgressView()
                    .controlSize(.large)
                    .tint(.white)
                    .padding(16)
                    .background(.black.opacity(0.35), in: .circle)
            }
        }
    }

    private func titleBlock(_ track: Track) -> some View {
        VStack(spacing: 10) {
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
                MacAirPlayButton(player: player.routingPlayer)
                    .frame(width: 32, height: 32)
                    .help("AirPlay")
                    .accessibilityLabel("AirPlay and output device")
                Button {
                    Task { await app.setFavorite(track, to: !track.favorite) }
                } label: {
                    Image(systemName: track.favorite ? "heart.fill" : "heart")
                        .font(.title3)
                        .foregroundStyle(track.favorite ? Theme.accent : Theme.secondaryText)
                        .frame(width: 32, height: 32)
                        .contentShape(.rect)
                }
                .buttonStyle(.plain)
                .help(track.favorite ? "Remove from favourites" : "Add to favourites")
                .accessibilityLabel(
                    track.favorite ? "Remove from favourites" : "Add to favourites"
                )
            }

            if let quality = track.qualityLabel {
                Text(quality)
                    .font(.caption2)
                    .foregroundStyle(Theme.tertiaryText)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
    }

    /// What is coming, in brief. The full queue — reorder, remove, jump — is
    /// the Queue section in the main window; this is the glance.
    @ViewBuilder
    private var upNext: some View {
        let next = Array(player.upNext.prefix(4))
        if !next.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                Text("Up Next")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(Theme.tertiaryText)
                ForEach(Array(next.enumerated()), id: \.offset) { _, track in
                    HStack(spacing: 8) {
                        Text(track.title)
                            .font(.caption)
                            .foregroundStyle(Theme.secondaryText)
                            .lineLimit(1)
                        Spacer(minLength: 6)
                        Text(track.durationS.asPlaybackDuration)
                            .font(.caption2.monospacedDigit())
                            .foregroundStyle(Theme.tertiaryText)
                    }
                }
                if player.upNext.count > next.count {
                    Text("and \(player.upNext.count - next.count) more")
                        .font(.caption2)
                        .foregroundStyle(Theme.tertiaryText)
                }
            }
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(Theme.surface.opacity(0.7), in: .rect(cornerRadius: 12))
            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Theme.hairline))
        }
    }
}
