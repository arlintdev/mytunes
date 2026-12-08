//
//  ArtistDetailView.swift
//  myTunes
//

import SwiftUI

struct ArtistDetailView: View {
    let artist: Artist

    @Environment(AppModel.self) private var app
    @State private var model: ArtistDetailViewModel?

    @Environment(\.isSideways) private var isSideways

    /// Smaller tiles sideways, as in the library.
    private var columns: [GridItem] {
        [GridItem(.adaptive(minimum: isSideways ? 120 : 150, maximum: isSideways ? 160 : 240), spacing: 16)]
    }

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
                        play: { Task { await playAll(shuffled: false, model: model) } },
                        shuffle: { Task { await playAll(shuffled: true, model: model) } }
                    )
                    .padding(.horizontal, 16)

                    if model.isLoading && model.detail == nil {
                        ProgressView().padding(.top, 30)
                    } else if let detail = model.detail {
                        if detail.albums.isEmpty {
                            EmptyStateView(
                                icon: "square.stack.3d.up.slash",
                                title: "No albums",
                                message: "Nothing by \(artist.name) has been scanned in yet."
                            )
                        } else {
                            LazyVGrid(columns: columns, spacing: 20) {
                                ForEach(detail.albums) { album in
                                    NavigationLink(value: album) { AlbumTile(album: album) }
                                        .buttonStyle(.plain)
                                }
                            }
                            .padding(.horizontal, 16)
                        }
                    }

                    if !model.related.isEmpty {
                        HomeRow("Fans also like") {
                            ForEach(model.related) { other in
                                NavigationLink(value: other) { ArtistCard(artist: other, width: 110) }
                                    .buttonStyle(.plain)
                            }
                        }
                        .padding(.top, 10)
                    }
                }
            }
            .padding(.bottom, 28)
        }
        .myTunesBackground()
        .navigationTitle(artist.name)
        .compactNavigationTitle()
        .refreshable { await model?.reload() }
        .task {
            if model == nil { model = ArtistDetailViewModel(api: app.api, artistID: artist.id) }
            await model?.load()
        }
        // Changed elsewhere — an agent, another device, something Wanted arriving —
        // while this screen is open: show it. See LiveUpdates.
        .onChange(of: app.live.library) { _, _ in Task { await model?.reload() } }
    }

    private var header: some View {
        VStack(spacing: 12) {
            ArtworkView(
                source: .path(artist.artURL),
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
            Text("\(artist.albumCount) album\(artist.albumCount == 1 ? "" : "s") · \(artist.trackCount) tracks")
                .font(.caption)
                .foregroundStyle(Theme.secondaryText)

            // This artist and the ones that go with them, different each time
            // (docs/API.md §19.3). Beside the name rather than among Play and
            // Shuffle: those play this artist; radio plays a neighbourhood.
            if app.hasMixes {
                Button {
                    Task { await app.startRadio(mixID: Mix.artistRadioID(artist.id), for: artist.name) }
                } label: {
                    Label("Radio", systemImage: "dot.radiowaves.left.and.right")
                        .font(.subheadline.weight(.semibold))
                        .padding(.horizontal, 6)
                }
                .buttonStyle(.bordered)
                .buttonBorderShape(.capsule)
                .tint(Theme.accent)
                .accessibilityLabel("\(artist.name) Radio")
                .accessibilityHint("Plays \(artist.name) and artists like them")
                .padding(.top, 2)
            }
        }
        .padding(.horizontal, 24)
    }

    private func playAll(shuffled: Bool, model: ArtistDetailViewModel) async {
        let tracks = await model.allTracks()
        guard !tracks.isEmpty else { return }
        app.player.play(tracks, source: artist.name, shuffled: shuffled)
    }
}
