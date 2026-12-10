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

    @Environment(\.isSideways) private var isSideways

    var body: some View {
        Group {
            if isSideways {
                sideways
            } else {
                upright
            }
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
                    if app.canRequestVideos {
                        Button("Find Music Videos", systemImage: "play.rectangle") {
                            Task { await app.findVideos(forAlbum: album) }
                        }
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
        // Changed elsewhere — an agent, another device, something Wanted arriving —
        // while this screen is open: show it. See LiveUpdates.
        .onChange(of: app.live.library) { _, _ in Task { await model?.reload() } }
        .onChange(of: app.live.favorites) { _, _ in Task { await model?.reload() } }
    }

    private var upright: some View {
        ScrollView {
            VStack(spacing: 20) {
                header
                if let model {
                    playButtons(model)
                    tracks(model)
                }
            }
            .padding(.bottom, 28)
        }
    }

    /// A phone on its side: the album on the left, its songs on the right,
    /// each scrolling on its own. Stacked, the artwork alone would fill the
    /// screen and the first song would be a scroll away.
    private var sideways: some View {
        HStack(spacing: 0) {
            ScrollView {
                VStack(spacing: 16) {
                    header
                    if let model { playButtons(model) }
                }
                .padding(.vertical, 12)
            }
            .scrollBounceBehavior(.basedOnSize)
            .containerRelativeFrame(.horizontal) { width, _ in width * 0.4 }

            ScrollView {
                VStack(spacing: 12) {
                    if let model { tracks(model) }
                }
                .padding(.vertical, 12)
            }
        }
    }

    @ViewBuilder
    private func playButtons(_ model: AlbumDetailViewModel) -> some View {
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
    }

    @ViewBuilder
    private func tracks(_ model: AlbumDetailViewModel) -> some View {
        if model.isLoading && model.tracks.isEmpty {
            ProgressView().padding(.top, 30)
        } else {
            trackList(model)
        }
        footer
    }

    private var header: some View {
        // Sideways, the artwork sits beside the titles rather than above
        // them: stacked, the two take the whole height of the screen, and
        // Play ends up under the mini player.
        let layout = compact
            ? AnyLayout(HStackLayout(alignment: .center, spacing: 16))
            : AnyLayout(VStackLayout(spacing: 14))
        return layout {
            ArtworkView(
                source: .album(id: resolved.id),
                seed: "\(resolved.artist) \(resolved.title)",
                size: .lg,
                shape: .detail
            )
            .aspectRatio(1, contentMode: .fit)
            .frame(maxWidth: compact ? 120 : 280, maxHeight: compact ? 120 : 280)
            .shadow(color: .black.opacity(0.55), radius: 22, y: 12)
            .padding(.top, compact ? 0 : 8)

            VStack(alignment: compact ? .leading : .center, spacing: 5) {
                Text(resolved.title)
                    .font(compact ? .title3.bold() : .title2.bold())
                    .multilineTextAlignment(compact ? .leading : .center)
                    .foregroundStyle(Theme.primaryText)
                artistLine
                Text(subtitle)
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
            }
            .frame(maxWidth: compact ? .infinity : nil, alignment: .leading)
            .padding(.horizontal, compact ? 0 : 24)
        }
        .padding(.horizontal, compact ? 16 : 0)
    }

    /// The artist's name, which opens their page. A stub album from a search
    /// result has no artist id until the detail loads, so it is plain text
    /// until then.
    @ViewBuilder
    private var artistLine: some View {
        let name = Text(resolved.artist)
            .font(.headline)
            .foregroundStyle(Theme.accent)
        if resolved.artistID > 0 {
            NavigationLink(value: Artist(id: resolved.artistID, name: resolved.artist, albumCount: 0, trackCount: 0)) {
                name
            }
            .buttonStyle(.plain)
            .accessibilityHint("Opens the artist")
        } else {
            name
        }
    }

    private var compact: Bool { isSideways }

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
        app.player.play(model.tracks, startingAt: index, source: resolved.title, picked: true)
    }
}
