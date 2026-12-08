//
//  HomeView.swift
//  myTunes
//
//  The first tab, and where the app opens (docs/API.md §19.8): a greeting, a
//  grid of what you played last, and rows of things to play next — made only
//  from this household's own library and history.
//
//  Every row hides itself when it has nothing in it. A new server, a child's
//  account, or a server from before Home all get a shorter screen rather than
//  a screen of empty shelves.
//

import SwiftUI

/// Pushed from Home onto its own stack.
enum HomeRoute: Hashable {
    case likedSongs
    case rediscover
}

struct HomeView: View {
    @Binding var path: NavigationPath
    /// Switches to the Wanted tab (or sidebar row). Passed in because which
    /// section is showing belongs to the root view, not to this one.
    var openWanted: () -> Void = {}

    @Environment(AppModel.self) private var app
    @State private var showingSettings = false

    var body: some View {
        let model = app.tabs.home
        NavigationStack(path: $path) {
            content(model)
                .myTunesBackground()
                .navigationTitle(HomeViewModel.greeting())
                .toolbar {
                    ToolbarItem(placement: .barTrailing) {
                        Button("Settings", systemImage: "gearshape") { showingSettings = true }
                            .accessibilityLabel("Settings")
                    }
                }
                .navigationDestination(for: Album.self) { AlbumDetailView(album: $0) }
                .navigationDestination(for: Artist.self) { ArtistDetailView(artist: $0) }
                .navigationDestination(for: Mix.self) { MixPage(mix: $0) }
                .catalogDestinations()
                .navigationDestination(for: HomeRoute.self) { route in
                    switch route {
                    case .likedSongs: LikedSongsView()
                    case .rediscover: RediscoverView()
                    }
                }
                .sheet(isPresented: $showingSettings) { SettingsView() }
        }
        .task { await model.load() }
        .onAppear { Task { await model.refreshIfStale() } }
    }

    @ViewBuilder
    private func content(_ model: HomeViewModel) -> some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 30) {
                if let error = model.errorMessage {
                    InlineErrorView(message: error) { Task { await model.reload() } }
                        .padding(.horizontal, 16)
                }

                if let home = model.home {
                    sections(home, model)
                } else if model.isLoading {
                    ProgressView("Loading Home…")
                        .frame(maxWidth: .infinity)
                        .padding(.top, 80)
                }
            }
            .padding(.top, 4)
            .padding(.bottom, 28)
        }
        .refreshable { await model.reload() }
    }

    @ViewBuilder
    private func sections(_ home: Home, _ model: HomeViewModel) -> some View {
        if HomeViewModel.isEmpty(home) {
            EmptyStateView(
                icon: "house",
                title: "Nothing here yet",
                message: "Play some music and Home fills up with mixes, favourites and things to come back to."
            )
        }

        let tiles = HomeViewModel.tiles(for: home)
        if !tiles.isEmpty {
            TileGrid(tiles: tiles)
                .padding(.horizontal, 16)
        }

        if !home.mixes.isEmpty {
            HomeRow("Made for you") {
                ForEach(home.mixes) { mix in
                    NavigationLink(value: mix) { MixCard(mix: mix) }
                        .buttonStyle(.plain)
                }
            }
        }

        ForEach(HomeViewModel.similarRows(home)) { row in
            HomeRow("Artists like \(row.because.name)") {
                if let mix = row.mix {
                    NavigationLink(value: mix) { MixCard(mix: mix) }
                        .buttonStyle(.plain)
                }
                ForEach(row.artists) { artist in
                    SimilarArtistLink(artist: artist)
                }
            }
        }

        if HomeViewModel.showsSimilarSongs(home) {
            SimilarSongsRow(songs: home.similarSongs, model: model)
        }

        if !home.jumpBackIn.isEmpty {
            HomeRow("Jump back in") {
                ForEach(home.jumpBackIn) { album in
                    AlbumCardLink(album: album)
                }
            }
        }

        if !home.topArtists.isEmpty {
            HomeRow("Your top artists") {
                ForEach(home.topArtists) { artist in
                    NavigationLink(value: artist) { ArtistCard(artist: artist) }
                        .buttonStyle(.plain)
                }
            }
        }

        if let fans = home.fansAlsoLike {
            HomeRow("Because you listen to \(fans.artist.name)") {
                ForEach(fans.items) { artist in
                    NavigationLink(value: artist) { ArtistCard(artist: artist) }
                        .buttonStyle(.plain)
                }
            }
        }

        if !home.rediscover.isEmpty {
            HomeRow("Rediscover", seeAll: { path.append(HomeRoute.rediscover) }) {
                ForEach(home.rediscover) { rec in
                    AlbumCardLink(album: rec.album, subtitle: rec.reason ?? rec.album.artist, subtitleLines: 2)
                }
            }
        }

        if HomeViewModel.showsSuggestions(home) {
            HomeRow("You might like") {
                ForEach(home.suggestions) { suggestion in
                    SuggestionCard(
                        suggestion: suggestion,
                        state: model.state(of: suggestion),
                        want: { Task { await model.want(suggestion) } }
                    )
                }
            }
        }

        if !home.recentlyAdded.isEmpty {
            HomeRow("Recently added") {
                ForEach(home.recentlyAdded) { album in
                    AlbumCardLink(album: album)
                }
            }
        }

        if !home.wanted.isEmpty {
            HomeRow(
                home.wantedOpen > home.wanted.count ? "Wanted · \(home.wantedOpen)" : "Wanted",
                seeAll: app.canSearch ? openWanted : nil
            ) {
                ForEach(home.wanted) { request in
                    Button(action: openWanted) { WantedCard(request: request) }
                        .buttonStyle(.plain)
                        .disabled(!app.canSearch)
                }
            }
        }
    }
}

