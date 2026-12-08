//
//  CatalogViews.swift
//  myTunes
//
//  Finding new music (docs/API.md §20.9): an artist's page and an album's
//  page from the server's catalogs, for music that may not be in the library
//  yet, with Want on anything that isn't.
//
//  Nothing here names a catalog. Pages are built from the shapes in §20.2,
//  and refs are handed back to the server exactly as they came.
//

import SwiftUI

/// A catalog page to push. By ref, so a search result, a related artist, an
/// album's artist and a library artist's Discography all open the same way.
enum CatalogRoute: Hashable {
    case artist(ref: String, name: String)
    case album(ref: String, title: String)
}

extension View {
    /// Lets a navigation stack open catalog pages.
    func catalogDestinations() -> some View {
        navigationDestination(for: CatalogRoute.self) { CatalogRouteView(route: $0) }
    }
}

struct CatalogRouteView: View {
    let route: CatalogRoute

    var body: some View {
        switch route {
        case .artist(let ref, let name): CatalogArtistView(ref: ref, name: name)
        case .album(let ref, let title): CatalogAlbumView(ref: ref, title: title)
        }
    }
}

// MARK: - Artist page

struct CatalogArtistView: View {
    let ref: String
    let name: String

    @Environment(AppModel.self) private var app
    @State private var model: CatalogArtistViewModel?
    @State private var showsFullBio = false

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 28) {
                header

                if let model {
                    if let error = model.errorMessage {
                        InlineErrorView(message: error) { Task { await model.reload() } }
                            .padding(.horizontal, 16)
                    }
                    if let page = model.page {
                        sections(page, model)
                    } else if model.isLoading {
                        ProgressView()
                            .frame(maxWidth: .infinity)
                            .padding(.top, 30)
                    }
                }
            }
            .padding(.bottom, 28)
        }
        .myTunesBackground()
        .navigationTitle(model?.page?.artist.name ?? name)
        .compactNavigationTitle()
        .refreshable { await model?.reload() }
        .task {
            if model == nil { model = CatalogArtistViewModel(api: app.api, ref: ref) }
            await model?.load()
        }
    }

    private var artist: CatalogArtist {
        model?.page?.artist ?? CatalogArtist(ref: ref, name: name)
    }

    private var header: some View {
        VStack(spacing: 10) {
            ArtworkView(
                source: .path(artist.imageURL),
                seed: artist.name,
                size: .lg,
                shape: .circle,
                glyph: "person.fill"
            )
            .frame(width: 180, height: 180)
            .shadow(color: .black.opacity(0.5), radius: 18, y: 10)
            .padding(.top, 8)

            Text(artist.name)
                .font(.title2.bold())
                .foregroundStyle(Theme.primaryText)
                .multilineTextAlignment(.center)
            if let line = subtitle {
                Text(line)
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
                    .multilineTextAlignment(.center)
            }

            if let model, model.page != nil {
                artistAction(model)
                    .padding(.top, 4)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 24)
    }

    private var subtitle: String? {
        let parts = [artist.fansLabel, artist.disambiguation.isEmpty ? nil : artist.disambiguation]
            .compactMap { $0 }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    /// In your library, the artist's Wanted status, or Want — in that order.
    @ViewBuilder
    private func artistAction(_ model: CatalogArtistViewModel) -> some View {
        if let libraryArtist = artist.libraryArtist {
            NavigationLink(value: libraryArtist) {
                Label("In your library", systemImage: "checkmark.circle.fill")
                    .font(.subheadline.weight(.semibold))
                    .padding(.horizontal, 6)
            }
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .tint(.green)
            .accessibilityHint("Opens \(artist.name) in your library")
        } else if let wanted = artist.wanted {
            StatusChip(status: wanted.status)
        } else if model.canWant {
            let request = CatalogWantRequest.ref(artist.ref)
            CatalogWantButton(
                title: "Want",
                isWorking: model.wants.isWorking(request),
                prominent: true,
                accessibilityLabel: "Add \(artist.name) to Wanted"
            ) {
                Task { report(await model.want(request)) }
            }
        }
    }

    @ViewBuilder
    private func sections(_ page: CatalogArtistPage, _ model: CatalogArtistViewModel) -> some View {
        if !page.topTracks.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                sectionTitle("Popular")
                ForEach(Array(page.topTracks.enumerated()), id: \.offset) { index, track in
                    CatalogTrackRow(
                        track: track,
                        number: index + 1,
                        showsArtwork: true,
                        canWant: model.canWant,
                        isWorking: model.wants.isWorking(.track(track)),
                        onWant: { Task { report(await model.want(.track(track))) } }
                    )
                    .padding(.horizontal, 16)
                    if index < page.topTracks.count - 1 {
                        Divider().overlay(Theme.hairline).padding(.leading, 76)
                    }
                }
            }
        }

        ForEach(model.groups) { shelf in
            HomeRow(shelf.title) {
                ForEach(shelf.albums) { album in
                    NavigationLink(value: CatalogRoute.album(ref: album.ref, title: album.title)) {
                        CatalogAlbumCard(album: album)
                    }
                    .buttonStyle(.plain)
                }
            }
        }

        if !page.related.isEmpty {
            HomeRow("Fans also like") {
                ForEach(page.related) { other in
                    NavigationLink(value: CatalogRoute.artist(ref: other.ref, name: other.name)) {
                        CatalogArtistCard(artist: other, width: 110)
                    }
                    .buttonStyle(.plain)
                }
            }
        }

        if !page.bio.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                sectionTitle("About")
                Text(page.bio)
                    .font(.subheadline)
                    .foregroundStyle(Theme.secondaryText)
                    .lineLimit(showsFullBio ? nil : 5)
                    .padding(.horizontal, 16)
                    .fixedSize(horizontal: false, vertical: true)
                if page.bio.count > 300 {
                    Button(showsFullBio ? "Less" : "More") {
                        withAnimation { showsFullBio.toggle() }
                    }
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(Theme.accent)
                    .buttonStyle(.plain)
                    .padding(.horizontal, 16)
                }
            }
        }

        if page.topTracks.isEmpty, page.albums.isEmpty, page.related.isEmpty, page.bio.isEmpty {
            EmptyStateView(
                icon: "square.stack.3d.up.slash",
                title: "Nothing here yet",
                message: "The catalogs know \(page.artist.name), but nothing by them."
            )
        }
    }

    private func sectionTitle(_ title: String) -> some View {
        Text(title)
            .font(.title3.bold())
            .foregroundStyle(Theme.primaryText)
            .accessibilityAddTraits(.isHeader)
            .padding(.horizontal, 16)
            .padding(.bottom, 4)
    }

    private func report(_ outcome: CatalogWantOutcome?) {
        app.reportCatalogWant(outcome)
    }
}

