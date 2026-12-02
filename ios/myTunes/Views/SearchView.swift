//
//  SearchView.swift
//  myTunes
//
//  Searches the server (which proxies the active provider) and lets the user
//  request anything that is neither already in the library nor already
//  requested, so a duplicate is never offered.
//

import SwiftUI

struct SearchView: View {
    @Environment(AppModel.self) private var app
    @State private var model: SearchViewModel?
    @State private var toast: String?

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
            .navigationTitle("Search")
            .navigationDestination(for: Album.self) { AlbumDetailView(album: $0) }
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
        .task {
            if model == nil { model = SearchViewModel(api: app.api) }
        }
    }

    @ViewBuilder
    private func content(_ model: SearchViewModel) -> some View {
        List {
            if let error = model.errorMessage {
                Section {
                    InlineErrorView(message: error) { Task { await model.search() } }
                }
                .listRowBackground(Theme.background)
            }

            if model.providerUnavailable {
                Section {
                    EmptyStateView(
                        icon: "antenna.radiowaves.left.and.right.slash",
                        title: "Provider unavailable",
                        message: "The server could not reach its music provider. Your library is unaffected — you can still play everything you already have.",
                        actionTitle: "Try Again",
                        action: { Task { await model.search() } }
                    )
                }
                .listRowBackground(Theme.background)
            } else if model.results.isEmpty {
                Section {
                    if model.isSearching {
                        HStack(spacing: 10) {
                            ProgressView()
                            Text("Searching…").foregroundStyle(Theme.secondaryText)
                        }
                        .frame(maxWidth: .infinity, alignment: .center)
                        .padding(.vertical, 30)
                    } else if model.hasSearched {
                        EmptyStateView(
                            icon: "magnifyingglass",
                            title: "No results",
                            message: "Nothing matched “\(model.query)”. Try the artist's name on its own."
                        )
                    } else {
                        EmptyStateView(
                            icon: "sparkle.magnifyingglass",
                            title: "Find something new",
                            message: "Search by artist or album. Anything you don't already have can be requested, and the server will go and get it."
                        )
                    }
                }
                .listRowBackground(Theme.background)
            } else {
                Section {
                    ForEach(model.results) { result in
                        SearchResultRow(
                            result: result,
                            isSubmitting: model.isSubmitting(result),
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
                } header: {
                    Text("\(model.results.count) result\(model.results.count == 1 ? "" : "s")")
                        .foregroundStyle(Theme.tertiaryText)
                }
            }
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .searchable(
            text: Binding(get: { model.query }, set: { model.query = $0 }),
            placement: .navigationBarDrawer(displayMode: .always),
            prompt: "Artists and albums"
        )
        .searchScopes(Binding(get: { model.scope }, set: { newValue in
            model.scope = newValue
            Task { await model.search() }
        })) {
            ForEach(SearchScope.allCases) { Text($0.label).tag($0) }
        }
        .onChange(of: model.query) { _, _ in model.queryChanged() }
        .onSubmit(of: .search) { Task { await model.search() } }
        .animation(.easeInOut(duration: 0.2), value: model.results)
    }

    private func showToast(_ message: String) {
        withAnimation { toast = message }
        Task {
            try? await Task.sleep(for: .seconds(2.2))
            withAnimation { toast = nil }
        }
    }
}

// MARK: - Result row

struct SearchResultRow: View {
    let result: SearchResult
    let isSubmitting: Bool
    let onRequest: () -> Void

    @Environment(AppModel.self) private var app

    var body: some View {
        HStack(spacing: 12) {
            ArtworkView(
                source: .path(result.artURL),
                seed: "\(result.artist ?? "") \(result.title)",
                size: .sm,
                cornerRadius: result.type == "artist" ? 25 : 6,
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
        } else if result.requested {
            Label("Requested", systemImage: "clock.badge.checkmark")
                .font(.caption2.weight(.semibold))
                .labelStyle(.titleAndIcon)
                .padding(.horizontal, 8)
                .padding(.vertical, 5)
                .background(Theme.surfaceRaised, in: .capsule)
                .foregroundStyle(Theme.secondaryText)
                .accessibilityLabel("Already requested")
        } else {
            Button(action: onRequest) {
                if isSubmitting {
                    ProgressView().controlSize(.small)
                } else {
                    Label("Request", systemImage: "plus")
                        .font(.caption.weight(.semibold))
                        .labelStyle(.titleAndIcon)
                }
            }
            .buttonStyle(.bordered)
            .buttonBorderShape(.capsule)
            .disabled(isSubmitting)
            .accessibilityLabel("Request \(result.title)")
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
        else if result.requested { parts.append("requested") }
        return parts.joined(separator: ", ")
    }
}
