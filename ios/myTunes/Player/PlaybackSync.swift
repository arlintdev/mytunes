//
//  PlaybackSync.swift
//  myTunes
//
//  Keeping this device's playback in step with the user's other devices.
//
//  The whole mechanism is one loop. While something is playing it tells the
//  server where it is, every few seconds, and the answer says whether this
//  device still owns playback and whether it has just been handed it. There is
//  no socket (docs/API.md §12.1 says why), so the heartbeat is both the report
//  and the channel.
//
//  Three things come out of that:
//
//    * `activeDevice` — what the user sees as "Listening on Austin's Mac".
//    * `isActive == false` while playing — this device pauses, because the
//      user moved the music somewhere else.
//    * `resume` — this device was handed playback and starts at that position.
//
//  It is deliberately not load-bearing. Every network call here can fail and
//  the only consequence is that the device list is stale and a handoff takes
//  longer to notice: playback itself never depends on it. A server that has
//  never heard of these endpoints leaves a working player.
//

import Foundation
import OSLog

@MainActor
@Observable
final class PlaybackSync {

    /// Every device the user has, this one included.
    private(set) var devices: [PlaybackDevice] = []

    /// The device that owns playback, when it is **not** this one. `nil` means
    /// either this device owns it or nothing does, which the UI treats the
    /// same way: there is nothing to tell the user about.
    private(set) var elsewhere: PlaybackDevice?

    /// Whether this device currently owns playback.
    private(set) var isActive = true

    /// Set while a transfer is in flight, so the UI can disable the control
    /// rather than let it be tapped twice.
    private(set) var isTransferring = false

    private(set) var lastError: String?

    /// Devices other than this one, for a picker.
    var others: [PlaybackDevice] { devices.filter { !$0.isThisDevice } }

    /// What the play bar shows instead of this device's own player: another
    /// device owns playback and has a song to show. Nil whenever the music is
    /// here, or nowhere, or the other device has gone quiet.
    var playingElsewhere: PlaybackDevice? {
        guard let device = elsewhere, device.track != nil, !device.stale else { return nil }
        return device
    }

    /// Whether there is anywhere else to send playback.
    var canTransfer: Bool { !others.isEmpty }

    private let log = Logger(subsystem: "dev.notdone.mytunes", category: "handoff")

    private var api: any MyTunesAPI
    private weak var player: PlayerEngine?
    private var loop: Task<Void, Never>?

    /// Five seconds while playing. The contract's recommendation, and the
    /// reason is the user's perception rather than the server's load: a handoff
    /// lands within one interval, and five seconds is about the longest gap
    /// that still feels like pressing a button.
    private let playingInterval: Duration = .seconds(5)

    /// Half a minute when idle. An idle device only needs to be *visible* in
    /// the other devices' lists, and a phone in a pocket should not be waking
    /// its radio every five seconds to say nothing has changed.
    private let idleInterval: Duration = .seconds(30)

    init(api: any MyTunesAPI, player: PlayerEngine?) {
        self.api = api
        self.player = player
    }

    /// Points the heartbeat at a new client, as `PlayerEngine.replaceAPI` does.
    ///
    /// Signing in builds a fresh `APIClient` for the server that was entered,
    /// and anything still holding the launch-time one is talking to the wrong
    /// place — or to nowhere, on a first run. Named to match the two siblings
    /// so the next thing added beside them is harder to forget.
    ///
    /// The loop is restarted rather than left running: it is mid-`sleep` with
    /// the old client captured, and the first report after a sign-in is the
    /// one that puts this device in the list.
    func replaceAPI(_ api: any MyTunesAPI) {
        self.api = api
        devices = []
        elsewhere = nil
        isActive = true
        lastError = nil
        if loop != nil {
            stop()
            start()
        }
    }

    // MARK: Lifecycle

    func start() {
        guard loop == nil else { return }
        log.notice("Playback sync starting for device \(DeviceIdentity.id, privacy: .public)")
        loop = Task { [weak self] in
            while !Task.isCancelled {
                guard let self else { return }
                await self.beat()
                // Fast while something is playing here, and fast while the play
                // bar is showing something playing elsewhere — a pause or a
                // track change on the Mac should reach the phone's bar in
                // seconds, not half a minute.
                let busy = self.player?.isPlaying == true || self.playingElsewhere != nil
                let interval = busy ? self.playingInterval : self.idleInterval
                try? await Task.sleep(for: interval)
            }
        }
    }

