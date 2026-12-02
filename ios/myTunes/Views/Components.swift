//
//  Components.swift
//  myTunes
//
//  Shared rows, chips, empty and error states.
//

import SwiftUI

// MARK: - Track row

struct TrackRow: View {
    let track: Track
    /// `nil` shows artwork instead of a track number.
    var number: Int?
    var showsArtwork = false
    /// Adds the album to the subtitle, for a flat list where a title and an
    /// artist are not enough to tell two rows apart.
    var showsAlbum = false
    var isCurrent = false
    var onPlay: () -> Void
    var onToggleFavorite: (() -> Void)?

    @Environment(AppModel.self) private var app
    @State private var showingPlaylistPicker = false

    var body: some View {
        Button(action: onPlay) {
            HStack(spacing: 12) {
                leading

                VStack(alignment: .leading, spacing: 2) {
                    Text(track.title)
                        .font(.body)
                        .foregroundStyle(isCurrent ? Theme.accent : Theme.primaryText)
                        .lineLimit(1)
                    if showsArtwork {
                        Text(subtitle)
                            .font(.caption)
                            .foregroundStyle(Theme.secondaryText)
                            .lineLimit(1)
                    } else if let quality = track.qualityLabel {
                        Text(quality)
                            .font(.caption2)
                            .foregroundStyle(Theme.tertiaryText)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 4)

                if track.favorite {
                    Image(systemName: "heart.fill")
                        .font(.caption)
                        .foregroundStyle(Theme.accent)
                        .accessibilityHidden(true)
                }

                Text(track.durationS.asPlaybackDuration)
                    .font(.caption.monospacedDigit())
                    .foregroundStyle(Theme.tertiaryText)
                    .accessibilityHidden(true)
            }
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        .accessibilityElement(children: .combine)
        .accessibilityLabel(accessibilityDescription)
        .accessibilityHint("Plays this track")
        .accessibilityAddTraits(.isButton)
        .swipeActions(edge: .leading, allowsFullSwipe: true) {
            Button {
                app.player.playNext(track)
            } label: {
                Label("Play Next", systemImage: "text.insert")
            }
            .tint(Theme.accentSecondary)
        }
        .swipeActions(edge: .trailing, allowsFullSwipe: false) {
            if let onToggleFavorite {
                Button {
                    onToggleFavorite()
                } label: {
                    Label(
                        track.favorite ? "Unfavourite" : "Favourite",
                        systemImage: track.favorite ? "heart.slash" : "heart"
                    )
                }
                .tint(Theme.accent)
            }
            Button {
                app.player.appendToQueue([track])
            } label: {
                Label("Queue", systemImage: "text.append")
            }
            .tint(Theme.surfaceRaised)
        }
        .contextMenu {
            Button("Play", systemImage: "play.fill", action: onPlay)
            Button("Play Next", systemImage: "text.insert") { app.player.playNext(track) }
            Button("Add to Queue", systemImage: "text.append") { app.player.appendToQueue([track]) }
            if let onToggleFavorite {
                Button(
                    track.favorite ? "Remove from Favourites" : "Add to Favourites",
                    systemImage: track.favorite ? "heart.slash" : "heart",
                    action: onToggleFavorite
                )
            }
            Button("Add to Playlist…", systemImage: "music.note.list") {
                showingPlaylistPicker = true
            }
        }
        .sheet(isPresented: $showingPlaylistPicker) {
            AddToPlaylistSheet(trackIDs: [track.id])
        }
    }

    @ViewBuilder private var leading: some View {
        if showsArtwork {
            ArtworkView(
                source: .album(id: track.albumID),
                seed: "\(track.artist) \(track.album)",
                size: .sm,
                shape: .row
            )
            .frame(width: 44, height: 44)
        } else if isCurrent {
            Image(systemName: app.player.isPlaying ? "speaker.wave.2.fill" : "speaker.fill")
                .font(.caption)
                .foregroundStyle(Theme.accent)
                .frame(width: 26, alignment: .center)
                .accessibilityHidden(true)
        } else {
            Text("\(number ?? track.number)")
                .font(.footnote.monospacedDigit())
                .foregroundStyle(Theme.tertiaryText)
                .frame(width: 26, alignment: .center)
                .accessibilityHidden(true)
        }
    }

    private var subtitle: String {
        guard showsAlbum, !track.album.isEmpty, track.album != track.title else {
            return track.artist
        }
        // An untagged file has no artist, and a dangling separator in front of
        // the album looks like a bug rather than like missing metadata.
        guard !track.artist.isEmpty else { return track.album }
        return "\(track.artist) · \(track.album)"
    }

    private var accessibilityDescription: String {
        var parts = [track.title, track.artist]
        if showsArtwork { parts.append(track.album) }
        parts.append(durationSpoken)
        if track.favorite { parts.append("Favourite") }
        if isCurrent { parts.append("Now playing") }
        return parts.joined(separator: ", ")
    }

    private var durationSpoken: String {
        let minutes = track.durationS / 60
        let seconds = track.durationS % 60
        return "\(minutes) minutes \(seconds) seconds"
    }
}

// MARK: - Status chip

struct StatusChip: View {
    let status: RequestStatus

    var body: some View {
        Label(status.label, systemImage: status.systemImage)
            .font(.caption2.weight(.semibold))
            .labelStyle(.titleAndIcon)
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .background(tint.opacity(0.18), in: .capsule)
            .foregroundStyle(tint)
    }

    private var tint: Color {
        switch status {
        case .available: .green
        case .failed: .red
        case .cancelled: Theme.tertiaryText
        case .downloading, .importing: Theme.accentSecondary
        case .pending, .searching: Theme.secondaryText
        }
    }
}

// MARK: - Empty & error states

struct EmptyStateView: View {
    let icon: String
    let title: String
    let message: String
    var actionTitle: String?
    var action: (() -> Void)?

    var body: some View {
        VStack(spacing: 14) {
            Image(systemName: icon)
                .font(.system(size: 42, weight: .light))
                .foregroundStyle(Theme.tertiaryText)
            Text(title)
                .font(.headline)
                .foregroundStyle(Theme.primaryText)
            Text(message)
                .font(.subheadline)
                .foregroundStyle(Theme.secondaryText)
                .multilineTextAlignment(.center)
                .fixedSize(horizontal: false, vertical: true)
            if let actionTitle, let action {
                Button(actionTitle, action: action)
                    .buttonStyle(.bordered)
                    .padding(.top, 4)
            }
        }
        .frame(maxWidth: 360)
        .padding(32)
        .frame(maxWidth: .infinity)
    }
}

struct InlineErrorView: View {
    let message: String
    var retry: (() -> Void)?

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label(message, systemImage: "exclamationmark.triangle.fill")
                .font(.footnote)
                .foregroundStyle(Theme.primaryText)
                .fixedSize(horizontal: false, vertical: true)
            if let retry {
                Button("Try Again", action: retry)
                    .font(.footnote.weight(.semibold))
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.red.opacity(0.12), in: .rect(cornerRadius: 12))
        .overlay(RoundedRectangle(cornerRadius: 12).stroke(Color.red.opacity(0.25)))
    }
}

// MARK: - Section header with a play / shuffle pair

struct PlayShuffleButtons: View {
    let play: () -> Void
    let shuffle: () -> Void

