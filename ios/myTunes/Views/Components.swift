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
    /// Deleting the track from the **library**, for everyone — not removing it
    /// from a list.
    ///
    /// `nil` means the row offers no delete at all, which is the default and
    /// is what every non-library list passes. The queue and Up Next are
    /// playback lists: nobody needs to destroy a file from a now-playing
    /// list, and leaving it out of them removes a whole class of mistake
    /// rather than mitigating it.
    ///
    /// Where it *is* offered the affordance is deliberately heavier than its
    /// neighbours: last in the trailing swipe set so a full swipe cannot reach
    /// it, and `.destructive` in the menu.
    ///
    /// It means "the user asked to delete this", **not** "delete this". The
    /// row does not confirm and must not: see `deleteTrackConfirmation`.
    var onDelete: (() -> Void)?

    @Environment(AppModel.self) private var app
    @State private var showingPlaylistPicker = false
    @State private var showingAlternatives = false
    @State private var sharing: ShareTarget?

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

                if track.hasVideo {
                    Image(systemName: "play.rectangle")
                        .font(.caption)
                        .foregroundStyle(Theme.secondaryText)
                        .accessibilityHidden(true)
                }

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
            // Last, so it is the furthest from the edge: `allowsFullSwipe` is
            // already false on this edge, and putting the destructive action
            // at the end means the gesture that reveals the others cannot
            // land on this one.
            if onDelete != nil {
                Button(role: .destructive) {
                    onDelete?()
                } label: {
                    Label("Delete", systemImage: "trash")
                }
            }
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
            // Radio that starts with this song (docs/API.md §19.3). Not on a
            // server from before mixes, where it could only fail.
            if app.hasMixes {
                Button("Start Radio", systemImage: "dot.radiowaves.left.and.right") {
                    Task { await app.startRadio(mixID: Mix.trackRadioID(track.id), for: track.title) }
                }
            }
            // Only when the server has a provider that can search. With none,
            // the item does not exist — because the feature does not, and an
            // item that explains why it cannot work is worse than no item.
            if app.canSearch {
                Button("Find Other Copies…", systemImage: "magnifyingglass") {
                    showingAlternatives = true
                }
            }
            videoMenuItem
            // Admins only, and only worth offering for a song: an album is
            // shared from its own screen, where that is the natural unit.
            if app.familyAdmin != nil {
                Button("Share with…", systemImage: "person.2") {
                    sharing = ShareTarget(kind: .track, id: track.id, title: track.title)
                }
            }
            if onDelete != nil {
                // After a Divider and in the destructive role, so it reads as
                // a different kind of thing from the four above it.
                Divider()
                Button("Delete from Library…", systemImage: "trash", role: .destructive) {
                    onDelete?()
                }
            }
        }
        .sheet(isPresented: $showingPlaylistPicker) {
            AddToPlaylistSheet(trackIDs: [track.id])
        }
        // A sheet, unlike the delete confirmation, can live on the row: a
        // sheet is presented by the window and the row is only its trigger, so
        // the row being re-identified underneath it does not dismiss it.
        .sheet(isPresented: $showingAlternatives) {
            AlternativesView(track: track)
        }
        .sheet(item: $sharing) { ShareSheet(target: $0) }
    }

    /// Find, follow or remove the song's music video. Offered only to an
    /// account the server lets ask for videos: everyone else simply watches
    /// the ones that are there.
    @ViewBuilder private var videoMenuItem: some View {
        if app.canRequestVideos {
            if track.hasVideo {
                Button("Remove Music Video", systemImage: "rectangle.slash") {
                    Task { _ = await app.removeVideo(for: track) }
                }
            } else if track.video?.isUnderWay == true {
                Button("Finding Music Video…", systemImage: "hourglass") {}
                    .disabled(true)
            } else {
                Button("Find Music Video", systemImage: "play.rectangle") {
                    Task { await app.findVideo(for: track) }
                }
            }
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
        if track.hasVideo { parts.append("Has a music video") }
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
            .compactNavigationTitle()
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

// MARK: - Delete confirmation

extension View {
    /// The one place a track deletion is confirmed.
    ///
    /// Attach this to a *screen*, never to a row, and have the row's
    /// `onDelete` set the binding. The reason is presentation lifetime: a row
    /// in a `List` is not a stable place to present from. Tapping Delete in
    /// the swipe actions closes the swipe, SwiftUI re-identifies the row and
    /// re-runs its body, and `@State` on the row is reset — which tore down a
    /// presentation that was still going up. The symptom was an alert that
    /// vanished before it could be tapped, and a crash on the next attempt
    /// racing the presentation that never finished cleanly. Changing the
    /// presentation style did not fix it and could not: the bug was where the
    /// state lived, not what it drew.
    ///
    /// A screen outlives every row in it, so the binding survives the row
    /// being rebuilt, and the track to delete travels in the binding rather
    /// than being implied by whichever view happens to be presenting.
    ///
    /// The confirmation names the track because "Delete" alone is not enough
    /// to act on — on a phone the swiped row is under your thumb and may not
    /// be the row you meant. It does not promise a recovery route: the audio
    /// is kept on the server for a while, but recovering it is a server-side
    /// job, and an app that says "you can undo this" when the app cannot
    /// would be lying.
    func deleteTrackConfirmation(
        for pending: Binding<Track?>,
        perform delete: @escaping (Track) -> Void
    ) -> some View {
        alert(
            "Delete “\(pending.wrappedValue?.title ?? "Song")”?",
            isPresented: Binding(
                get: { pending.wrappedValue != nil },
                set: { if !$0 { pending.wrappedValue = nil } }
            ),
            presenting: pending.wrappedValue
        ) { track in
            Button("Delete Song", role: .destructive) { delete(track) }
            Button("Cancel", role: .cancel) { pending.wrappedValue = nil }
        } message: { track in
            Text(deleteTrackWarning(for: track))
        }
    }
}

/// What deleting actually does, in the user's terms.
///
/// It says the library and not "this list", because a track deleted from a
/// playlist leaves the playlist *and* the library, and that is the part worth
/// being sure about.
func deleteTrackWarning(for track: Track) -> String {
    let who = track.artist.isEmpty ? track.album : track.artist
    let subject = who.isEmpty ? "This song" : "“\(track.title)” by \(who)"
    return "\(subject) will be removed from your library, "
        + "including every playlist and any offline copy on this device."
}

// MARK: - Sideways

extension EnvironmentValues {
    /// An iPhone on its side: short and wide, where a layout built to be
    /// scrolled upright puts one thing on the whole screen. Never on a Mac or
    /// an iPad, whose windows have the height for the upright layouts.
    var isSideways: Bool {
        #if os(iOS)
        verticalSizeClass == .compact
        #else
        false
        #endif
    }
}
