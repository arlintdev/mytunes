//
//  MacQueueView.swift
//  myTunes for Mac
//
//  The queue, as a Mac list: double-click a row to jump to it, drag to
//  reorder, Delete to remove, arrow keys to move through it.
//
//  This section only exists while the queue does — see `AppSection` — so it is
//  never the empty screen with a sentence in the middle that a permanent Queue
//  tab would have to be.
//
//  It is its own view rather than the phone's `QueueView` because the phone's
//  is a sheet with an Edit button, and edit mode is the iOS answer to a list
//  that cannot be dragged without one. A Mac list can.
//

import SwiftUI

struct MacQueueView: View {
    @Environment(AppModel.self) private var app

    @State private var selection: Set<Int> = []

    private var player: PlayerEngine { app.player }

    var body: some View {
        List(selection: $selection) {
            if let current = player.currentTrack {
                Section("Playing") {
                    MacQueueRow(
                        track: current,
                        isCurrent: true,
                        play: { player.resume() },
                        remove: nil
                    )
                    .tag(current.id)
                }
            }

            Section {
                ForEach(player.upNext) { track in
                    MacQueueRow(
                        track: track,
                        isCurrent: false,
                        play: { play(track) },
                        remove: { remove(track) }
                    )
                    .tag(track.id)
                }
                .onMove { offsets, destination in
                    player.moveInUpNext(fromOffsets: offsets, toOffset: destination)
                }
            } header: {
                // The station filling the queue, if one is, heads the songs
                // it queued: they are Up Next, and it is where they come from.
                if let station = player.station {
                    RadioQueueHeader(station: station, count: player.upNext.count, stop: player.stopRadio)
                } else {
                    Text("Up Next")
                }
            }
        }
        .listStyle(.inset)
        .scrollContentBackground(.hidden)
        .myTunesBackground()
        .navigationTitle("Queue")
        .toolbar {
            ToolbarItem(placement: .barTrailing) {
                Button("Clear Queue", systemImage: "trash") {
                    Task { await player.stopAndClear() }
                }
                .help("Stops playback and empties the queue")
                .accessibilityLabel("Clear the queue")
            }
        }
        // The Delete key, which is what a Mac user will reach for before they
        // find a context menu.
        .onDeleteCommand(perform: removeSelection)
    }

    // MARK: Actions

    private func play(_ track: Track) {
        guard let index = player.queue.firstIndex(of: track) else { return }
        player.play(at: index, picked: true)
    }

    private func remove(_ track: Track) {
        guard let offset = player.upNext.firstIndex(of: track) else { return }
        player.removeFromQueue(atOffsets: IndexSet(integer: offset))
    }

    private func removeSelection() {
        // Offsets into Up Next, which is what `removeFromQueue` takes. The
        // playing track is in the list but cannot be removed from under
        // itself, so a selection that includes it simply does not name it.
        let offsets = IndexSet(
            player.upNext.enumerated()
                .filter { selection.contains($0.element.id) }
                .map(\.offset)
        )
        guard !offsets.isEmpty else { return }
        player.removeFromQueue(atOffsets: offsets)
        selection = []
    }
}

// MARK: - Row

/// One queue row.
///
/// `TrackRow` is shared with the phone and brings a context menu of its own
/// (play next, queue, favourite, add to playlist), none of which makes sense
/// for a track that is *already* in the queue — and a nested context menu
/// would shadow it anyway. So the queue has its own row, with the two actions
/// a queue row has.
private struct MacQueueRow: View {
    let track: Track
    let isCurrent: Bool
    let play: () -> Void
    /// `nil` for the track that is playing: it cannot be removed from under
    /// itself.
    let remove: (() -> Void)?

    @Environment(AppModel.self) private var app

    var body: some View {
        HStack(spacing: 10) {
            ArtworkView(
                source: .album(id: track.albumID),
                seed: "\(track.artist) \(track.album)",
                size: .sm,
                shape: .row
            )
            .frame(width: 34, height: 34)

            VStack(alignment: .leading, spacing: 1) {
                Text(track.title)
                    .font(.body)
                    .foregroundStyle(isCurrent ? Theme.accent : Theme.primaryText)
                    .lineLimit(1)
                Text(track.artist)
                    .font(.caption)
                    .foregroundStyle(Theme.secondaryText)
                    .lineLimit(1)
            }

            Spacer(minLength: 8)

            if isCurrent {
                Image(systemName: app.player.isPlaying ? "speaker.wave.2.fill" : "speaker.fill")
                    .font(.caption)
                    .foregroundStyle(Theme.accent)
                    .accessibilityHidden(true)
            }

            Text(track.durationS.asPlaybackDuration)
                .font(.caption.monospacedDigit())
                .foregroundStyle(Theme.tertiaryText)
                .accessibilityHidden(true)
        }
        .padding(.vertical, 3)
        .contentShape(.rect)
        // Double-click to play, which is the Mac gesture; a single click
        // selects, so the keyboard and the mouse agree about what is selected.
        .onTapGesture(count: 2, perform: play)
        .contextMenu {
            Button("Play", systemImage: "play.fill", action: play)
            if let remove {
                Button("Remove from Queue", systemImage: "minus.circle", action: remove)
            }
        }
        .accessibilityElement(children: .combine)
        .accessibilityLabel(
            "\(track.title), \(track.artist)" + (isCurrent ? ", now playing" : "")
        )
        .accessibilityHint("Double-click to play")
    }
}
