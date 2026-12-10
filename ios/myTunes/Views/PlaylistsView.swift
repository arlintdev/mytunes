//
//  PlaylistsView.swift
//  myTunes
//

import SwiftUI

struct PlaylistsView: View {
    @Binding var path: NavigationPath

    @Environment(AppModel.self) private var app
    @State private var showingCreate = false
    @State private var newName = ""
    @State private var renaming: Playlist?
    @State private var renameText = ""
    @State private var sharing: ShareTarget?

    var body: some View {
        let model = app.tabs.playlists
        NavigationStack(path: $path) {
            content(model)
            .myTunesBackground()
            .navigationTitle("Playlists")
            .navigationDestination(for: Playlist.self) { PlaylistDetailView(playlist: $0) }
            .toolbar {
                ToolbarItem(placement: .barTrailing) {
                    Button("New Playlist", systemImage: "plus") {
                        newName = ""
                        showingCreate = true
                    }
                    .accessibilityLabel("New playlist")
                }
            }
            .alert("New Playlist", isPresented: $showingCreate) {
                TextField("Name", text: $newName)
                Button("Create") {
                    Task { await model.create(name: newName) }
                }
                Button("Cancel", role: .cancel) {}
            }
            .sheet(item: $sharing) { ShareSheet(target: $0) }
            .alert("Rename Playlist", isPresented: Binding(
                get: { renaming != nil },
                set: { if !$0 { renaming = nil } }
            )) {
                TextField("Name", text: $renameText)
                Button("Save") {
                    if let renaming { Task { await model.rename(renaming, to: renameText) } }
                    renaming = nil
                }
                Button("Cancel", role: .cancel) { renaming = nil }
            }
        }
        .task { await model.load() }
    }

    @ViewBuilder
    private func content(_ model: PlaylistsViewModel) -> some View {
        List {
            if let error = model.errorMessage {
                Section { InlineErrorView(message: error) { Task { await model.reload() } } }
                    .listRowBackground(Theme.background)
            }

            if model.isLoading && !model.hasLoadedOnce {
                HStack(spacing: 10) {
                    ProgressView()
                    Text("Loading playlists…").foregroundStyle(Theme.secondaryText)
                }
                .listRowBackground(Theme.background)
            } else if model.playlists.isEmpty {
                Section {
                    EmptyStateView(
                        icon: "music.note.list",
                        title: "No playlists",
                        message: "Make one, then add tracks from any album with a long press.",
                        actionTitle: "New Playlist",
                        action: { newName = ""; showingCreate = true }
                    )
                }
                .listRowBackground(Theme.background)
            } else {
                ForEach(model.playlists) { playlist in
                    NavigationLink(value: playlist) {
                        HStack(spacing: 14) {
                            ZStack {
                                RoundedRectangle(cornerRadius: ArtworkShape.row.radius, style: .continuous)
                                    .fill(Theme.placeholderGradient(for: playlist.name))
                                Image(systemName: "music.note.list")
                                    .foregroundStyle(.white.opacity(0.75))
                            }
                            .frame(width: 50, height: 50)
                            .accessibilityHidden(true)

                            VStack(alignment: .leading, spacing: 2) {
                                Text(playlist.name)
                                    .font(.body.weight(.medium))
                                    .foregroundStyle(Theme.primaryText)
                                Text(subtitle(playlist))
                                    .font(.caption)
                                    .foregroundStyle(Theme.secondaryText)
                            }
                        }
                        .padding(.vertical, 4)
                    }
                    .accessibilityLabel("\(playlist.name), \(subtitle(playlist))")
                    .listRowBackground(Theme.surface)
                    // A playlist shared with this account is read-only for it:
                    // no Delete or Rename to swipe to, because the server
                    // would refuse both.
                    .swipeActions(edge: .trailing) {
                        if !playlist.shared {
                            Button(role: .destructive) {
                                Task { await model.delete(playlist) }
                            } label: {
                                Label("Delete", systemImage: "trash")
                            }
                            Button {
                                renameText = playlist.name
                                renaming = playlist
                            } label: {
                                Label("Rename", systemImage: "pencil")
                            }
                            .tint(Theme.accentSecondary)
                        }
                    }
                    .contextMenu {
                        if app.familyAdmin != nil, !playlist.shared {
                            Button("Share with…", systemImage: "person.2") {
                                sharing = ShareTarget(kind: .playlist, id: playlist.id, title: playlist.name)
                            }
                        }
                    }
                }
            }
        }
        .groupedSectionsListStyle()
        .scrollContentBackground(.hidden)
        .refreshable { await model.reload() }
    }

