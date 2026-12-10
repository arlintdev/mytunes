//
//  LibraryView.swift
//  myTunes
//
//  Albums, artists, every song, and favourites. Album art gets room to breathe.
//
//  Songs lives in this tab's segmented control rather than in the bottom bar:
//  a flat list of tracks is a view of the library, not a peer of it, and the
//  bottom bar is already four items — one of which (Search) only exists when
//  the server has a provider that can search, so it shrinks rather than grows.
//

import SwiftUI

struct LibraryView: View {
    @Binding var path: NavigationPath

    @Environment(AppModel.self) private var app
    @State private var showingSettings = false
    @State private var pendingDeletion: Track?

    @Environment(\.isSideways) private var isSideways

    /// Sideways, smaller tiles: the same 150-point minimum makes four covers
    /// so tall that one row fills the screen.
    private var columns: [GridItem] {
        [GridItem(.adaptive(minimum: isSideways ? 120 : 150, maximum: isSideways ? 160 : 240), spacing: 16)]
    }

    var body: some View {
        @Bindable var model = app.tabs.library
        NavigationStack(path: $path) {
            content(model)
            .myTunesBackground()
            .navigationTitle("Library")
            // Presented by the screen, not by the row that asked. See
            // `deleteTrackConfirmation` for why that distinction is the fix.
            .deleteTrackConfirmation(for: $pendingDeletion) { track in
                Task { await delete(track, in: app.tabs.library) }
            }
            .toolbar {
                ToolbarItem(placement: .barTrailing) {
                    Button("Settings", systemImage: "gearshape") { showingSettings = true }
                        .accessibilityLabel("Settings")
                }
                if model.section == .albums {
                    ToolbarItem(placement: .barLeading) {
                        Menu {
                            Picker("Sort", selection: Binding(
                                get: { model.sort },
                                set: { newValue in Task { await model.resort(to: newValue) } }
                            )) {
                                ForEach(AlbumSort.allCases) { Text($0.label).tag($0) }
                            }
                        } label: {
                            Label("Sort", systemImage: "arrow.up.arrow.down")
                        }
                        .accessibilityLabel("Sort albums")
                    }
                }
                if model.section == .songs {
                    ToolbarItem(placement: .barLeading) {
                        Menu {
                            Picker("Sort", selection: $model.trackSort) {
                                ForEach(LibraryViewModel.TrackSort.allCases) {
                                    Text($0.label).tag($0)
                                }
                            }
                        } label: {
                            Label("Sort", systemImage: "arrow.up.arrow.down")
                        }
                        .accessibilityLabel("Sort songs")
                    }
                }
            }
            .navigationDestination(for: Album.self) { AlbumDetailView(album: $0) }
            .navigationDestination(for: Artist.self) { ArtistDetailView(artist: $0) }
            .catalogDestinations()
            .sheet(isPresented: $showingSettings) { SettingsView() }
        }
        .task { await model.load() }
    }

    @ViewBuilder
    private func content(_ model: LibraryViewModel) -> some View {
        ScrollView {
            VStack(spacing: 18) {
                Picker("Section", selection: Binding(
                    get: { model.section },
                    set: { model.section = $0 }
                )) {
                    ForEach(LibraryViewModel.Section.allCases) { Text($0.label).tag($0) }
                }
                .pickerStyle(.segmented)
                // The Mac draws a segmented picker's label beside it; the
                // segments say what they are.
                .labelsHidden()
                .padding(.horizontal, 16)

                if let error = model.errorMessage {
                    InlineErrorView(message: error) { Task { await model.reload() } }
                        .padding(.horizontal, 16)
                }

                if model.isLoading && !model.hasLoadedOnce {
                    ProgressView("Loading your library…")
                        .padding(.top, 60)
                } else {
                    switch model.section {
                    case .albums: albumGrid(model)
                    case .artists: artistList(model)
                    case .songs: songsList(model)
                    case .favorites: favoritesList(model)
                    }
                }
            }
            .padding(.bottom, 24)
        }
        .scrollDismissesKeyboard(.immediately)
        .refreshable { await model.reload() }
        .librarySearchable(
            text: Binding(get: { model.filter }, set: { model.filter = $0 }),
            prompt: "Filter your library"
        )
    }