// MARK: - Tile grid

/// The compact two-column grid under the greeting: Liked Songs, then the
/// albums played last. A tile opens what it shows; its menu plays it.
private struct TileGrid: View {
    let tiles: [HomeViewModel.Tile]

    @Environment(AppModel.self) private var app

    private let columns = [
        GridItem(.flexible(), spacing: 10),
        GridItem(.flexible(), spacing: 10),
    ]

    var body: some View {
        LazyVGrid(columns: columns, spacing: 10) {
            ForEach(tiles) { tile in
                switch tile {
                case .likedSongs(let count):
                    NavigationLink(value: HomeRoute.likedSongs) {
                        TileLabel(title: "Liked Songs") { LikedSongsArtwork() }
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("Liked Songs, \(count) song\(count == 1 ? "" : "s")")
                case .album(let album):
                    NavigationLink(value: album) {
                        TileLabel(title: album.title) {
                            ArtworkView(
                                source: .album(id: album.id),
                                seed: "\(album.artist) \(album.title)",
                                size: .sm,
                                shape: .cell
                            )
                        }
                    }
                    .buttonStyle(.plain)
                    .albumPlayMenu(album)
                    .accessibilityLabel("\(album.title) by \(album.artist)")
                }
            }
        }
    }
}

private struct TileLabel<Art: View>: View {
    let title: String
    @ViewBuilder let art: () -> Art

    var body: some View {
        HStack(spacing: 10) {
            art()
                .frame(width: 56, height: 56)
            Text(title)
                .font(.footnote.weight(.bold))
                .foregroundStyle(Theme.primaryText)
                .lineLimit(2)
                .multilineTextAlignment(.leading)
            Spacer(minLength: 4)
        }
        .frame(height: 56)
        .background(Theme.surfaceRaised)
        .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        .contentShape(.rect)
    }
}

/// The Liked Songs cover: the accent gradient and a heart, as every streaming
/// app draws its favourites — it is a list, not an album, so it has no art.
struct LikedSongsArtwork: View {
    var body: some View {
        Theme.accentGradient
            .aspectRatio(1, contentMode: .fit)
            .overlay {
                GeometryReader { proxy in
                    Image(systemName: "heart.fill")
                        .font(.system(size: proxy.size.width * 0.36, weight: .semibold))
                        .foregroundStyle(.white)
                        .frame(width: proxy.size.width, height: proxy.size.height)
                }
            }
            .accessibilityHidden(true)
    }
}

// MARK: - Row

/// A titled, horizontally scrolling shelf.
struct HomeRow<Content: View>: View {
    let title: String
    var seeAll: (() -> Void)?
    @ViewBuilder let content: () -> Content