// MARK: - Album page

struct CatalogAlbumView: View {
    let ref: String
    let title: String

    @Environment(AppModel.self) private var app
    @State private var model: CatalogAlbumViewModel?

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 20) {
                header

                if let model {
                    if let error = model.errorMessage {
                        InlineErrorView(message: error) { Task { await model.reload() } }
                            .padding(.horizontal, 16)
                    }
                    if let page = model.page {
                        songs(page, model)
                    } else if model.isLoading {
                        ProgressView()
                            .frame(maxWidth: .infinity)
                            .padding(.top, 30)
                    }
                }
            }
            .padding(.bottom, 28)
        }
        .myTunesBackground()
        .navigationTitle(model?.page?.album.title ?? title)
        .compactNavigationTitle()
        .refreshable { await model?.reload() }
        .task {
            if model == nil { model = CatalogAlbumViewModel(api: app.api, ref: ref) }
            await model?.load()
        }
    }

    private var album: CatalogAlbum {
        model?.page?.album ?? CatalogAlbum(ref: ref, title: title, artist: "")
    }

    private var header: some View {
        VStack(spacing: 8) {
            ArtworkView(
                source: .path(album.artURL),
                seed: "\(album.artist) \(album.title)",
                size: .lg,
                shape: .detail
            )
            .frame(width: 240, height: 240)
            .shadow(color: .black.opacity(0.5), radius: 18, y: 10)
            .padding(.top, 8)
            .padding(.bottom, 6)

            Text(album.title)
                .font(.title2.bold())
                .foregroundStyle(Theme.primaryText)
                .multilineTextAlignment(.center)

            if !album.artist.isEmpty {
                if album.artistRef.isEmpty {
                    Text(album.artist)
                        .font(.headline)
                        .foregroundStyle(Theme.accent)
                } else {
                    NavigationLink(value: CatalogRoute.artist(ref: album.artistRef, name: album.artist)) {
                        Text(album.artist)
                            .font(.headline)
                            .foregroundStyle(Theme.accent)
                    }
                    .buttonStyle(.plain)
                    .accessibilityHint("Opens \(album.artist)")
                }
            }

            if let details {
                Text(details)
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
            }

            if let model, model.page != nil {
                albumAction(model)
                    .padding(.top, 6)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 24)
    }

    private var details: String? {
        var parts: [String] = []
        if let year = album.year { parts.append(String(year)) }
        switch album.type {
        case "single": parts.append("Single")
        case "ep": parts.append("EP")
        case "live": parts.append("Live")
        case "compilation": parts.append("Compilation")
        default: break
        }
        let count = model?.page?.tracks.count ?? album.trackCount
        if count > 0 { parts.append("\(count) song\(count == 1 ? "" : "s")") }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    @ViewBuilder
    private func albumAction(_ model: CatalogAlbumViewModel) -> some View {
        if let libraryAlbum = album.libraryAlbum {
            NavigationLink(value: libraryAlbum) {
                Label("Open in library", systemImage: "checkmark.circle.fill")
                    .font(.subheadline.weight(.semibold))
                    .padding(.horizontal, 6)
            }
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .tint(.green)
        } else if let wanted = album.wanted {
            StatusChip(status: wanted.status)
        } else if model.canWant {
            let request = CatalogWantRequest.ref(album.ref)
            CatalogWantButton(
                title: "Want album",
                isWorking: model.wants.isWorking(request),
                prominent: true,
                accessibilityLabel: "Add \(album.title) to Wanted"
            ) {
                Task { app.reportCatalogWant(await model.want(request)) }
            }
        }
    }

    @ViewBuilder
    private func songs(_ page: CatalogAlbumPage, _ model: CatalogAlbumViewModel) -> some View {
        if page.tracks.isEmpty {
            Text("The catalogs don't list this album's songs.")
                .font(.subheadline)
                .foregroundStyle(Theme.secondaryText)
                .frame(maxWidth: .infinity)
                .padding(.top, 12)
        } else {
            VStack(alignment: .leading, spacing: 4) {
                let multiDisc = Set(page.tracks.map(\.disc)).count > 1
                ForEach(Array(page.tracks.enumerated()), id: \.offset) { index, track in
                    if multiDisc, index == 0 || page.tracks[index - 1].disc != track.disc {
                        Text("Disc \(track.disc)")
                            .font(.footnote.weight(.semibold))
                            .foregroundStyle(Theme.secondaryText)
                            .padding(.horizontal, 16)
                            .padding(.top, index == 0 ? 0 : 12)
                    }
                    CatalogTrackRow(
                        track: track,
                        number: track.position > 0 ? track.position : index + 1,
                        showsArtwork: false,
                        canWant: model.canWant,
                        isWorking: model.wants.isWorking(.track(track)),
                        onWant: { Task { app.reportCatalogWant(await model.want(.track(track))) } }
                    )
                    .padding(.horizontal, 16)
                    if index < page.tracks.count - 1 {
                        Divider().overlay(Theme.hairline).padding(.leading, 48)
                    }
                }
            }
        }
    }
}

// MARK: - Showing a want's answer

extension AppModel {
    /// The server's message, as it is (§20.7), in the app's notice banner; a
    /// failure in the error banner. Wanted is checked for the new items.
    func reportCatalogWant(_ outcome: CatalogWantOutcome?) {
        switch outcome {
        case .done(let message):
            notice = message
            live.checkNow()
        case .failed(let message):
            banner = message
        case nil:
            break
        }
    }
}

// MARK: - Rows and cards

/// A song from a catalog: play it when the library has it, its Wanted status
/// when it is wanted, otherwise Want.
struct CatalogTrackRow: View {
    let track: CatalogTrack
    let number: Int
    var showsArtwork = false
    /// Who it's by, for a list of songs by many artists (Home, a mix).
    var showsArtist = false
    let canWant: Bool
    let isWorking: Bool
    let onWant: () -> Void
    /// What Play does for a song the library has. Unset, it plays the song
    /// with the rest of its album after it.
    var onPlay: (() -> Void)?

    @Environment(AppModel.self) private var app

    var body: some View {
        HStack(spacing: 12) {
            if showsArtwork {
                ArtworkView(
                    source: .path(track.artURL),
                    seed: "\(track.artist) \(track.album)",
                    size: .sm,
                    shape: .row
                )
                .frame(width: 48, height: 48)
            } else {
                Text("\(number)")
                    .font(.subheadline.monospacedDigit())
                    .foregroundStyle(Theme.tertiaryText)
                    .frame(width: 22, alignment: .trailing)
            }

            VStack(alignment: .leading, spacing: 2) {
                Text(track.title)
                    .font(.body)
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(1)
                if let line = subtitle {
                    Text(line)
                        .font(.caption)
                        .foregroundStyle(Theme.secondaryText)
                        .lineLimit(1)
                }
            }

            Spacer(minLength: 6)

            trailing
        }
        .padding(.vertical, 6)
        .contentShape(.rect)
    }

    private var subtitle: String? {
        var parts: [String] = []
        if showsArtist, !track.artist.isEmpty { parts.append(track.artist) }
        if showsArtwork, !showsArtist, !track.album.isEmpty { parts.append(track.album) }
        if track.durationS > 0 { parts.append(track.durationS.asPlaybackDuration) }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    @ViewBuilder private var trailing: some View {
        if let id = track.libraryTrackID {
            Button {
                if let onPlay {
                    onPlay()
                } else {
                    Task { await app.playLibraryTrack(id: id, albumID: track.libraryAlbumID, title: track.title) }
                }
            } label: {
                Label("Play", systemImage: "play.circle.fill")
                    .labelStyle(.iconOnly)
                    .font(.title2)
                    .foregroundStyle(Theme.accent)
            }
            .buttonStyle(.plain)
            .accessibilityLabel("Play \(track.title)")
            .accessibilityHint("It's in your library")
        } else if let wanted = track.wanted {
            StatusChip(status: wanted.status)
        } else if canWant {
            CatalogWantButton(
                title: "Want",
                isWorking: isWorking,
                accessibilityLabel: "Add \(track.title) to Wanted",
                action: onWant
            )
        }
    }
}

/// Want, with a spinner in place of its title while the server works — which
/// can be half a minute for a whole album.
struct CatalogWantButton: View {
    let title: String
    let isWorking: Bool
    var prominent = false
    let accessibilityLabel: String
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            ZStack {
                // The title stays in the layout so the button keeps its size.
                Label(title, systemImage: "plus")
                    .labelStyle(.titleAndIcon)
                    .opacity(isWorking ? 0 : 1)
                if isWorking {
                    ProgressView().controlSize(.small)
                }
            }
            .font(prominent ? .subheadline.weight(.semibold) : .caption.weight(.semibold))
            .padding(.horizontal, prominent ? 6 : 0)
        }
        .buttonStyle(.bordered)
        .buttonBorderShape(.capsule)
        .tint(prominent ? Theme.accent : nil)
        .disabled(isWorking)
        .accessibilityLabel(isWorking ? "Adding to Wanted" : accessibilityLabel)
    }
}

