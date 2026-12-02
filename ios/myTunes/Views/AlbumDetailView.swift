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
    @State private var sharing: ShareTarget?
    @State private var pendingDeletion: Track?

    /// Navigation can hand us a stub album — a search result marked
    /// `in_library` only carries `album_id`, a title and an artist — so prefer
    /// the fully loaded record once `GET /library/albums/{id}` returns.
    private var resolved: Album { model?.detail?.album ?? album }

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
                        play: { app.player.play(model.tracks, source: resolved.title) },
                        shuffle: { app.player.play(model.tracks, source: resolved.title, shuffled: true) }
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
        .navigationTitle(resolved.title)
        // Presented by the screen, not by the row that asked. See
        // `deleteTrackConfirmation` for why that distinction is the fix.
        .deleteTrackConfirmation(for: $pendingDeletion) { track in
            guard let model else { return }
            Task {
                if await model.delete(track) {
                    app.player.forgetDeletedTrack(trackID: track.id)
                }
            }
        }
        .compactNavigationTitle()
        .toolbar {
            ToolbarItem(placement: .barTrailing) {
                Menu {
                    Button("Add to Queue", systemImage: "text.append") {
                        app.player.appendToQueue(model?.tracks ?? [])
                    }
                    Button("Add to Playlist…", systemImage: "music.note.list") {
                        showingPlaylistPicker = true
                    }
                    // Sharing a whole album is the common case — "the kids can
                    // have this one" — so it is here, one tap from the album.
                    if app.familyAdmin != nil {
                        Divider()
                        Button("Share with…", systemImage: "person.2") {
                            sharing = ShareTarget(kind: .album, id: album.id, title: album.title)
                        }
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
        .sheet(item: $sharing) { ShareSheet(target: $0) }
        .refreshable { await model?.reload() }
        .task {
            if model == nil {
                model = AlbumDetailViewModel(api: app.api, albumID: album.id, offline: app.offline)
            }
            await model?.load()
        }
        // Changed elsewhere — an agent, another device, a finished request —
        // while this screen is open: show it. See LiveUpdates.
        .onChange(of: app.live.library) { _, _ in Task { await model?.reload() } }
        .onChange(of: app.live.favorites) { _, _ in Task { await model?.reload() } }
    }

    private var header: some View {
        VStack(spacing: 14) {
            ArtworkView(
                source: .album(id: resolved.id),
                seed: "\(resolved.artist) \(resolved.title)",
                size: .lg,
                shape: .detail
            )
            .aspectRatio(1, contentMode: .fit)
            .frame(maxWidth: 280, maxHeight: 280)
            .shadow(color: .black.opacity(0.55), radius: 22, y: 12)
            .padding(.top, 8)

            VStack(spacing: 5) {
                Text(resolved.title)
                    .font(.title2.bold())
                    .multilineTextAlignment(.center)
                    .foregroundStyle(Theme.primaryText)
                Text(resolved.artist)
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
        if let year = resolved.year { parts.append(String(year)) }
        // A stub album reports 0 tracks until the detail lands; fall back to
        // what we have actually loaded.
        let count = resolved.trackCount > 0 ? resolved.trackCount : (model?.tracks.count ?? 0)
        if count > 0 { parts.append("\(count) track\(count == 1 ? "" : "s")") }
        let duration = resolved.durationS > 0
            ? resolved.durationS
            : (model?.tracks.reduce(0) { $0 + $1.durationS } ?? 0)
        if duration > 0 { parts.append(duration.asApproximateDuration) }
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
                            },
                            onDelete: app.canDelete ? { pendingDeletion = track } : nil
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
            if let added = resolved.addedAt {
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
        app.player.play(model.tracks, startingAt: index, source: resolved.title)
    }
}