    private func subtitle(_ playlist: Playlist) -> String {
        var parts = ["\(playlist.trackCount) track\(playlist.trackCount == 1 ? "" : "s")"]
        if playlist.shared { parts.insert("Shared with you", at: 0) }
        if playlist.durationS > 0 { parts.append(playlist.durationS.asApproximateDuration) }
        return parts.joined(separator: " · ")
    }
}

// MARK: - Playlist detail

struct PlaylistDetailView: View {
    let playlist: Playlist

    @Environment(AppModel.self) private var app
    @State private var model: PlaylistDetailViewModel?
    @State private var isEditing = false
    @State private var pendingDeletion: Track?

    var body: some View {
        Group {
            if let model {
                content(model)
            } else {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .myTunesBackground()
        .navigationTitle(playlist.name)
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
            // Reordering and removing are the owner's. A shared playlist is
            // played here, not edited, so there is nothing to put in edit mode.
            if !playlist.shared {
                ToolbarItem(placement: .barTrailing) {
                    Button(isEditing ? "Done" : "Edit") { isEditing.toggle() }
                        .accessibilityLabel(isEditing ? "Finish editing" : "Edit playlist order")
                }
            }
        }
        .task {
            if model == nil {
                model = PlaylistDetailViewModel(api: app.api, playlistID: playlist.id, offline: app.offline)
            }
            await model?.load()
        }
        // Changed elsewhere — an agent, another device, something Wanted arriving —
        // while this screen is open: show it. See LiveUpdates.
        .onChange(of: app.live.playlists) { _, _ in Task { await model?.reload() } }
        .onChange(of: app.live.library) { _, _ in Task { await model?.reload() } }
    }

    @ViewBuilder
    private func content(_ model: PlaylistDetailViewModel) -> some View {
        List {
            if let error = model.errorMessage {
                Section { InlineErrorView(message: error) { Task { await model.reload() } } }
                    .listRowBackground(Theme.background)
            }

            if !model.tracks.isEmpty {
                Section {
                    PlayShuffleButtons(
                        play: { app.player.play(model.tracks, source: playlist.name) },
                        shuffle: {
                            app.player.play(model.tracks, source: playlist.name, shuffled: true)
                        }
                    )
                }
                .listRowBackground(Theme.background)
                .listRowSeparator(.hidden)
            }

            if model.isLoading && model.tracks.isEmpty {
                HStack(spacing: 10) {
                    ProgressView()
                    Text("Loading…").foregroundStyle(Theme.secondaryText)
                }
                .listRowBackground(Theme.background)
            } else if model.tracks.isEmpty {
                Section {
                    EmptyStateView(
                        icon: "music.note",
                        title: "Empty playlist",
                        message: "Long-press a track anywhere in myTunes and choose “Add to Playlist”."
                    )
                }
                .listRowBackground(Theme.background)
            } else {
                Section {
                    ForEach(Array(model.tracks.enumerated()), id: \.element.id) { index, track in
                        TrackRow(
                            track: track,
                            number: index + 1,
                            showsArtwork: true,
                            isCurrent: app.player.currentTrack?.id == track.id,
                            onPlay: {
                                app.player.play(model.tracks, startingAt: index, source: playlist.name, picked: true)
                            },
                            onToggleFavorite: { Task { await model.toggleFavorite(track) } },
                            onDelete: app.canDelete ? { pendingDeletion = track } : nil
                        )
                        .listRowBackground(Theme.background)
                        .listRowSeparatorTint(Theme.hairline)
                    }
                    .onDelete { offsets in Task { await model.remove(atOffsets: offsets) } }
                    .onMove { offsets, destination in
                        Task { await model.move(fromOffsets: offsets, toOffset: destination) }
                    }
                    .deleteDisabled(playlist.shared)
                    .moveDisabled(playlist.shared)
                } header: {
                    Text(playlist.shared
                         ? "Shared with you · \(model.tracks.count) track\(model.tracks.count == 1 ? "" : "s")"
                         : "\(model.tracks.count) track\(model.tracks.count == 1 ? "" : "s")")
                        .foregroundStyle(Theme.tertiaryText)
                }
            }
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .rowEditing(isEditing)
        .refreshable { await model.reload() }
    }
}
