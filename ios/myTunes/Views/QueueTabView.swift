//
//  QueueTabView.swift
//  myTunes
//
//  "a queue tab on the bottom, if there is a queue."
//
//  The queue is the one list in myTunes that exists only sometimes, so it gets
//  a tab only sometimes — and the tab is *not constructed* when the queue is
//  empty, the same rule Search and Wanted follow when no provider can search
//  them. Hiding or disabling a tab leaves a hole where something used to be;
//  not building it leaves a bottom bar that is simply the right shape.
//
//  The same list serves this tab and the sheet Now Playing opens, so there is
//  one definition of what the queue looks like and one set of gestures to
//  learn. `QueueList` is that definition; the two wrappers differ only in
//  their chrome.
//
//  One deliberate omission. This build also adds deleting a track from the
//  library, which is destructive, confirmed and permanent. "Remove from queue"
//  and "Delete from library" would otherwise be two swipe actions on rows that
//  look identical, one of which skips a song for the afternoon and the other
//  of which removes the user's music. So the queue offers no library delete at
//  all — `TrackRow`'s `onDelete` is left nil here. Nobody needs to destroy a
//  file from a now-playing list, and leaving it out removes the whole class of
//  mistake instead of trying to style its way around it.
//

import SwiftUI

// MARK: - The list

struct QueueList: View {
    @Environment(AppModel.self) private var app

    private var player: PlayerEngine { app.player }

    var body: some View {
        List {
            if let current = player.currentTrack {
                Section("Playing") {
                    TrackRow(
                        track: current,
                        showsArtwork: true,
                        isCurrent: true,
                        onPlay: { player.togglePlayPause() }
                    )
                    .listRowBackground(Theme.background)
                    .listRowSeparatorTint(Theme.hairline)
                    // The current track is not removable from here: taking
                    // what is playing out of the queue is "skip", and there
                    // are three controls for that already.
                    .deleteDisabled(true)
                    .moveDisabled(true)
                }
            }

            Section {
                // The station filling the queue, if one is: what it is, what
                // it is doing, and the way to stop it.
                if let station = player.station {
                    RadioStationRow(station: station, stop: player.stopRadio)
                        .listRowBackground(Theme.background)
                        .listRowSeparatorTint(Theme.hairline)
                        .deleteDisabled(true)
                        .moveDisabled(true)
                }
                if player.upNext.isEmpty {
                    Text("Nothing queued after this.")
                        .foregroundStyle(Theme.secondaryText)
                        .listRowBackground(Theme.background)
                }
                // `player.upNext` is a window on the live queue, so when
                // shuffle is on this is the order that will actually play —
                // the engine keeps the original separately in
                // `unshuffledQueue` and nothing here reads it. Showing the
                // pre-shuffle order would be showing a list that does not
                // happen.
                ForEach(Array(player.upNext.enumerated()), id: \.element.id) { offset, track in
                    TrackRow(
                        track: track,
                        showsArtwork: true,
                        onPlay: { jump(to: track) }
                    )
                    .listRowBackground(Theme.background)
                    .listRowSeparatorTint(Theme.hairline)
                    // Removing from the queue is not destructive and is not
                    // confirmed: nothing is lost, the track stays in the
                    // library, and it is a gesture the user will make dozens
                    // of times. The label says queue so it can never be read
                    // as the delete in the library lists.
                    .swipeActions(edge: .trailing, allowsFullSwipe: true) {
                        Button {
                            player.removeFromQueue(atOffsets: IndexSet(integer: offset))
                        } label: {
                            Label("Remove from Queue", systemImage: "minus.circle")
                        }
                        .tint(Theme.surfaceRaised)
                    }
                }
                .onMove { player.moveInUpNext(fromOffsets: $0, toOffset: $1) }
            } header: {
                if !player.upNext.isEmpty {
                    Text("Up Next · \(player.upNext.count)")
                        .foregroundStyle(Theme.tertiaryText)
                }
            }
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
    }

    /// Tapping a row plays it, rather than only selecting it. The queue keeps
    /// its shape: the tracks between here and there stay where they are, which
    /// is what `play(at:)` does and what "jump to this one" means.
    private func jump(to track: Track) {
        guard let index = player.queue.firstIndex(where: { $0.id == track.id }) else { return }
        player.play(at: index, picked: true)
    }
}

// MARK: - Radio

/// The radio station filling the queue (docs/API.md §22), at the top of Up
/// Next: its name, "Finding new songs…" while it is getting songs the library
/// doesn't have, and Stop Radio. Stopping keeps the songs it has queued.
struct RadioStationRow: View {
    let station: RadioStation
    let stop: () -> Void

    var body: some View {
        HStack(spacing: 12) {
            Image(systemName: "dot.radiowaves.left.and.right")
                .font(.body.weight(.semibold))
                .foregroundStyle(Theme.accent)
                .frame(width: 40, height: 40)
                .background(Theme.surfaceRaised, in: .rect(cornerRadius: 8, style: .continuous))
                .accessibilityHidden(true)

            VStack(alignment: .leading, spacing: 2) {
                Text(station.title)
                    .font(.body)
                    .foregroundStyle(Theme.primaryText)
                    .lineLimit(1)
                Group {
                    if station.isDownloading {
                        HStack(spacing: 6) {
                            ProgressView()
                                .controlSize(.mini)
                            Text("Finding new songs…")
                        }
                    } else if !station.subtitle.isEmpty {
                        Text(station.subtitle)
                    }
                }
                .font(.caption)
                .foregroundStyle(Theme.secondaryText)
                .lineLimit(1)
            }

            Spacer(minLength: 8)

            Button("Stop Radio", action: stop)
                .buttonStyle(.bordered)
                .buttonBorderShape(.capsule)
                .controlSize(.small)
                .tint(Theme.accent)
                .accessibilityHint("Keeps the songs already queued")
        }
        .padding(.vertical, 2)
    }
}

// MARK: - The tab

struct QueueTabView: View {
    @Binding var path: NavigationPath

    @Environment(AppModel.self) private var app
    @State private var isEditing = false

    var body: some View {
        NavigationStack(path: $path) {
            QueueList()
                .myTunesBackground()
                .navigationTitle("Queue")
                // Where the queue came from belongs under the title, not in a
                // toolbar slot: a leading toolbar item is drawn as a small
                // circular chip and truncates an album name to three letters.
                .navigationSubtitle(app.player.queueSource ?? "")
                .rowEditing(isEditing)
                .toolbar {
                    if Platform.hasListEditMode {
                        ToolbarItem(placement: .barTrailing) {
                            Button(isEditing ? "Done" : "Reorder") {
                                withAnimation { isEditing.toggle() }
                            }
                            .accessibilityLabel(isEditing ? "Finish reordering" : "Reorder the queue")
                        }
                    }
                }
        }
        // Reordering mode cannot outlive the thing being reordered: a queue
        // that empties while the list is in edit mode would come back in it.
        .onChange(of: app.player.queue.count) { _, count in
            if count == 0 { isEditing = false }
        }
    }
}