    init(_ title: String, seeAll: (() -> Void)? = nil, @ViewBuilder content: @escaping () -> Content) {
        self.title = title
        self.seeAll = seeAll
        self.content = content
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .firstTextBaseline) {
                Text(title)
                    .font(.title3.bold())
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(1)
                    .accessibilityAddTraits(.isHeader)
                Spacer(minLength: 8)
                if let seeAll {
                    Button("See all", action: seeAll)
                        .font(.footnote.weight(.semibold))
                        .foregroundStyle(Theme.secondaryText)
                        .buttonStyle(.plain)
                        .accessibilityLabel("See all of \(title)")
                }
            }
            .padding(.horizontal, 16)

            ScrollView(.horizontal) {
                LazyHStack(alignment: .top, spacing: 14) {
                    content()
                }
                .padding(.horizontal, 16)
            }
            .scrollIndicators(.hidden)
        }
    }
}

// MARK: - Cards

/// How wide a card in a row is. One number, so the rows line up.
private let cardWidth: CGFloat = 148

/// An album in a row: opens it, and plays it from its menu.
struct AlbumCardLink: View {
    let album: Album
    var subtitle: String?
    var subtitleLines = 1

    var body: some View {
        NavigationLink(value: album) {
            VStack(alignment: .leading, spacing: 8) {
                ArtworkView(
                    source: .album(id: album.id),
                    seed: "\(album.artist) \(album.title)",
                    size: .md,
                    shape: .tile
                )
                .shadow(color: .black.opacity(0.4), radius: 6, y: 3)
                VStack(alignment: .leading, spacing: 2) {
                    Text(album.title)
                        .font(.footnote.weight(.semibold))
                        .foregroundStyle(Theme.primaryText)
                        .lineLimit(1)
                    Text(subtitle ?? album.artist)
                        .font(.caption)
                        .foregroundStyle(Theme.secondaryText)
                        .lineLimit(subtitleLines, reservesSpace: subtitleLines > 1)
                }
            }
            .frame(width: cardWidth)
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .albumPlayMenu(album)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(album.title) by \(album.artist)" + (subtitle.map { ". \($0)" } ?? ""))
        .accessibilityAddTraits(.isButton)
    }
}

/// An artist: round, as artists are everywhere in this app.
struct ArtistCard: View {
    let artist: Artist
    var width: CGFloat = 120

    var body: some View {
        VStack(spacing: 8) {
            ArtworkView(
                source: .path(artist.artURL),
                seed: artist.name,
                size: .md,
                shape: .circle,
                glyph: "person.fill"
            )
            .frame(width: width, height: width)
            .shadow(color: .black.opacity(0.35), radius: 6, y: 3)
            Text(artist.name)
                .font(.footnote.weight(.semibold))
                .foregroundStyle(Theme.primaryText)
                .lineLimit(1)
            Text("Artist")
                .font(.caption2)
                .foregroundStyle(Theme.tertiaryText)
        }
        .frame(width: width)
        .contentShape(.rect)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(artist.name)
        .accessibilityAddTraits(.isButton)
    }
}

/// A mix: a collage of its covers with its name across the bottom, and the
/// artists in it underneath.
struct MixCard: View {
    let mix: Mix

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            MixArtwork(mix: mix, size: .sm)
                .overlay(alignment: .bottomLeading) {
                    Text(mix.title)
                        .font(.subheadline.weight(.heavy))
                        .foregroundStyle(.white)
                        .lineLimit(2)
                        .shadow(color: .black.opacity(0.6), radius: 4)
                        .padding(10)
                }
                .shadow(color: .black.opacity(0.4), radius: 6, y: 3)
            Text(mix.subtitle)
                .font(.caption)
                .foregroundStyle(Theme.secondaryText)
                .lineLimit(2, reservesSpace: true)
        }
        .frame(width: cardWidth)
        .contentShape(.rect)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(mix.title). \(mix.subtitle)")
        .accessibilityAddTraits(.isButton)
    }
}