/// An album, EP or single in a shelf. Says when the library has it, or how
/// its Wanted request is going.
struct CatalogAlbumCard: View {
    let album: CatalogAlbum

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ArtworkView(
                source: .path(album.artURL),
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
                Text(subtitle)
                    .font(.caption)
                    .foregroundStyle(album.libraryAlbumID != nil ? .green : Theme.secondaryText)
                    .lineLimit(1)
            }
        }
        .frame(width: 148)
        .contentShape(.rect)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel([album.title, subtitle].joined(separator: ", "))
        .accessibilityAddTraits(.isButton)
    }

    private var subtitle: String {
        if album.libraryAlbumID != nil { return "In your library" }
        if let wanted = album.wanted { return "Wanted · \(wanted.status.label)" }
        return album.year.map(String.init) ?? " "
    }
}

/// An artist from a catalog: round, like every artist in the app.
struct CatalogArtistCard: View {
    let artist: CatalogArtist
    var width: CGFloat = 120

    var body: some View {
        VStack(spacing: 8) {
            ArtworkView(
                source: .path(artist.imageURL),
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
            Text(caption)
                .font(.caption2)
                .foregroundStyle(artist.libraryArtistID != nil ? .green : Theme.tertiaryText)
                .lineLimit(1)
        }
        .frame(width: width)
        .contentShape(.rect)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(artist.name), \(caption)")
        .accessibilityAddTraits(.isButton)
    }

    private var caption: String {
        if artist.libraryArtistID != nil { return "In your library" }
        if !artist.disambiguation.isEmpty { return artist.disambiguation }
        return artist.fansLabel ?? "Artist"
    }
}

// MARK: - Settings › Find New Music (§20.8)

struct CatalogSettingsView: View {
    @Environment(AppModel.self) private var app
    @State private var model: CatalogSettingsViewModel

