//
//  AudioSession.swift
//  myTunes
//
//  The engine's entire relationship with `AVAudioSession`, behind a protocol.
//
//  A protocol so the engine's session handling — interruptions, unplugging
//  headphones, media services resetting — can be tested against a fake that
//  records what was asked of it. Neither the Simulator nor a unit test has a
//  real route to activate against.
//

import AVFoundation
import Foundation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "audio-session")

@MainActor
protocol AudioSessionControlling: AnyObject {

    /// Whether we currently hold the audio session.
    var isActive: Bool { get }

    /// `.playback` / `.default` / `.longFormAudio`, set once at launch and
    /// again if media services are reset.
    func configureForLongFormPlayback()

    /// Activates the session if it is not active already, and does nothing at
    /// all if it is — so launching the app, or starting a track we are already
    /// playing, never ducks another app's audio twice.
    func activate()

    func deactivate()

    /// Forgets that we hold the session without calling into AVFoundation, for
    /// the cases where the system has already taken it away underneath us — an
    /// interruption, or `mediaServicesWereResetNotification`. The guard in
    /// `activate()` depends on this being called: without it, the flag would
    /// still say active after a phone call and the next play would skip
    /// re-activating, leaving the player running into a session it no longer
    /// has.
    func markInactive()
}

// MARK: - The real thing

@MainActor
final class AudioSession: AudioSessionControlling {

    private(set) var isActive = false

    func configureForLongFormPlayback() {
        do {
            // `.playback` with no options is deliberate: it is what gets music
            // out of the A2DP (high quality, output-only) Bluetooth profile.
            // Passing `.allowBluetoothHFP` (the option that used to be spelled
            // `.allowBluetooth`) would opt the session into HFP — the
            // hands-free *call* profile, 8 or 16 kHz mono — and every track
            // would come out of a Bluetooth speaker sounding like a phone
            // call. `.allowBluetoothA2DP` is implicit for `.playback`, so the
            // right way to ask for A2DP here is to ask for nothing.
            try AVAudioSession.sharedInstance().setCategory(
                .playback,
                mode: .default,
                policy: .longFormAudio
            )
        } catch {
            log.error("Could not set the audio session category: \(error.localizedDescription)")
        }
    }

    /// Activated lazily so launching the app does not duck whatever else is
    /// playing. `setActive` can block for tens of milliseconds, and iOS raises
    /// a hang-risk runtime issue if it is called on the main thread, so it runs
    /// off the main actor.
    func activate() {
        guard !isActive else { return }
        isActive = true
        Task.detached(priority: .userInitiated) { [weak self] in
            do {
                try AVAudioSession.sharedInstance().setActive(true)
            } catch {
                log.error("Could not activate the audio session: \(error.localizedDescription)")
                await MainActor.run { [weak self] in self?.isActive = false }
            }
        }
    }

    func deactivate() {
        guard isActive else { return }
        isActive = false
        Task.detached(priority: .utility) {
            try? AVAudioSession.sharedInstance().setActive(
                false, options: .notifyOthersOnDeactivation
            )
        }
    }

    func markInactive() {
        isActive = false
    }
}