/// Up to four album covers in a square (§19.3): four make a two-by-two
/// collage, fewer show the first one whole, none draw a placeholder. A scrim
/// along the bottom keeps a title laid over it readable whatever the covers
/// are.
struct MixArtwork: View {
    let mix: Mix
    var size: ArtSize = .sm
    var shape: ArtworkShape = .tile

    var body: some View {
        Color.clear
            .aspectRatio(1, contentMode: .fit)
            .overlay { collage }
            .overlay {
                LinearGradient(
                    colors: [.clear, .black.opacity(0.55)],
                    startPoint: .center,
                    endPoint: .bottom
                )
            }
            .clipShape(shape.clipShape)
            .accessibilityHidden(true)
    }

    @ViewBuilder private var collage: some View {
        let urls = mix.artURLs
        if urls.count >= 4 {
            Grid(horizontalSpacing: 0, verticalSpacing: 0) {
                GridRow { cell(urls[0]); cell(urls[1]) }
                GridRow { cell(urls[2]); cell(urls[3]) }
            }
        } else if let first = urls.first {
            ArtworkView(source: .path(first), seed: mix.title, size: size == .sm ? .md : size, shape: .cell)
        } else {
            ArtworkPlaceholder(seed: mix.id, glyph: Self.glyph(for: mix.kind))
        }
    }

    private func cell(_ url: String) -> some View {
        ArtworkView(source: .path(url), seed: url, size: size, shape: .cell)
    }

    static func glyph(for kind: Mix.Kind) -> String {
        switch kind {
        case .daily: "sparkles"
        case .onRepeat: "repeat"
        case .forgotten: "clock.arrow.circlepath"
        case .fresh: "leaf"
        case .discover: "safari"
        case .artistRadio, .trackRadio: "dot.radiowaves.left.and.right"
        case .similar: "person.2.wave.2"
        }
    }
}

/// An artist like one you play (§21.3): their library page when the library
/// has them, their catalog page otherwise.
private struct SimilarArtistLink: View {
    let artist: CatalogArtist

    var body: some View {
        switch artist.destination {
        case .library(let libraryArtist):
            NavigationLink(value: libraryArtist) { card }
                .buttonStyle(.plain)
        case .catalog(let ref, let name):
            NavigationLink(value: CatalogRoute.artist(ref: ref, name: name)) { card }
                .buttonStyle(.plain)
        case nil:
            card
        }
    }

    private var card: some View {
        CatalogArtistCard(artist: artist)
    }
}

/// "Songs you might like" (§21.3): songs by the artists like yours, four to
/// a column, each with Play when the library has it, Want when it doesn't,
/// or how its Wanted request is going.
private struct SimilarSongsRow: View {
    let songs: [CatalogTrack]
    let model: HomeViewModel

    @Environment(AppModel.self) private var app

    private let rows = Array(repeating: GridItem(.fixed(60), spacing: 0, alignment: .leading), count: 4)

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Songs you might like")
                .font(.title3.bold())
                .foregroundStyle(Theme.primaryText)
                .lineLimit(1)
                .accessibilityAddTraits(.isHeader)
                .padding(.horizontal, 16)

            ScrollView(.horizontal) {
                LazyHGrid(rows: rows, alignment: .top, spacing: 20) {
                    ForEach(Array(songs.enumerated()), id: \.offset) { index, song in
                        CatalogTrackRow(
                            track: song,
                            number: index + 1,
                            showsArtwork: true,
                            showsArtist: true,
                            canWant: app.catalogList.canWant,
                            isWorking: model.songWants.isWorking(.track(song)),
                            onWant: { Task { app.reportCatalogWant(await model.want(song: song)) } }
                        )
                        .frame(width: 300)
                    }
                }
                .padding(.horizontal, 16)
            }
            .scrollIndicators(.hidden)
        }
    }
}

/// Something not in the library, with a one-tap Want.
private struct SuggestionCard: View {
    let suggestion: Suggestion
    let state: HomeViewModel.WantState
    let want: () -> Void

