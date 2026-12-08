//
//  AlternativesView.swift
//  myTunes
//
//  "Find another copy of this": hold a song, see what a provider has, and
//  either take a copy alongside or swap it in.
//
//  The sheet knows nothing about which provider answers or what it considers
//  an alternative. It asks the server for alternatives to a track id and
//  renders the rows that come back, including the query the server used —
//  which is in the response precisely so a search that finds nothing useful
//  can be understood rather than guessed at. See docs/API.md §13.
//
//  It is only reachable when a provider reports `search`. On a server with no
//  such provider the menu item does not exist, because the feature does not.
//

import SwiftUI

struct AlternativesView: View {
    let track: Track

    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss

    @State private var alternatives: Alternatives?
    @State private var isLoading = true
    @State private var errorMessage: String?
    /// Refs currently being requested, so a row shows progress and cannot be
    /// tapped twice.
    @State private var working: Set<String> = []
    /// Refs this sheet has already requested, which the server's `requested`
    /// flag will not know about until the list is reloaded.
    @State private var requested: Set<String> = []
    @State private var pendingReplacement: SearchResult?
    @State private var source: String?

    var body: some View {
        NavigationStack {
            content
                .myTunesBackground()
                .navigationTitle("Other Copies")
                .compactNavigationTitle()
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done") { dismiss() }
                    }
                }
        }
        .task { await load() }
        // The confirmation lives on the sheet, not on a row: a row in a list is
        // not a stable place to present from, and a presentation anchored to
        // one is torn down when the list re-identifies it. Same reason the
        // delete confirmation moved out of `TrackRow`.
        .alert(
            "Replace “\(track.title)”?",
            isPresented: Binding(
                get: { pendingReplacement != nil },
                set: { if !$0 { pendingReplacement = nil } }
            ),
            presenting: pendingReplacement
        ) { candidate in
            Button("Replace", role: .destructive) {
                Task { await request(candidate, replacing: true) }
            }
            Button("Cancel", role: .cancel) { pendingReplacement = nil }
        } message: { candidate in
            // Says what will actually happen, in order, because the honest
            // sequence is reassuring: nothing is lost until the new copy is
            // really there.
            Text(
                "\(candidate.title) will be downloaded. Once it is in your library it takes this "
                + "track's place in every playlist, and the old copy is removed. "
                + "If the download fails, nothing changes."
            )
        }
    }

    @ViewBuilder
    private var content: some View {
        if isLoading {
            VStack(spacing: 12) {
                ProgressView()
                Text("Looking for other copies…")
                    .font(.footnote)
                    .foregroundStyle(Theme.secondaryText)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if let errorMessage {
            EmptyStateView(
                icon: "exclamationmark.triangle",
                title: "Could not search",
                message: errorMessage
            )
        } else if let alternatives, alternatives.results.isEmpty {
            EmptyStateView(
                icon: "magnifyingglass",
                title: "Nothing else found",
                // The query, so "nothing found" is a fact about a search the
                // user can see rather than a dead end.
                message: alternatives.query.isEmpty
                    ? "There was nothing to search for."
                    : "Searched for “\(alternatives.query)”."
            )
        } else if let alternatives {
            List {
                Section {
                    ForEach(alternatives.results) { result in
                        row(result)
                    }
                } header: {
                    Text("Searched for “\(alternatives.query)”")
                        .foregroundStyle(Theme.tertiaryText)
                } footer: {
                    Text(
                        "Want keeps both copies. Replace swaps this one out once the new "
                        + "copy has arrived — your playlists and favourites move with it."
                    )
                }
                .listRowBackground(Theme.surface)
            }
            .scrollContentBackground(.hidden)
        }
    }

    private func row(_ result: SearchResult) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 12) {
                ArtworkView(
                    source: .path(result.artURL),
                    seed: "\(result.artist ?? "") \(result.title)",
                    size: .sm,
                    shape: .row
                )
                .frame(width: 44, height: 44)

                VStack(alignment: .leading, spacing: 2) {
                    Text(result.title)
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(Theme.primaryText)
                        .lineLimit(2)
                    Text(subtitle(result))
                        .font(.caption)
                        .foregroundStyle(Theme.secondaryText)
                        .lineLimit(1)
                }
                Spacer(minLength: 0)
            }

            if working.contains(result.ref) {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text("Adding to Wanted…")
                        .font(.caption)
                        .foregroundStyle(Theme.secondaryText)
                }
            } else if requested.contains(result.ref) || result.requested {
                Label("Wanted", systemImage: "checkmark.circle.fill")
                    .font(.caption)
                    .foregroundStyle(Theme.accent)
            } else {
                HStack(spacing: 10) {
                    Button("Want") {
                        Task { await request(result, replacing: false) }
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)

                    Button("Replace") { pendingReplacement = result }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.small)
                        .tint(Theme.accent)
                }
            }
        }
        .padding(.vertical, 4)
    }

    private func subtitle(_ result: SearchResult) -> String {
        var parts: [String] = []
        if let artist = result.artist, !artist.isEmpty { parts.append(artist) }
        if let year = result.year { parts.append(String(year)) }
        if result.inLibrary { parts.append("Already in your library") }
        return parts.isEmpty ? result.type.capitalized : parts.joined(separator: " · ")
    }

    // MARK: Actions

    private func load() async {
        isLoading = true
        errorMessage = nil
        // The first search source, by name. The client passes back a name it
        // was given and never invents one.
        source = app.searchSources.first?.name
        do {
            alternatives = try await app.api.alternatives(
                trackID: track.id, limit: 20, source: source
            )
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    private func request(_ result: SearchResult, replacing: Bool) async {
        pendingReplacement = nil
        working.insert(result.ref)
        defer { working.remove(result.ref) }

        do {
            if replacing {
                _ = try await app.api.createReplacementRequest(
                    ref: result.ref, replacing: track.id
                )
            } else {
                _ = try await app.api.createRequest(ref: result.ref, note: nil)
            }
            requested.insert(result.ref)
            app.banner = replacing
                ? "Replacing “\(track.title)”. It stays until the new copy arrives."
                : "Added “\(result.title)” to Wanted."
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}
