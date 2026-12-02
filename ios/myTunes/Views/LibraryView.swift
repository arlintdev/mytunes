//
//  LibraryView.swift
//  myTunes
//
//  Albums, artists and favourites. Album art gets room to breathe.
//

import SwiftUI

struct LibraryView: View {
    @Environment(AppModel.self) private var app
    @State private var model: LibraryViewModel?
    @State private var showingSettings = false

    private let columns = [
        GridItem(.adaptive(minimum: 150, maximum: 240), spacing: 16)
    ]

    var body: some View {
        NavigationStack {
            Group {
                if let model {
                    content(model)
                } else {
                    ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
                }
            }
            .myTunesBackground()
            .navigationTitle("Library")
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Settings", systemImage: "gearshape") { showingSettings = true }
                        .accessibilityLabel("Settings")
                }
                if let model, model.section == .albums {
                    ToolbarItem(placement: .topBarLeading) {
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
            }
            .navigationDestination(for: Album.self) { AlbumDetailView(album: $0) }
            .navigationDestination(for: Artist.self) { ArtistDetailView(artist: $0) }
            .sheet(isPresented: $showingSettings) { SettingsView() }
        }
        .task {
            if model == nil { model = LibraryViewModel(api: app.api) }
            await model?.load()
        }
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
                    case .favorites: favoritesList(model)
                    }
                }
            }
            .padding(.bottom, 24)
        }
        .scrollDismissesKeyboard(.immediately)
        .refreshable { await model.reload() }
        .searchable(
            text: Binding(get: { model.filter }, set: { model.filter = $0 }),
            placement: .navigationBarDrawer(displayMode: .automatic),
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
                    ? "Search for something you want and request it. It will show up here once the server has it."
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
                                cornerRadius: 26,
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
                                        source: "Favourites"
                                    )
                                }
                            },
                            onToggleFavorite: { Task { await model.toggleFavorite(track) } }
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
                cornerRadius: 10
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
