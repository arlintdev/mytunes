//
//  AlbumDetailView.swift
//  myTunes
//

import SwiftUI

struct AlbumDetailView: View {
    let album: Album

    @Environment(AppModel.self) private var app
    @State private var model: AlbumDetailViewModel?
    @State private var showingPlaylistPicker = false

    var body: some View {
        ScrollView {
            VStack(spacing: 20) {
                header

                if let model {
                    if let error = model.errorMessage {
                        InlineErrorView(message: error) { Task { await model.reload() } }
                            .padding(.horizontal, 16)
                    }

                    PlayShuffleButtons(
                        play: { app.player.play(model.tracks, source: album.title) },
                        shuffle: { app.player.play(model.tracks, source: album.title, shuffled: true) }
                    )
                    .padding(.horizontal, 16)
                    .disabled(model.tracks.isEmpty)

                    if model.isLoading && model.tracks.isEmpty {
                        ProgressView().padding(.top, 30)
                    } else {
                        trackList(model)
                    }

                    footer
                }
            }
            .padding(.bottom, 28)
        }
        .myTunesBackground()
        .navigationTitle(album.title)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .topBarTrailing) {
                Menu {
                    Button("Add to Queue", systemImage: "text.append") {
                        app.player.appendToQueue(model?.tracks ?? [])
                    }
                    Button("Add to Playlist…", systemImage: "music.note.list") {
                        showingPlaylistPicker = true
                    }
                } label: {
                    Label("More", systemImage: "ellipsis.circle")
                }
                .accessibilityLabel("More album actions")
            }
        }
        .sheet(isPresented: $showingPlaylistPicker) {
            AddToPlaylistSheet(trackIDs: (model?.tracks ?? []).map(\.id))
        }
        .refreshable { await model?.reload() }
        .task {
            if model == nil { model = AlbumDetailViewModel(api: app.api, albumID: album.id) }
            await model?.load()
        }
    }

    private var header: some View {
        VStack(spacing: 14) {
            ArtworkView(
                source: .album(id: album.id),
                seed: "\(album.artist) \(album.title)",
                size: .lg,
                cornerRadius: 14
            )
            .frame(maxWidth: 280)
            .aspectRatio(1, contentMode: .fit)
            .shadow(color: .black.opacity(0.55), radius: 22, y: 12)
            .padding(.top, 8)

            VStack(spacing: 5) {
                Text(album.title)
                    .font(.title2.bold())
                    .multilineTextAlignment(.center)
                    .foregroundStyle(Theme.primaryText)
                Text(album.artist)
                    .font(.headline)
                    .foregroundStyle(Theme.accent)
                Text(subtitle)
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
            }
            .padding(.horizontal, 24)
        }
    }

    private var subtitle: String {
        var parts: [String] = []
        if let year = album.year { parts.append(String(year)) }
        parts.append("\(album.trackCount) track\(album.trackCount == 1 ? "" : "s")")
        if album.durationS > 0 { parts.append(album.durationS.asApproximateDuration) }
        return parts.joined(separator: " · ")
    }

    @ViewBuilder
    private func trackList(_ model: AlbumDetailViewModel) -> some View {
        LazyVStack(spacing: 0) {
            ForEach(model.discs, id: \.disc) { group in
                if model.isMultiDisc {
                    Text("Disc \(group.disc)")
                        .font(.caption.weight(.semibold))
                        .foregroundStyle(Theme.tertiaryText)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 16)
                        .padding(.top, 14)
                        .padding(.bottom, 6)
                }
                ForEach(group.tracks) { track in
                    VStack(spacing: 0) {
                        TrackRow(
                            track: track,
                            isCurrent: app.player.currentTrack?.id == track.id,
                            onPlay: { play(track, in: model) },
                            onToggleFavorite: {
                                Task {
                                    await model.toggleFavorite(track)
                                    app.player.updateFavorite(trackID: track.id, favorite: !track.favorite)
                                }
                            }
                        )
                        .padding(.horizontal, 16)
                        .padding(.vertical, 11)
                        Divider().overlay(Theme.hairline).padding(.leading, 54)
                    }
                }
            }
        }
    }

    private var footer: some View {
        VStack(spacing: 2) {
            if let added = album.addedAt {
                Text("Added \(added.formatted(date: .abbreviated, time: .omitted))")
            }
            if let format = model?.tracks.first?.format {
                Text(format.uppercased())
            }
        }
        .font(.caption2)
        .foregroundStyle(Theme.tertiaryText)
        .padding(.top, 14)
    }

    private func play(_ track: Track, in model: AlbumDetailViewModel) {
        guard let index = model.tracks.firstIndex(of: track) else { return }
        app.player.play(model.tracks, startingAt: index, source: album.title)
    }
}
