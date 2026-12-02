//
//  AudioSession.swift
//  myTunes
//
//  The engine's entire relationship with `AVAudioSession`, behind a protocol.
//
//  It is a protocol for one reason: the route-change logic in `PlayerEngine` is
//  the thing most likely to be wrong and the thing hardest to try, because
//  neither the Simulator nor a unit test has a Bluetooth device, a car stereo
//  or a route to activate against. Behind this protocol the branching can be
//  tested against a fake that records what was asked of it, and the real
//  implementation stays small enough to read in one go.
//

import AVFoundation
import Foundation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "audio-session")

@MainActor
protocol AudioSessionControlling: AnyObject {

    /// Whether we currently hold the audio session.
    ///
    /// Every route-change decision turns on this. Re-activating is only ever
    /// right when the session is already ours: if it is not, activating would
    /// take audio focus from whatever else is playing.
    var isActive: Bool { get }

    /// `.playback` / `.default` / `.longFormAudio`, set once at launch and
    /// again if media services are reset.
    func configureForLongFormPlayback()

    /// Activates the session if it is not active already, and does nothing at
    /// all if it is — so launching the app, or starting a track we are already
    /// playing, never ducks another app's audio twice.
    func activate()

    /// Re-activates the session against the route that is now current, *even
    /// though it is already active*.
    ///
    /// This is the one call `activate()` cannot make, and the reason this
    /// protocol has two methods that look the same. See
    /// `PlayerEngine.handleRouteChange(reasonRaw:)`.
    ///
    /// `then` runs on the main actor once the session has been re-activated,
    /// so the caller can nudge the player afterwards rather than before.
    func reactivate(then: @escaping @MainActor () -> Void)

    func deactivate()

    /// Forgets that we hold the session without calling into AVFoundation, for
    /// the one case where the system has already torn it down underneath us
    /// (`AVAudioSession.mediaServicesWereResetNotification`).
    func markInactive()

    /// Port types and port names of the current output route, for the log line
    /// on a route change. Split in two because a port *type* is a constant
    /// (`BluetoothA2DPOutput`) while a port *name* is the user's own device
    /// name, which does not belong in a log at `.public`.
    func currentOutput() -> (types: String, names: String)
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
        // Deliberately NOT `guard !isActive else { return }`.
        //
        // `isActive` is only this object's belief. iOS tears the session down
        // underneath us — an interruption, losing a route, media services
        // resetting — without the flag ever being cleared. Trusting it meant
        // that after the first such event every later play skipped
        // `setActive(true)` entirely: AVPlayer reported `.playing`, the UI and
        // lock screen agreed, and nothing was audible. Intermittently, and
        // for the rest of the app's lifetime.
        //
        // It also missed the commonest Bluetooth case outright. Connecting a
        // device *during* playback posts `.newDeviceAvailable` and is handled
        // in `handleRouteChange`; pressing play with a device *already*
        // connected posts nothing, so this is the only code that runs — and it
        // was returning early.
        //
        // `setActive(true)` is idempotent and cheap when the session is
        // already active, so calling it on every play costs nothing. The
        // laziness that stops the app ducking other audio comes from *when*
        // this is called — only from the play paths, never at launch — not
        // from the flag.
        isActive = true
        Task.detached(priority: .userInitiated) { [weak self] in
            do {
                try AVAudioSession.sharedInstance().setActive(true)
                // Where the audio is actually going, recorded at the moment
                // playback starts. Silence-while-showing-playing is only
                // diagnosable with this: it says whether iOS believes the
                // output is the Bluetooth device, the speaker, or somewhere
                // else entirely. Port *types* are public; the port names are
                // the user's own device names and stay private.
                let route = AVAudioSession.sharedInstance().currentRoute
                let types = route.outputs.map(\.portType.rawValue).joined(separator: ",")
                log.notice("Audio session active. outputs=\(types, privacy: .public) count=\(route.outputs.count, privacy: .public)")
            } catch {
                log.error("Could not activate the audio session: \(error.localizedDescription)")
                await MainActor.run { [weak self] in self?.isActive = false }
            }
        }
    }

    /// Forces the re-activation that `activate()` refuses to do.
    ///
    /// `setActive(true)` on an already-active session makes the session
    /// re-negotiate its output, which is what binds us to a route that changed
    /// underneath us. The `isActive` guard here is not the guard from
    /// `activate()` inverted for its own sake: it is what keeps this call
    /// honest. It only ever runs while the session is already ours, so it can
    /// never take audio focus that we did not already have.
    func reactivate(then: @escaping @MainActor () -> Void) {
        guard isActive else { return }
        Task.detached(priority: .userInitiated) { [weak self] in
            do {
                try AVAudioSession.sharedInstance().setActive(true)
            } catch {
                log.error("Could not re-activate for the new route: \(error.localizedDescription)")
                await MainActor.run { [weak self] in self?.isActive = false }
                return
            }
            await MainActor.run { then() }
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

    func currentOutput() -> (types: String, names: String) {
        let outputs = AVAudioSession.sharedInstance().currentRoute.outputs
        return (
            types: outputs.map(\.portType.rawValue).joined(separator: ","),
            names: outputs.map(\.portName).joined(separator: ",")
        )
    }
}