    var body: some View {
        HStack(spacing: 12) {
            Button(action: play) {
                Label("Play", systemImage: "play.fill")
                    .font(.body.weight(.semibold))
                    .frame(maxWidth: .infinity)
                    .frame(minHeight: 26)
            }
            .buttonStyle(.borderedProminent)
            .accessibilityLabel("Play all")

            Button(action: shuffle) {
                Label("Shuffle", systemImage: "shuffle")
                    .font(.body.weight(.semibold))
                    .frame(maxWidth: .infinity)
                    .frame(minHeight: 26)
            }
            .buttonStyle(.bordered)
            .accessibilityLabel("Shuffle all")
        }
        .controlSize(.large)
    }
}

// MARK: - Add to playlist

struct AddToPlaylistSheet: View {
    let trackIDs: [Int]

    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss

    @State private var playlists: [Playlist] = []
    @State private var isLoading = true
    @State private var errorMessage: String?
    @State private var newName = ""
    @State private var isCreating = false

    var body: some View {
        NavigationStack {
            List {
                if isLoading {
                    HStack {
                        ProgressView()
                        Text("Loading playlists…").foregroundStyle(Theme.secondaryText)
                    }
                } else {
                    if let errorMessage {
                        Section { InlineErrorView(message: errorMessage) { Task { await load() } } }
                    }
                    Section("Add to") {
                        if playlists.isEmpty {
                            Text("No playlists yet.")
                                .foregroundStyle(Theme.secondaryText)
                        }
                        ForEach(playlists) { playlist in
                            Button {
                                Task { await add(to: playlist) }
                            } label: {
                                HStack {
                                    Label(playlist.name, systemImage: "music.note.list")
                                    Spacer()
                                    Text("\(playlist.trackCount)")
                                        .foregroundStyle(Theme.tertiaryText)
                                        .font(.caption.monospacedDigit())
                                }
                            }
                            .accessibilityLabel("Add to \(playlist.name)")
                        }
                    }
                    Section("New playlist") {
                        HStack {
                            TextField("Playlist name", text: $newName)
                            Button("Create") {
                                Task { await createAndAdd() }
                            }
                            .disabled(newName.trimmingCharacters(in: .whitespaces).isEmpty || isCreating)
                        }
                    }
                }
            }
            .navigationTitle(trackIDs.count == 1 ? "Add to Playlist" : "Add \(trackIDs.count) Tracks")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
            }
            .task { await load() }
        }
    }

    private func load() async {
        isLoading = true
        errorMessage = nil
        do {
            playlists = try await app.api.playlists(limit: 200, offset: 0).items
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    private func add(to playlist: Playlist) async {
        do {
            try await app.api.addTracks(playlistID: playlist.id, trackIDs: trackIDs, position: nil)
            dismiss()
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    private func createAndAdd() async {
        isCreating = true
        defer { isCreating = false }
        do {
            let playlist = try await app.api.createPlaylist(
                name: newName.trimmingCharacters(in: .whitespaces)
            )
            try await app.api.addTracks(playlistID: playlist.id, trackIDs: trackIDs, position: nil)
            dismiss()
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}
