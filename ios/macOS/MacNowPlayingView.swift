//
//  MacNowPlayingView.swift
//  myTunes for Mac
//
//  Now Playing, inside the main window: the video (or the artwork) as large
//  as the window allows, what it is beside it, and what comes next. The
//  playback bar stays underneath, so the transport is where it always is.
//
//  It used to be a window of its own. A second window that pops up over the
//  library is one more thing to move out of the way, and a video in a
//  380-point window is a thumbnail; here the library window turns to the
//  song the way it turns to an album, and turns back with the same click.
//
//  Nothing here talks to AVFoundation or the API directly: it reads
//  `PlayerEngine` and calls `AppModel`, the same as the phone's screen does.
//

import SwiftUI

struct MacNowPlayingView: View {
    @Environment(AppModel.self) private var app

    /// Back to the library.
    let close: () -> Void
    /// The whole window, given to the video.
    let fillWindow: () -> Void
    /// The window's full screen, given to the video.
    let enterFullScreen: () -> Void

    private var player: PlayerEngine { app.player }

    var body: some View {
        ZStack {
            background
            if let track = player.currentTrack {
                VStack(spacing: 0) {
                    topBar
                    HStack(alignment: .center, spacing: 32) {
                        VStack(spacing: 14) {
                            media(track)
                                .frame(maxWidth: .infinity, maxHeight: .infinity)
                            videoSwitch(track)
                        }
                        .frame(maxWidth: .infinity)

                        VStack(alignment: .leading, spacing: 18) {
                            titleBlock(track)
                            upNext
                        }
                        .frame(width: 300)
                    }
                    .padding(.horizontal, 32)
                    .padding(.bottom, 28)
                }
            }
        }
        .onKeyPress(.escape) { close(); return .handled }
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

    private var topBar: some View {
        HStack {
            Button(action: close) {
                Label("Library", systemImage: "chevron.down")
                    .font(.subheadline.weight(.semibold))
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(Theme.surfaceRaised.opacity(0.7), in: .capsule)
                    .contentShape(.capsule)
            }
            .buttonStyle(.plain)
            .foregroundStyle(Theme.secondaryText)
            .help("Back to the library (Esc)")
            .accessibilityLabel("Close Now Playing")
            Spacer()
        }
        .padding(.horizontal, 20)
        .padding(.top, 14)
        .padding(.bottom, 8)
    }

    private var background: some View {
        ZStack {
            Theme.background
            if let track = player.currentTrack {
                Theme.placeholderGradient(for: "\(track.artist) \(track.album)")
                    .opacity(0.45)
                    .blur(radius: 90)
            }
        }
        .ignoresSafeArea()
    }

    /// The video, while one is playing; the artwork otherwise.
    @ViewBuilder private func media(_ track: Track) -> some View {
        if player.isPlayingVideo {
            VideoSurface(player: player.videoPlayer)
                .aspectRatio(track.videoAspect, contentMode: .fit)
                .background(.black)
                .clipShape(.rect(cornerRadius: 12, style: .continuous))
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
                .overlay(alignment: .bottomTrailing) {
                    HStack(spacing: 8) {
                        videoButton("macwindow", help: "Fill Window", label: "Fill the window with the video", action: fillWindow)
                        videoButton("arrow.up.left.and.arrow.down.right", help: "Full Screen", label: "Full screen", action: enterFullScreen)
                    }
                    .padding(10)
                }
                // A double click makes the video bigger by one step, the
                // way a double click in the filled window takes it back.
                .onTapGesture(count: 2, perform: fillWindow)
                .accessibilityLabel("Music video for \(track.title)")
                .transition(.opacity)
        } else {
            artwork(track)
                .frame(maxWidth: 520, maxHeight: 520)
                .transition(.opacity)
        }
    }

    private func videoButton(_ symbol: String, help: String, label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: symbol)
                .font(.footnote.weight(.bold))
                .foregroundStyle(.white)
                .frame(width: 30, height: 30)
                .background(.black.opacity(0.45), in: .circle)
                .contentShape(.circle)
        }
        .buttonStyle(.plain)
        .help(help)
        .accessibilityLabel(label)
    }

    /// Video or audio, for a song that has a video. The same switch as the
    /// phone's Now Playing.
    @ViewBuilder private func videoSwitch(_ track: Track) -> some View {
        if track.hasVideo, app.videoPolicy.setting != .off, app.videoPolicy.allowed {
            Button {
                withAnimation(.easeInOut(duration: 0.25)) { player.prefersVideo.toggle() }
            } label: {
                Label(
                    player.isPlayingVideo ? "Audio Only" : "Watch Video",
                    systemImage: player.isPlayingVideo ? "music.note" : "play.rectangle"
                )
                .font(.footnote.weight(.semibold))
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .background(Theme.surfaceRaised.opacity(0.8), in: .capsule)
            }
            .buttonStyle(.plain)
            .foregroundStyle(Theme.primaryText)
            .help(player.isPlayingVideo ? "Play the song without its video" : "Play the song's music video")
        }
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
                    }
                    .menuStyle(.borderlessButton)
                    .menuIndicator(.hidden)
                    .fixedSize()
                    .frame(width: 32, height: 32)
                    .help("More")
                    .accessibilityLabel("More")
                }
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
        let next = Array(player.upNext.prefix(8))
        if !next.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                Text("Up Next")
                    .font(.caption.weight(.semibold))
                    .foregroundStyle(Theme.tertiaryText)
                if let station = player.station {
                    Label(
                        station.isDownloading ? "\(station.title) · Finding new songs…" : station.title,
                        systemImage: "dot.radiowaves.left.and.right"
                    )
                    .font(.caption)
                    .foregroundStyle(Theme.accent)
                    .lineLimit(1)
                }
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
