//
//  DevicesView.swift
//  myTunes
//
//  "Listening on Austin's Mac" — and moving it here, or sending it there.
//
//  Two pieces, both driven by `PlaybackSync`:
//
//    * `ListeningElsewhereBar`, which appears only when another device owns
//      playback. One tap brings the music here, at the second it is actually
//      at. It is the whole feature for most uses, which is why it is a bar in
//      the way rather than something to go looking for.
//    * `DevicesSheet`, the picker, for sending playback the other way.
//
//  Nothing here is shown when there is nothing to say. A single-device
//  household sees no bar and no picker, because a device list with one row in
//  it is a worse version of no device list.
//

import SwiftUI

// MARK: - The bar

/// Shown when playback belongs to another device.
struct ListeningElsewhereBar: View {
    @Environment(AppModel.self) private var app

    private var sync: PlaybackSync { app.handoff }

    var body: some View {
        if let device = sync.elsewhere {
            Button {
                Task { await sync.takeOver() }
            } label: {
                HStack(spacing: 10) {
                    Image(systemName: device.systemImage)
                        .font(.footnote.weight(.semibold))

                    VStack(alignment: .leading, spacing: 1) {
                        Text("Listening on \(device.name)")
                            .font(.caption.weight(.semibold))
                            .lineLimit(1)
                        if let subtitle = subtitle(device) {
                            Text(subtitle)
                                .font(.caption2)
                                .foregroundStyle(Theme.secondaryText)
                                .lineLimit(1)
                        }
                    }

                    Spacer(minLength: 8)

                    if sync.isTransferring {
                        ProgressView().controlSize(.small)
                    } else {
                        Text("Play Here")
                            .font(.caption.weight(.semibold))
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(Theme.accent, in: .capsule)
                            .foregroundStyle(.white)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 9)
                .background(Theme.surfaceRaised, in: .rect(cornerRadius: 12, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .stroke(Theme.hairline)
                )
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            .foregroundStyle(Theme.primaryText)
            .disabled(sync.isTransferring)
            .accessibilityLabel("Listening on \(device.name). Play here instead.")
        }
    }

    /// What it is playing, when the device said so recently enough to be
    /// believed. A stale device gets no claim about what is playing, because
    /// it may have been killed mid-track.
    private func subtitle(_ device: PlaybackDevice) -> String? {
        if device.stale { return "Not responding" }
        if let source = device.source, !source.isEmpty { return source }
        return device.isPlaying ? "Playing" : "Paused"
    }
}

// MARK: - The picker

struct DevicesSheet: View {
    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss

    @State private var pendingForget: PlaybackDevice?

    private var sync: PlaybackSync { app.handoff }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    ForEach(sync.devices) { device in
                        row(device)
                    }
                } footer: {
                    Text(
                        "Playback moves to the device you pick and carries on from the same "
                        + "spot. It can take a few seconds to start, because the other device "
                        + "finds out on its next check-in."
                    )
                }
                .listRowBackground(Theme.surface)
            }
            .scrollContentBackground(.hidden)
            .myTunesBackground()
            .navigationTitle("Devices")
            .compactNavigationTitle()
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
            .overlay {
                if sync.devices.isEmpty {
                    // The distinction this draws is the one that matters here.
                    // A heartbeat that cannot reach the server leaves exactly
                    // the same empty list as a household with one device, and
                    // the first version of this screen showed the same
                    // reassuring sentence for both — so a completely broken
                    // feature looked like a working one with nothing to say.
                    if let error = sync.lastError {
                        EmptyStateView(
                            icon: "exclamationmark.triangle",
                            title: "Cannot reach the server",
                            message: "Devices cannot be listed: \(error)"
                        )
                    } else {
                        EmptyStateView(
                            icon: "waveform",
                            title: "No other devices",
                            message: "Sign in to myTunes somewhere else and it will appear here."
                        )
                    }
                }
            }
        }
        .task { await sync.refresh() }
        .alert(
            "Forget “\(pendingForget?.name ?? "device")”?",
            isPresented: Binding(
                get: { pendingForget != nil },
                set: { if !$0 { pendingForget = nil } }
            ),
            presenting: pendingForget
        ) { device in
            Button("Forget", role: .destructive) {
                Task { await sync.forget(device) }
            }
            Button("Cancel", role: .cancel) { pendingForget = nil }
        } message: { _ in
            Text("It comes back the next time it plays something.")
        }
    }

    private func row(_ device: PlaybackDevice) -> some View {
        Button {
            guard !device.isThisDevice else { return }
            Task { await sync.send(to: device) }
        } label: {
            HStack(spacing: 12) {
                Image(systemName: device.systemImage)
                    .font(.title3)
                    .frame(width: 28)
                    .foregroundStyle(device.isActive ? Theme.accent : Theme.secondaryText)

                VStack(alignment: .leading, spacing: 2) {
                    Text(device.isThisDevice ? "\(device.name) (this \(Platform.deviceName))" : device.name)
                        .font(.subheadline.weight(.medium))
                        .foregroundStyle(Theme.primaryText)
                        .lineLimit(1)
                    Text(status(device))
                        .font(.caption)
                        .foregroundStyle(Theme.secondaryText)
                        .lineLimit(1)
                }

                Spacer(minLength: 0)

                if device.isActive {
                    Image(systemName: "waveform")
                        .font(.caption)
                        .foregroundStyle(Theme.accent)
                        .accessibilityLabel("Playing here")
                }
            }
            .contentShape(.rect)
        }
        .buttonStyle(.plain)
        // Sending to this device is not a thing: it is already here.
        .disabled(device.isThisDevice || sync.isTransferring || app.player.currentTrack == nil)
        .swipeActions(edge: .trailing) {
            if !device.isThisDevice {
                Button(role: .destructive) {
                    pendingForget = device
                } label: {
                    Label("Forget", systemImage: "trash")
                }
            }
        }
    }

    private func status(_ device: PlaybackDevice) -> String {
        if device.stale { return "Not responding" }
        if device.isActive && device.isPlaying {
            if let source = device.source, !source.isEmpty { return "Playing · \(source)" }
            return "Playing"
        }
        if device.isActive { return "Paused" }
        if let seen = device.lastSeen {
            return "Last used \(seen.formatted(.relative(presentation: .named)))"
        }
        return "Idle"
    }
}
