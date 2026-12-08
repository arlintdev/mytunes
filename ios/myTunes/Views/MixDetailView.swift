//
//  MixDetailView.swift
//  myTunes
//
//  The pages Home opens that are lists of songs rather than albums: a mix,
//  Liked Songs — and Rediscover's full list, which is albums but is paged.
//
//  A mix plays like an album: Play, Shuffle, or tap a song to start there, and
//  the queue is labelled with the mix's title so Now Playing can say where the
//  music came from.
//

import SwiftUI

// MARK: - Mix

struct MixDetailView: View {
    let mix: Mix

    @Environment(AppModel.self) private var app
    @State private var detail: MixDetail?
    @State private var isLoading = false
    @State private var errorMessage: String?

    /// The server's copy once loaded — it can say more than the card did.
    private var resolved: Mix { detail?.mix ?? mix }
    private var tracks: [Track] { detail?.tracks ?? [] }

    var body: some View {
        TrackCollectionPage(
            title: resolved.title,
            subtitle: resolved.subtitle,
            detail: summary,
            tracks: tracks,
            isLoading: isLoading && detail == nil,
            errorMessage: errorMessage,
            source: resolved.title,
            retry: { Task { await load() } },
            onToggleFavorite: { track in Task { await toggle(track) } },
            artwork: { MixArtwork(mix: resolved, size: .md, shape: .detail) }
        )
        .refreshable { await load() }
        .task { if detail == nil { await load() } }
        // A favourite changed elsewhere shows its heart here too.
        .onChange(of: app.live.favorites) { _, _ in Task { await load() } }
    }

    private var summary: String {
        let count = detail?.tracks.count ?? resolved.trackCount
        guard count > 0 else { return "" }
        var parts = ["\(count) song\(count == 1 ? "" : "s")"]
        let duration = tracks.reduce(0) { $0 + $1.durationS }
        if duration > 0 { parts.append(duration.asApproximateDuration) }
        return parts.joined(separator: " · ")
    }

    private func toggle(_ track: Track) async {
        guard await app.setFavorite(track, to: !track.favorite),
              let index = detail?.tracks.firstIndex(of: track) else { return }
        detail?.tracks[index].favorite.toggle()
    }

    private func load() async {
        isLoading = true
        errorMessage = nil
        do {
            detail = try await app.api.mix(id: mix.id)
        } catch is CancellationError {
        } catch let error as APIError where error.isNotFound {
            // A home mix that dropped below five songs, or yesterday's daily
            // mix opened from a screen left open overnight.
            errorMessage = "This mix has changed since Home was loaded. Go back and pull to refresh."
        } catch {
            app.handle(error)
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }
}

// MARK: - Liked Songs

/// Every favourite, as one list to play. The Library's Favourites section is
/// the same songs; this is the page Home's Liked Songs tile opens.
struct LikedSongsView: View {
    @Environment(AppModel.self) private var app
    @State private var tracks: [Track] = []
    @State private var hasLoaded = false
    @State private var isLoading = false
    @State private var errorMessage: String?

    var body: some View {
        TrackCollectionPage(
            title: "Liked Songs",
            subtitle: "",
            detail: hasLoaded ? "\(tracks.count) song\(tracks.count == 1 ? "" : "s")" : "",
            tracks: tracks,
            isLoading: isLoading && !hasLoaded,
            errorMessage: errorMessage,
            source: "Liked Songs",
            emptyMessage: "Swipe a song or hold it to add it here.",
            retry: { Task { await load() } },
            onToggleFavorite: { track in Task { await toggle(track) } },
            artwork: { LikedSongsArtwork().clipShape(ArtworkShape.detail.clipShape) }
        )
        .refreshable { await load() }
        .task { if !hasLoaded { await load() } }
        .onChange(of: app.live.favorites) { _, _ in Task { await load() } }
    }