    private var result: SearchResult { suggestion.result }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ArtworkView(
                source: .path(result.artURL),
                seed: "\(result.artist ?? "") \(result.title)",
                size: .md,
                shape: .tile
            )
            .shadow(color: .black.opacity(0.4), radius: 6, y: 3)

            VStack(alignment: .leading, spacing: 2) {
                Text(result.title)
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(1)
                Text(byline)
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
                    .lineLimit(1)
                if let because = suggestion.because, !because.isEmpty {
                    Text("Because you play \(because)")
                        .font(.caption2)
                        .foregroundStyle(Theme.tertiaryText)
                        .lineLimit(1)
                }
            }

            wantButton
        }
        .frame(width: cardWidth)
    }

    private var byline: String {
        [result.artist, result.year.map(String.init)].compactMap { $0 }.joined(separator: " · ")
    }

    @ViewBuilder private var wantButton: some View {
        switch state {
        case .idle:
            Button(action: want) {
                Label("Want", systemImage: "plus")
                    .font(.caption.weight(.semibold))
                    .frame(maxWidth: .infinity)
            }
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .controlSize(.small)
            .accessibilityLabel("Add \(result.title) to Wanted")
            .accessibilityHint("Asks the server to fetch this release")
        case .working:
            ProgressView()
                .controlSize(.small)
                .frame(maxWidth: .infinity, minHeight: 28)
                .accessibilityLabel("Adding to Wanted")
        case .wanted:
            Label("Wanted", systemImage: "checkmark.circle.fill")
                .font(.caption.weight(.semibold))
                .foregroundStyle(Theme.accent)
                .frame(maxWidth: .infinity, minHeight: 28)
                .accessibilityLabel("\(result.title) is in Wanted")
        }
    }
}

/// An open Wanted item and how far it has got. Tapping it opens Wanted.
private struct WantedCard: View {
    let request: MusicRequest

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ArtworkView(
                source: .path(request.artURL),
                seed: "\(request.artist ?? "") \(request.title)",
                size: .md,
                shape: .tile
            )
            .shadow(color: .black.opacity(0.4), radius: 6, y: 3)

            VStack(alignment: .leading, spacing: 2) {
                Text(request.title)
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(1)
                Text(request.artist ?? " ")
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
                    .lineLimit(1)
            }

            if request.status == .downloading, let progress = request.progress {
                ProgressView(value: min(max(progress, 0), 1))
                    .tint(Theme.accent)
            }
            StatusChip(status: request.status)
        }
        .frame(width: cardWidth)
        .contentShape(.rect)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel(spoken)
        .accessibilityHint("Opens Wanted")
    }

    private var spoken: String {
        var parts = [request.title]
        if let artist = request.artist { parts.append(artist) }
        parts.append(request.status.label)
        if request.status == .downloading, let progress = request.progress {
            parts.append("\(Int(progress * 100)) percent")
        }
        return parts.joined(separator: ", ")
    }
}

// MARK: - Album menu

extension View {
    /// Play, Shuffle and Add to Queue for an album shown somewhere other than
    /// its own page — the same three the library grid offers.
    func albumPlayMenu(_ album: Album) -> some View {
        modifier(AlbumPlayMenu(album: album))
    }
}

private struct AlbumPlayMenu: ViewModifier {
    let album: Album
    @Environment(AppModel.self) private var app

    func body(content: Content) -> some View {
        content.contextMenu {
            Button("Play", systemImage: "play.fill") { Task { await play(shuffled: false) } }
            Button("Shuffle", systemImage: "shuffle") { Task { await play(shuffled: true) } }
            Button("Add to Queue", systemImage: "text.append") {
                Task {
                    guard let detail = try? await app.api.album(id: album.id) else { return }
                    app.player.appendToQueue(detail.tracks)
                }
            }
        }
    }

    private func play(shuffled: Bool) async {
        guard let detail = try? await app.api.album(id: album.id) else { return }
        app.player.play(detail.tracks, source: album.title, shuffled: shuffled)
    }
}
