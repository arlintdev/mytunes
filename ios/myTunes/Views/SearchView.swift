//
//  SearchView.swift
//  myTunes
//
//  One search over two places. "In your library" comes first — the albums
//  and songs you already have — and then "Find something new": the server's
//  provider search, where anything neither in the library nor already wanted
//  can be added to Wanted, so a duplicate is never offered.
//
//  The kinds filter (All / Artists / Albums) that used to sit above the
//  results is gone: with the library first, one list answers the question,
//  and a filter that applied to only half of it read as if it applied to all. The wire calls it a request
//  (`requested`, `request_id`); the person reads "Want" and "Wanted".
//

import SwiftUI

struct SearchView: View {
    @Binding var path: NavigationPath

    @Environment(AppModel.self) private var app
    @State private var toast: String?

    var body: some View {
        let model = app.tabs.search
        NavigationStack(path: $path) {
            content(model)
            .myTunesBackground()
            .navigationTitle("Search")
            .navigationDestination(for: Album.self) { AlbumDetailView(album: $0) }
            .navigationDestination(for: Artist.self) { ArtistDetailView(artist: $0) }
            .catalogDestinations()
            .overlay(alignment: .bottom) {
                if let toast {
                    Text(toast)
                        .font(.footnote.weight(.medium))
                        .padding(.horizontal, 16)
                        .padding(.vertical, 10)
                        .background(Theme.surfaceRaised, in: .capsule)
                        .overlay(Capsule().stroke(Theme.hairline))
                        .shadow(color: .black.opacity(0.4), radius: 10, y: 4)
                        .padding(.bottom, 12)
                        .transition(.move(edge: .bottom).combined(with: .opacity))
                        .accessibilityAddTraits(.isStaticText)
                }
            }
        }
    }