    private func load() async {
        isLoading = true
        errorMessage = nil
        do {
            tracks = try await app.api.favorites(limit: 500, offset: 0).items
            hasLoaded = true
        } catch is CancellationError {
        } catch {
            app.handle(error)
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    /// Unliking from Liked Songs takes the song off the page, which is what
    /// the person just asked for.
    private func toggle(_ track: Track) async {
        guard await app.setFavorite(track, to: !track.favorite) else { return }
        if track.favorite {
            tracks.removeAll { $0.id == track.id }
        } else if let index = tracks.firstIndex(of: track) {
            tracks[index].favorite = true
        }
    }
}

// MARK: - Shared page

/// A header, Play and Shuffle, and the songs: the shape of every list of
/// songs Home opens.
private struct TrackCollectionPage<Art: View>: View {
    let title: String
    let subtitle: String
    let detail: String
    let tracks: [Track]
    let isLoading: Bool
    let errorMessage: String?
    /// What the queue says it is playing from.
    let source: String
    var emptyMessage = "There is nothing in this mix right now."
    let retry: () -> Void
    let onToggleFavorite: (Track) -> Void
    @ViewBuilder let artwork: () -> Art

    @Environment(AppModel.self) private var app
    @Environment(\.isSideways) private var isSideways

    var body: some View {
        ScrollView {
            VStack(spacing: 20) {
                header

                if let errorMessage {
                    InlineErrorView(message: errorMessage, retry: retry)
                        .padding(.horizontal, 16)
                }

                PlayShuffleButtons(
                    play: { app.player.play(tracks, source: source) },
                    shuffle: { app.player.play(tracks, source: source, shuffled: true) }
                )
                .padding(.horizontal, 16)
                .disabled(tracks.isEmpty)

                if isLoading {
                    ProgressView().padding(.top, 30)
                } else if tracks.isEmpty, errorMessage == nil {
                    EmptyStateView(icon: "music.note", title: "No songs", message: emptyMessage)
                } else {
                    LazyVStack(spacing: 0) {
                        ForEach(Array(tracks.enumerated()), id: \.element.id) { index, track in
                            VStack(spacing: 0) {
                                TrackRow(
                                    track: track,
                                    showsArtwork: true,
                                    showsAlbum: true,
                                    isCurrent: app.player.currentTrack?.id == track.id,
                                    onPlay: { app.player.play(tracks, startingAt: index, source: source) },
                                    onToggleFavorite: { onToggleFavorite(track) }
                                )
                                .padding(.horizontal, 16)
                                .padding(.vertical, 8)
                                Divider().overlay(Theme.hairline).padding(.leading, 72)
                            }
                        }
                    }
                }
            }
            .padding(.bottom, 28)
        }
        .myTunesBackground()
        .navigationTitle(title)
        .compactNavigationTitle()
    }

    private var header: some View {
        VStack(spacing: 12) {
            artwork()
                .frame(width: isSideways ? 120 : 230, height: isSideways ? 120 : 230)
                .shadow(color: .black.opacity(0.55), radius: 22, y: 12)
                .padding(.top, 8)
            Text(title)
                .font(.title2.bold())
                .foregroundStyle(Theme.primaryText)
                .multilineTextAlignment(.center)
            if !subtitle.isEmpty {
                Text(subtitle)
                    .font(.subheadline)
                    .foregroundStyle(Theme.secondaryText)
                    .multilineTextAlignment(.center)
            }
            if !detail.isEmpty {
                Text(detail)
                    .font(.caption)
                    .foregroundStyle(Theme.tertiaryText)
            }
        }
        .padding(.horizontal, 24)
    }
}

// MARK: - Rediscover

/// Every album worth coming back to, best first, a page at a time (§19.5).
struct RediscoverView: View {
    @Environment(AppModel.self) private var app
    @State private var items: [RecAlbum] = []
    @State private var total = 0
    @State private var isLoading = false
    @State private var hasLoaded = false
    @State private var errorMessage: String?

    private let pageSize = 30

    var body: some View {
        List {
            if let errorMessage {
                InlineErrorView(message: errorMessage) { Task { await loadMore() } }
                    .listRowBackground(Theme.background)
            }
            ForEach(items) { rec in
                NavigationLink(value: rec.album) {
                    RediscoverRow(rec: rec)
                }
                .albumPlayMenu(rec.album)
                .listRowBackground(Theme.background)
                .listRowSeparatorTint(Theme.hairline)
                .onAppear {
                    // The next page as the last row comes into view.
                    if rec.id == items.last?.id { Task { await loadMore() } }
                }
            }
            if isLoading {
                ProgressView()
                    .frame(maxWidth: .infinity)
                    .listRowBackground(Theme.background)
            } else if hasLoaded, items.isEmpty {
                EmptyStateView(
                    icon: "clock.arrow.circlepath",
                    title: "Nothing to rediscover",
                    message: "Albums you have not played in a while show up here."
                )
                .listRowBackground(Theme.background)
            }
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .myTunesBackground()
        .navigationTitle("Rediscover")
        .compactNavigationTitle()
        .refreshable { await reload() }
        .task { if !hasLoaded { await loadMore() } }
    }

    private func reload() async {
        items = []
        total = 0
        hasLoaded = false
        await loadMore()
    }

    private func loadMore() async {
        guard !isLoading, !hasLoaded || items.count < total else { return }
        isLoading = true
        errorMessage = nil
        do {
            let page = try await app.api.rediscover(limit: pageSize, offset: items.count)
            // De-duplicated by id: a page boundary that moved between two
            // requests must not show an album twice.
            let seen = Set(items.map(\.id))
            items += page.items.filter { !seen.contains($0.id) }
            total = page.items.isEmpty ? items.count : page.total
            hasLoaded = true
        } catch is CancellationError {
        } catch {
            app.handle(error)
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }
}

private struct RediscoverRow: View {
    let rec: RecAlbum

    var body: some View {
        HStack(spacing: 12) {
            ArtworkView(
                source: .album(id: rec.album.id),
                seed: "\(rec.album.artist) \(rec.album.title)",
                size: .sm,
                shape: .row
            )
            .frame(width: 56, height: 56)
            VStack(alignment: .leading, spacing: 2) {
                Text(rec.album.title)
                    .font(.body.weight(.medium))
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(1)
                Text(rec.album.artist)
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
                    .lineLimit(1)
                if let reason = rec.reason {
                    Text(reason)
                        .font(.caption2)
                        .foregroundStyle(Theme.tertiaryText)
                        .lineLimit(2)
                }
            }
        }
        .padding(.vertical, 4)
        .accessibilityElement(children: .combine)
    }
}