    init(api: any CatalogAdminAPI) {
        _model = State(initialValue: CatalogSettingsViewModel(api: api))
    }

    var body: some View {
        List {
            if let error = model.errorMessage {
                Section {
                    InlineErrorView(message: error) { Task { await model.load() } }
                        .listRowInsets(EdgeInsets())
                        .listRowBackground(Color.clear)
                }
            }

            Section {
                if !model.hasLoaded {
                    HStack {
                        Spacer()
                        ProgressView()
                        Spacer()
                    }
                } else if model.catalogs.isEmpty {
                    Text("This server has no catalogs.")
                        .foregroundStyle(Theme.secondaryText)
                } else {
                    ForEach(model.catalogs) { catalog in
                        row(catalog)
                    }
                }
            } footer: {
                Text("Catalogs let everyone search for any artist and see all their music, then add it to Wanted. Artist names you search for are sent to the catalogs you turn on. The first one on is used for search.")
            }
        }
        .groupedSectionsListStyle()
        .navigationTitle("Find New Music")
        .task { await model.load() }
    }

    private func row(_ catalog: AdminCatalog) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Toggle(isOn: Binding(
                get: { catalog.enabled && !catalog.needsSetup },
                set: { on in
                    Task {
                        if await model.set(catalog, on: on) { await app.refreshCatalogs() }
                    }
                }
            )) {
                HStack(spacing: 8) {
                    Text(catalog.displayName)
                    if model.saving == catalog.name {
                        ProgressView().controlSize(.small)
                    }
                }
            }
            .disabled(catalog.needsSetup || model.saving != nil)

            if !catalog.description.isEmpty {
                Text(catalog.description)
                    .font(.footnote)
                    .foregroundStyle(Theme.secondaryText)
                    .fixedSize(horizontal: false, vertical: true)
            }
            if let setup = catalog.setup {
                Label(setup, systemImage: "wrench.and.screwdriver")
                    .font(.footnote)
                    .foregroundStyle(.orange)
                    .fixedSize(horizontal: false, vertical: true)
            }
        }
        .padding(.vertical, 4)
    }
}