    // MARK: Albums

    @ViewBuilder
    private func albumGrid(_ model: LibraryViewModel) -> some View {
        if model.filteredAlbums.isEmpty {
            EmptyStateView(
                icon: "square.stack.3d.up.slash",
                title: model.albums.isEmpty ? "Nothing here yet" : "No matches",
                message: model.albums.isEmpty
                    ? "Search for something and tap Want. It will show up here once the server has it."
                    : "No album matches “\(model.filter)”."
            )
        } else {
            LazyVGrid(columns: columns, spacing: 20) {
                ForEach(model.filteredAlbums) { album in
                    NavigationLink(value: album) {
                        AlbumTile(album: album)
                    }
                    .buttonStyle(.plain)
                    .contextMenu {
                        Button("Play", systemImage: "play.fill") {
                            Task { await playAlbum(album, shuffled: false) }
                        }
                        Button("Shuffle", systemImage: "shuffle") {
                            Task { await playAlbum(album, shuffled: true) }
                        }
                        Button("Add to Queue", systemImage: "text.append") {
                            Task { await queueAlbum(album) }
                        }
                    }
                }
            }
            .padding(.horizontal, 16)
        }
    }

    // MARK: Artists

    @ViewBuilder
    private func artistList(_ model: LibraryViewModel) -> some View {
        if model.filteredArtists.isEmpty {
            EmptyStateView(
                icon: "person.2.slash",
                title: "No artists",
                message: "Artists appear once the server has scanned something into the library."
            )
        } else {
            LazyVStack(spacing: 0) {
                ForEach(model.filteredArtists) { artist in
                    NavigationLink(value: artist) {
                        HStack(spacing: 14) {
                            ArtworkView(
                                source: .path(artist.artURL),
                                seed: artist.name,
                                size: .sm,
                                shape: .circle,
                                glyph: "person.fill"
                            )
                            .frame(width: 52, height: 52)

                            VStack(alignment: .leading, spacing: 2) {
                                Text(artist.name)
                                    .font(.body.weight(.medium))
                                    .foregroundStyle(Theme.primaryText)
                                Text("\(artist.albumCount) album\(artist.albumCount == 1 ? "" : "s") · \(artist.trackCount) tracks")
                                    .font(.caption)
                                    .foregroundStyle(Theme.secondaryText)
                            }
                            Spacer()
                            Image(systemName: "chevron.right")
                                .font(.caption.weight(.semibold))
                                .foregroundStyle(Theme.tertiaryText)
                        }
                        .padding(.vertical, 8)
                        .padding(.horizontal, 16)
                        .contentShape(.rect)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("\(artist.name), \(artist.albumCount) albums, \(artist.trackCount) tracks")
                    Divider().overlay(Theme.hairline).padding(.leading, 82)
                }
            }
        }
    }

    // MARK: Songs

    /// Every track in the library, flat.
    ///
    /// Tapping a row plays it *and queues the rest of the list below it, in the
    /// order shown* — a songs list that plays one track and stops is the usual
    /// mistake. `model.filteredTracks` is evaluated once here and handed to the
    /// player whole, so the queue is exactly what the user can see.
    @ViewBuilder
    private func songsList(_ model: LibraryViewModel) -> some View {
        let tracks = model.filteredTracks
        if tracks.isEmpty {
            EmptyStateView(
                icon: "music.note",
                title: model.tracks.isEmpty ? "No songs yet" : "No matches",
                message: model.tracks.isEmpty
                    ? "Anything the server scans into the library shows up here."
                    : "No song matches “\(model.filter)”."
            )
        } else {
            VStack(spacing: 12) {
                PlayShuffleButtons(
                    play: { app.player.play(tracks, source: "Songs") },
                    shuffle: { app.player.play(tracks, source: "Songs", shuffled: true) }
                )
                .padding(.horizontal, 16)

                List {
                    ForEach(Array(tracks.enumerated()), id: \.element.id) { index, track in
                        TrackRow(
                            track: track,
                            showsArtwork: true,
                            showsAlbum: true,
                            isCurrent: app.player.currentTrack?.id == track.id,
                            onPlay: {
                                app.player.play(tracks, startingAt: index, source: "Songs", picked: true)
                            },
                            onToggleFavorite: { Task { await model.toggleFavorite(track) } },
                            onDelete: app.canDelete ? { pendingDeletion = track } : nil
                        )
                        .listRowBackground(Theme.background)
                        .listRowSeparatorTint(Theme.hairline)
                    }

                    if model.tracksTruncated {
                        Text("Showing the first \(tracks.count) songs. Filter to narrow the list.")
                            .font(.footnote)
                            .foregroundStyle(Theme.tertiaryText)
                            .frame(maxWidth: .infinity, alignment: .center)
                            .listRowBackground(Theme.background)
                    }
                }
                .listStyle(.plain)
                .scrollDisabled(true)
                .frame(minHeight: CGFloat(tracks.count) * 62 + (model.tracksTruncated ? 44 : 0))

                Text("\(tracks.count) song\(tracks.count == 1 ? "" : "s")")
                    .font(.footnote)
                    .foregroundStyle(Theme.tertiaryText)
            }
        }
    }

    // MARK: Favourites

    @ViewBuilder
    private func favoritesList(_ model: LibraryViewModel) -> some View {
        if model.filteredFavorites.isEmpty {
            EmptyStateView(
                icon: "heart.slash",
                title: "No favourites",
                message: "Swipe a track or hold it to add it here."
            )
        } else {
            VStack(spacing: 12) {
                PlayShuffleButtons(
                    play: { app.player.play(model.filteredFavorites, source: "Favourites") },
                    shuffle: {
                        app.player.play(model.filteredFavorites, source: "Favourites", shuffled: true)
                    }
                )
                .padding(.horizontal, 16)

                List {
                    ForEach(model.filteredFavorites) { track in
                        TrackRow(
                            track: track,
                            showsArtwork: true,
                            isCurrent: app.player.currentTrack?.id == track.id,
                            onPlay: {
                                if let index = model.filteredFavorites.firstIndex(of: track) {
                                    app.player.play(
                                        model.filteredFavorites,
                                        startingAt: index,
                                        source: "Favourites",
                                        picked: true
                                    )
                                }
                            },
                            onToggleFavorite: { Task { await model.toggleFavorite(track) } },
                            onDelete: app.canDelete ? { pendingDeletion = track } : nil
                        )
                        .listRowBackground(Theme.background)
                        .listRowSeparatorTint(Theme.hairline)
                    }
                }
                .listStyle(.plain)
                .scrollDisabled(true)
                .frame(minHeight: CGFloat(model.filteredFavorites.count) * 62)
            }
        }
    }

    // MARK: Actions

    /// Deleting is the one library change the player also has to hear about:
    /// a queued track whose file is gone would be streamed from an endpoint
    /// that now answers 404, and the user would get a playback failure for
    /// something they deliberately removed.
    private func delete(_ track: Track, in model: LibraryViewModel) async {
        if await model.delete(track) {
            app.player.forgetDeletedTrack(trackID: track.id)
        }
    }

    private func playAlbum(_ album: Album, shuffled: Bool) async {
        guard let detail = try? await app.api.album(id: album.id) else { return }
        app.player.play(detail.tracks, source: album.title, shuffled: shuffled)
    }

    private func queueAlbum(_ album: Album) async {
        guard let detail = try? await app.api.album(id: album.id) else { return }
        app.player.appendToQueue(detail.tracks)
    }
}

// MARK: - Album tile

struct AlbumTile: View {
    let album: Album

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ArtworkView(
                source: .album(id: album.id),
                seed: "\(album.artist) \(album.title)",
                size: .md,
                shape: .tile
            )
            .aspectRatio(1, contentMode: .fit)
            .shadow(color: .black.opacity(0.45), radius: 8, y: 4)

            VStack(alignment: .leading, spacing: 2) {
                Text(album.title)
                    .font(.subheadline.weight(.semibold))
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(2)
                Text(album.artist)
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
                    .lineLimit(1)
            }
        }
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(
            "\(album.title) by \(album.artist)"
                + (album.year.map { ", \($0)" } ?? "")
                + ", \(album.trackCount) tracks"
        )
        .accessibilityAddTraits(.isButton)
    }
}