    @ViewBuilder
    private func content(_ model: SearchViewModel) -> some View {
        let trimmed = model.query.trimmingCharacters(in: .whitespacesAndNewlines)
        List {
            if trimmed.count < 2 {
                Section {
                    EmptyStateView(
                        icon: model.searchesProviders ? "sparkle.magnifyingglass" : "magnifyingglass",
                        title: "Search",
                        message: model.searchesProviders
                            ? "Search your library, or find something new — tap Want on anything you don't already have, and the server will go and get it."
                            : "Search your library by artist, album or song."
                    )
                }
                .listRowBackground(Theme.background)
                .listRowSeparator(.hidden)
            } else {
                librarySection(model)
                if model.searchesCatalogs {
                    artistsSection(model)
                }
                if model.searchesProviders {
                    providerSection(model)
                }
            }
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .librarySearchable(
            text: Binding(get: { model.query }, set: { model.query = $0 }),
            prompt: model.searchesProviders ? "Artists, albums, songs" : "Search your library",
            alwaysVisible: true
        )
        .onChange(of: model.query) { _, _ in model.queryChanged() }
        .onSubmit(of: .search) { model.submit() }
        .animation(.easeInOut(duration: 0.2), value: model.results)
        .animation(.easeInOut(duration: 0.2), value: model.libraryTracks)
    }

    // MARK: In your library

    /// What is already here comes first: the albums the matching songs are
    /// on, as a shelf, then the songs. Playing one queues the rest of the
    /// list, like every other list of songs in the app.
    @ViewBuilder
    private func librarySection(_ model: SearchViewModel) -> some View {
        Section {
            if let error = model.libraryError {
                InlineErrorView(message: error) { model.submit() }
                    .listRowBackground(Theme.background)
                    .listRowSeparator(.hidden)
            } else if model.libraryTracks.isEmpty {
                Group {
                    if model.isSearchingLibrary || !model.hasSearchedLibrary {
                        HStack(spacing: 10) {
                            ProgressView()
                            Text("Searching your library…").foregroundStyle(Theme.secondaryText)
                        }
                    } else {
                        Text("Nothing in your library matches “\(model.query)”.")
                            .foregroundStyle(Theme.secondaryText)
                    }
                }
                .font(.subheadline)
                .padding(.vertical, 6)
                .listRowBackground(Theme.background)
                .listRowSeparator(.hidden)
            } else {
                if !model.libraryAlbums.isEmpty {
                    ScrollView(.horizontal) {
                        LazyHStack(alignment: .top, spacing: 14) {
                            ForEach(model.libraryAlbums) { album in
                                AlbumCardLink(album: album)
                            }
                        }
                        .padding(.horizontal, 16)
                        .padding(.vertical, 4)
                    }
                    .scrollIndicators(.hidden)
                    .listRowInsets(EdgeInsets())
                    .listRowBackground(Theme.background)
                    .listRowSeparator(.hidden)
                }
                let tracks = model.libraryTracks
                ForEach(Array(tracks.enumerated()), id: \.element.id) { index, track in
                    TrackRow(
                        track: track,
                        showsArtwork: true,
                        showsAlbum: true,
                        isCurrent: app.player.currentTrack?.id == track.id,
                        onPlay: { app.player.play(tracks, startingAt: index, source: "Search", picked: true) },
                        onToggleFavorite: {
                            Task {
                                if await app.setFavorite(track, to: !track.favorite) {
                                    model.favoriteChanged(track, to: !track.favorite)
                                }
                            }
                        }
                    )
                    .listRowBackground(Theme.background)
                    .listRowSeparatorTint(Theme.hairline)
                }
            }
        } header: {
            sectionHeader("In your library")
        }
    }

    // MARK: Artists (docs/API.md §20.3)

    /// Artists from the server's catalogs, after the library. Tapping one
    /// opens their page, where anything can be wanted. No row when nobody
    /// matched: an empty shelf says nothing.
    @ViewBuilder
    private func artistsSection(_ model: SearchViewModel) -> some View {
        if !model.catalogArtists.isEmpty || model.isSearchingCatalog || !model.hasSearchedCatalog
            || model.catalogError != nil {
            Section {
                if let error = model.catalogError {
                    Text(error)
                        .font(.subheadline)
                        .foregroundStyle(Theme.secondaryText)
                        .padding(.vertical, 6)
                        .listRowBackground(Theme.background)
                        .listRowSeparator(.hidden)
                } else if model.catalogArtists.isEmpty {
                    HStack(spacing: 10) {
                        ProgressView()
                        Text("Looking for artists…").foregroundStyle(Theme.secondaryText)
                    }
                    .font(.subheadline)
                    .padding(.vertical, 6)
                    .listRowBackground(Theme.background)
                    .listRowSeparator(.hidden)
                } else {
                    ScrollView(.horizontal) {
                        LazyHStack(alignment: .top, spacing: 14) {
                            ForEach(model.catalogArtists) { artist in
                                NavigationLink(value: CatalogRoute.artist(ref: artist.ref, name: artist.name)) {
                                    CatalogArtistCard(artist: artist, width: 110)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.horizontal, 16)
                        .padding(.vertical, 4)
                    }
                    .scrollIndicators(.hidden)
                    .listRowInsets(EdgeInsets())
                    .listRowBackground(Theme.background)
                    .listRowSeparator(.hidden)
                }
            } header: {
                sectionHeader("Artists")
            }
        }
    }

    // MARK: Find something new

    @ViewBuilder
    private func providerSection(_ model: SearchViewModel) -> some View {
        Section {
            // More than one source that can search: offer a choice, built
            // entirely from what the server sent. With exactly one there is no
            // selector. It sits in this section because it chooses only what
            // this section searches; the library has one answer.
            if model.showsSourceSelector {
                SourceSelector(model: model)
                    .listRowBackground(Theme.background)
                    .listRowSeparator(.hidden)
            }

            // A source that is down is a fact about that source. Said plainly,
            // and said here rather than anywhere near the library.
            if let source = model.selectedSource, !source.healthy {
                EmptyStateView(
                    icon: "antenna.radiowaves.left.and.right.slash",
                    title: "\(source.displayName) is unavailable",
                    message: "The server cannot reach this source right now. Your library is unaffected — everything you already have still plays."
                )
                .listRowBackground(Theme.background)
                .listRowSeparator(.hidden)
            } else if let error = model.errorMessage {
                InlineErrorView(message: error) { model.submit() }
                    .listRowBackground(Theme.background)
                    .listRowSeparator(.hidden)
            } else if model.providerUnavailable {
                EmptyStateView(
                    icon: "antenna.radiowaves.left.and.right.slash",
                    title: "Provider unavailable",
                    message: "The server could not reach its music provider. Your library is unaffected — you can still play everything you already have.",
                    actionTitle: "Try Again",
                    action: { model.submit() }
                )
                .listRowBackground(Theme.background)
                .listRowSeparator(.hidden)
            } else if model.results.isEmpty {
                Group {
                    if model.isSearching || !model.hasSearched {
                        HStack(spacing: 10) {
                            ProgressView()
                            Text("Searching…").foregroundStyle(Theme.secondaryText)
                        }
                    } else {
                        Text("Nothing new matched “\(model.query)”. Try the artist's name on its own.")
                            .foregroundStyle(Theme.secondaryText)
                    }
                }
                .font(.subheadline)
                .padding(.vertical, 6)
                .listRowBackground(Theme.background)
                .listRowSeparator(.hidden)
            } else {
                ForEach(model.results) { result in
                    SearchResultRow(
                        result: result,
                        isSubmitting: model.isSubmitting(result),
                        canRequest: model.canRequest,
                        onRequest: {
                            Task {
                                await model.request(result)
                                if let message = model.lastRequestConfirmation {
                                    showToast(message)
                                    model.lastRequestConfirmation = nil
                                }
                            }
                        }
                    )
                    .listRowBackground(Theme.background)
                    .listRowSeparatorTint(Theme.hairline)
                }
            }
        } header: {
            sectionHeader("Find something new")
        }
    }

    private func sectionHeader(_ title: String) -> some View {
        Text(title)
            .font(.title3.bold())
            .foregroundStyle(Theme.primaryText)
            .textCase(nil)
            .padding(.top, 8)
            .accessibilityAddTraits(.isHeader)
    }

    private func showToast(_ message: String) {
        withAnimation { toast = message }
        Task {
            try? await Task.sleep(for: .seconds(2.2))
            withAnimation { toast = nil }
        }
    }
}

// MARK: - Source selector

/// The choice between sources, built from `GET /providers` and nothing else.
///
/// There is no icon per source and no name compiled into the app: a row is a
/// `display_name` the server supplied, plus whether the server can reach it.
private struct SourceSelector: View {
    let model: SearchViewModel

    var body: some View {
        HStack {
            Text("Source")
                .foregroundStyle(Theme.secondaryText)
            Spacer(minLength: 12)
            Menu {
                ForEach(model.sources) { source in
                    Button {
                        model.selectSource(source)
                    } label: {
                        if source.name == model.selectedSource?.name {
                            Label(menuTitle(source), systemImage: "checkmark")
                        } else {
                            Text(menuTitle(source))
                        }
                    }
                }
            } label: {
                HStack(spacing: 6) {
                    Text(model.selectedSource?.displayName ?? "None")
                        .font(.body.weight(.medium))
                        .foregroundStyle(Theme.primaryText)
                    if model.isSourceUnavailable {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.caption)
                            .foregroundStyle(.orange)
                    }
                    Image(systemName: "chevron.up.chevron.down")
                        .font(.caption2)
                        .foregroundStyle(Theme.tertiaryText)
                }
            }
            .accessibilityLabel("Search source")
            .accessibilityValue(model.selectedSource?.displayName ?? "none")
        }
        .accessibilityElement(children: .contain)
    }

    private func menuTitle(_ source: ProviderInfo) -> String {
        source.healthy ? source.displayName : "\(source.displayName) (unavailable)"
    }
}

// MARK: - Result row

struct SearchResultRow: View {
    let result: SearchResult
    let isSubmitting: Bool
    /// Whether this source accepts requests at all. A source that only has a
    /// catalogue still shows results; it just cannot be asked for anything.
    let canRequest: Bool
    let onRequest: () -> Void

    @Environment(AppModel.self) private var app

    var body: some View {
        HStack(spacing: 12) {
            ArtworkView(
                source: .path(result.artURL),
                seed: "\(result.artist ?? "") \(result.title)",
                size: .sm,
                shape: result.type == "artist" ? .circle : .row,
                glyph: result.type == "artist" ? "person.fill" : "music.note"
            )
            .frame(width: 50, height: 50)

            VStack(alignment: .leading, spacing: 3) {
                Text(result.title)
                    .font(.body.weight(.medium))
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(1)
                HStack(spacing: 6) {
                    if let artist = result.artist, artist != result.title {
                        Text(artist)
                            .font(.caption)
                            .foregroundStyle(Theme.secondaryText)
                            .lineLimit(1)
                    }
                    if let year = result.year {
                        Text(String(year))
                            .font(.caption)
                            .foregroundStyle(Theme.tertiaryText)
                    }
                    if result.type == "artist" {
                        Text("Artist")
                            .font(.caption2.weight(.semibold))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(Theme.surfaceRaised, in: .capsule)
                            .foregroundStyle(Theme.secondaryText)
                    }
                }
            }

            Spacer(minLength: 6)

            trailing
        }
        .padding(.vertical, 6)
        .accessibilityElement(children: .combine)
        .accessibilityLabel(accessibilityDescription)
    }

    @ViewBuilder private var trailing: some View {
        if result.inLibrary {
            if let albumID = result.albumID {
                NavigationLink(value: libraryAlbumStub(albumID)) {
                    Label("In Library", systemImage: "checkmark.circle.fill")
                        .labelStyle(.iconOnly)
                        .font(.title3)
                        .foregroundStyle(.green)
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Already in your library. Opens the album.")
            } else {
                Label("In Library", systemImage: "checkmark.circle.fill")
                    .labelStyle(.iconOnly)
                    .font(.title3)
                    .foregroundStyle(.green)
                    .accessibilityLabel("Already in your library")
            }
        } else if !canRequest {
            // Nothing to offer: no button, no explanation of a provider the
            // app could not name anyway.
            EmptyView()
        } else if result.requested {
            Label("Wanted", systemImage: "clock.badge.checkmark")
                .font(.caption2.weight(.semibold))
                .labelStyle(.titleAndIcon)
                .padding(.horizontal, 8)
                .padding(.vertical, 5)
                .background(Theme.surfaceRaised, in: .capsule)
                .foregroundStyle(Theme.secondaryText)
                .accessibilityLabel("Already in Wanted")
        } else {
            Button(action: onRequest) {
                if isSubmitting {
                    ProgressView().controlSize(.small)
                } else {
                    Label("Want", systemImage: "plus")
                        .font(.caption.weight(.semibold))
                        .labelStyle(.titleAndIcon)
                }
            }
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .disabled(isSubmitting)
            .accessibilityLabel("Add \(result.title) to Wanted")
            .accessibilityHint("Asks the server to fetch this release")
        }
    }

    /// The contract gives in-library results an `album_id`; we only need enough
    /// of an Album to navigate, and the detail view loads the rest.
    private func libraryAlbumStub(_ id: Int) -> Album {
        Album(
            id: id,
            artistID: 0,
            artist: result.artist ?? "",
            title: result.title,
            year: result.year,
            trackCount: 0,
            durationS: 0
        )
    }

    private var accessibilityDescription: String {
        var parts = [result.title]
        if let artist = result.artist, artist != result.title { parts.append(artist) }
        if let year = result.year { parts.append(String(year)) }
        if result.inLibrary { parts.append("in your library") }
        else if result.requested { parts.append("in Wanted") }
        return parts.joined(separator: ", ")
    }
}