    func stop() {
        loop?.cancel()
        loop = nil
    }

    /// Reports immediately, outside the loop's rhythm.
    ///
    /// Called on the transitions that matter — play, pause, track change, seek,
    /// resume from background — because waiting up to five seconds to report a
    /// track change means another device offering to take over the previous
    /// song.
    func reportNow() {
        Task { await beat() }
    }

    // MARK: The loop

    private func beat() async {
        guard let player else { return }

        let report = PlaybackReport(
            trackID: player.currentTrack?.id,
            positionMS: Int(max(0, player.currentTime) * 1000),
            isPlaying: player.isPlaying,
            source: player.queueSource
        )

        do {
            let state = try await api.reportPlayback(report)
            lastError = nil
            devices = state.devices
            elsewhere = state.activeDevice
            isActive = state.isActive

            // Handed playback. Taken before the pause check below, because a
            // response carrying a resume always says this device is active —
            // and starting playback is the point.
            if let resume = state.resume {
                log.notice("Taking over playback of track \(resume.track.id, privacy: .public)")
                player.play(resume.track, source: nil)
                player.seek(to: resume.positionSeconds)
                return
            }

            // Lost playback. The user moved the music elsewhere, so stop —
            // without this, both devices play the same song out of step, which
            // is the failure the feature exists to prevent.
            if !state.isActive, player.isPlaying {
                log.notice("Pausing: playback moved to another device")
                player.pause()
            }
        } catch {
            // Never surfaced as a banner. A failed heartbeat means the device
            // list is stale, and a stale device list is not something to
            // interrupt someone's music about.
            lastError = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            log.debug("Heartbeat failed: \(self.lastError ?? "", privacy: .public)")
        }
    }

    #if DEBUG
    /// One heartbeat, awaited. The loop's sleeps make the real thing
    /// untestable without either a clock abstraction or a test that waits
    /// seconds, and what is worth asserting here is what a beat *does*.
    func beatForTesting() async { await beat() }
    #endif

    // MARK: Transfers

    /// Brings playback to this device, at the position the other one is at.
    func takeOver() async {
        guard let player, !isTransferring else { return }
        isTransferring = true
        defer { isTransferring = false }

        do {
            let transfer = try await api.takePlayback()
            isActive = transfer.isActive
            elsewhere = nil
            if let track = transfer.track {
                player.play(track, source: nil)
                // The server has already advanced the position to now, so this
                // is where the music actually is rather than where the other
                // device's last heartbeat left it.
                player.seek(to: transfer.positionSeconds)
            }
            reportNow()
        } catch {
            lastError = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    /// Sends playback to another device and stops here.
    func send(to device: PlaybackDevice) async {
        guard let player, let track = player.currentTrack, !isTransferring else { return }
        isTransferring = true
        defer { isTransferring = false }

        do {
            _ = try await api.sendPlayback(
                to: device.deviceID,
                trackID: track.id,
                // This device's real position, not its last report: a client
                // transferring playback knows better than a heartbeat from up
                // to five seconds ago.
                positionMS: Int(max(0, player.currentTime) * 1000)
            )
            // Pause here at once rather than waiting for the next heartbeat to
            // say so. The response already told us we are no longer active,
            // and the user expects the music to stop when they tap.
            player.pause()
            isActive = false
            elsewhere = device
            reportNow()
        } catch {
            lastError = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    func forget(_ device: PlaybackDevice) async {
        do {
            try await api.forgetDevice(device.deviceID)
            devices.removeAll { $0.deviceID == device.deviceID }
            if elsewhere?.deviceID == device.deviceID { elsewhere = nil }
        } catch {
            lastError = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    func refresh() async {
        do {
            devices = try await api.playbackDevices()
            elsewhere = devices.first { $0.isActive && !$0.isThisDevice }
        } catch {
            lastError = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}
