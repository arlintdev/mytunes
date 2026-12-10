//
//  PlayerEngine.swift
//  myTunes
//
//  Everything audio: the AVPlayer, the queue, the audio session, Now Playing
//  info, remote commands, interruptions and route changes. Nothing else in the
//  app touches AVFoundation.
//
//  MainActor-isolated on purpose — AVPlayer, MPNowPlayingInfoCenter and
//  MPRemoteCommandCenter all want the main thread, and keeping the queue here
//  too means the UI reads consistent state with no bridging.
//

import AVFoundation
import Foundation
import MediaPlayer
import Observation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "player")

enum RepeatMode: String, CaseIterable, Sendable {
    case off, all, one

    var next: RepeatMode {
        switch self {
        case .off: .all
        case .all: .one
        case .one: .off
        }
    }

    var systemImage: String {
        switch self {
        case .off, .all: "repeat"
        case .one: "repeat.1"
        }
    }

    var accessibilityLabel: String {
        switch self {
        case .off: "Repeat off"
        case .all: "Repeat queue"
        case .one: "Repeat one track"
        }
    }
}

@MainActor
@Observable
final class PlayerEngine {

    // MARK: Observable state

    private(set) var queue: [Track] = []
    private(set) var currentIndex: Int?
    private(set) var isPlaying = false
    private(set) var isBuffering = false
    /// An explanation once buffering has gone on long enough that a spinner
    /// is no longer honest.
    ///
    /// AVPlayer sits in `.waitingToPlayAtSpecifiedRate` indefinitely when a
    /// stream is starved — it does not time out and it does not error. The
    /// app used to show a spinner over artwork and leave `isPlaying` true, so
    /// a stalled stream and a playing one looked identical. That is how a
    /// network problem got mistaken for a Bluetooth audio problem: Bluetooth
    /// and Wi-Fi share the 2.4GHz radio, A2DP starves the stream, and the UI
    /// claimed everything was fine.
    private(set) var stallMessage: String?
    private var stallWatch: Task<Void, Never>?
    /// Playhead in seconds. Updated ~4x/second while playing.
    private(set) var currentTime: Double = 0
    /// Duration of the current item, from the asset once known, else metadata.
    private(set) var duration: Double = 0
    private(set) var repeatMode: RepeatMode = .off
    private(set) var isShuffled = false
    /// A human-readable description of where the queue came from, e.g. an album
    /// title, shown on the Now Playing screen.
    private(set) var queueSource: String?
    private(set) var lastError: String?

    /// Set while the user drags the scrubber so the UI stops fighting the
    /// periodic time observer.
    var isScrubbing = false
    var scrubTime: Double = 0

    var displayTime: Double { isScrubbing ? scrubTime : currentTime }

    var currentTrack: Track? {
        guard let currentIndex, queue.indices.contains(currentIndex) else { return nil }
        return queue[currentIndex]
    }

    var hasNext: Bool {
        guard let currentIndex else { return false }
        return repeatMode != .off || currentIndex + 1 < queue.count
    }

    var hasPrevious: Bool { currentIndex != nil && !queue.isEmpty }

    var upNext: [Track] {
        guard let currentIndex, currentIndex + 1 < queue.count else { return [] }
        return Array(queue[(currentIndex + 1)...])
    }

    var progressFraction: Double {
        guard duration > 0 else { return 0 }
        return min(1, max(0, displayTime / duration))
    }

    // MARK: Volume and equalisation

    /// Whether to level tracks to the server's loudness target.
    ///
    /// Persisted, and off by default: it changes how every track sounds, and a
    /// feature that quietly alters playback is one the user should turn on
    /// rather than discover.
    var volumeEqualization: Bool {
        didSet {
            guard volumeEqualization != oldValue else { return }
            UserDefaults.standard.set(volumeEqualization, forKey: Self.equalizationKey)
            applyVolume()
        }
    }

    /// The app's own output level, 0...1.
    ///
    /// Only macOS surfaces this. On iOS the hardware buttons and the Control
    /// Centre slider are the volume control, and a second one inside the app
    /// would be a second answer to the same question — but a Mac has no
    /// per-app volume anywhere in the system, so without this there is no way
    /// to make myTunes quieter than everything else.
    var volume: Double {
        didSet {
            guard volume != oldValue else { return }
            UserDefaults.standard.set(volume, forKey: Self.volumeKey)
            applyVolume()
        }
    }

    /// What equalisation did to the current track, for display. `nil` when it
    /// is off or there is nothing to say.
    var loudnessDescription: String? {
        Loudness.describe(gainDB: currentTrack?.gainDB, enabled: volumeEqualization)
    }

    private static let equalizationKey = "VolumeEqualizationEnabled"
    private static let volumeKey = "PlayerVolume"

    /// The saved volume, or full volume on a first run.
    ///
    /// `UserDefaults.double(forKey:)` returns 0 for a missing key, which would
    /// start a fresh install silent and look exactly like a broken player.
    private static func restoredVolume() -> Double {
        guard UserDefaults.standard.object(forKey: volumeKey) != nil else { return 1 }
        return max(0, min(1, UserDefaults.standard.double(forKey: volumeKey)))
    }

    /// Pushes the current volume and the current track's gain onto the player.
    ///
    /// Called on every track change as well as on every settings change,
    /// because the multiplier is per track: the whole point is that the next
    /// track is set differently from this one.
    private func applyVolume() {
        // A video's soundtrack is a different file from the one the gain was
        // measured on, so it plays at its own level.
        let multiplier = Loudness.multiplier(
            forGainDB: isPlayingVideo ? nil : currentTrack?.gainDB, enabled: volumeEqualization
        )
        player.volume = Float(max(0, min(1, volume * multiplier)))
    }

    #if os(macOS)
    /// The player itself, for the Mac's AirPlay button.
    ///
    /// macOS has no audio session to route through: on a Mac, AirPlay is per
    /// player, and the route picker has to be handed the very AVPlayer whose
    /// audio it should send to the HomePod. On iOS the system route covers
    /// every player and this is not needed.
    var routingPlayer: AVPlayer { player }
    #endif

    // MARK: Private state

    private var api: any MyTunesAPI
    private let player: AVPlayer = {
        let p = AVPlayer()
        return p
    }()
    private var timeObserver: Any?
    private var statusObservation: NSKeyValueObservation?
    private var timeControlObservation: NSKeyValueObservation?
    private var notificationTokens: [any NSObjectProtocol] = []
    /// Observers tied to the current `AVPlayerItem`, replaced on every load.
    private var itemTokens: [any NSObjectProtocol] = []

    /// Order before shuffle, so toggling shuffle off restores it.
    private var unshuffledQueue: [Track] = []
    #if os(iOS)
    private let session: any AudioSessionControlling
    #endif
    /// Where offline copies of favourites live. A value type doing nothing but
    /// file-system lookups, so the engine can ask it on every track load.
    private let offline: OfflineLibrary
    /// True while the current item is a local offline copy, so a failure can
    /// fall back to streaming rather than look like a dead track.
    private(set) var isPlayingLocalCopy = false

    // MARK: Music videos (docs/API.md §18.4)

    /// True while the current item is the song's music video rather than its
    /// audio. The video's own soundtrack is what plays, so there is one item
    /// and one clock: nothing to keep in sync.
    private(set) var isPlayingVideo = false

    /// The person's choice in Now Playing, for this session: false plays the
    /// audio even where a video could play.
    var prefersVideo = true {
        didSet { if prefersVideo != oldValue { reconcileVideo() } }
    }

    /// Whether the setting and the network allow a video now. Set by the app
    /// from `VideoPolicy`.
    var videoAllowed = false {
        didSet { if videoAllowed != oldValue { reconcileVideo() } }
    }

    /// Whether anyone can see the app. A video nobody is looking at is data
    /// spent for nothing, so going to the background switches to the audio.
    var isInForeground = true {
        didSet { if isInForeground != oldValue { reconcileVideo() } }
    }

    /// The player a video surface draws from.
    var videoPlayer: AVPlayer { player }

    /// Songs whose video would not play this session. They stay on audio
    /// rather than failing again on every replay.
    private var videoFailedTrackIDs: Set<Int> = []

    /// Where to start the item being installed, and whether to play once
    /// there. Applied when the item is ready: AVPlayer only seeks an item it
    /// has loaded, and starting it before the seek would play a moment of the
    /// song's opening first.
    private var pendingStart: (seconds: Double, play: Bool)?

    /// Whether this track should play as its video right now.
    func wantsVideo(for track: Track) -> Bool {
        track.hasVideo && videoAllowed && prefersVideo && isInForeground
            && !videoFailedTrackIDs.contains(track.id)
    }
    private var nowPlayingArtworkKey: Int?
    private var retriedCurrentItemAfterAuthFailure = false

    #if os(iOS)
    /// What the last route change resolved to, and how many times the session
    /// has been re-activated because one moved our output. Both are read by
    /// the tests, and both are worth having in a bug report.
    private(set) var lastRouteChangeAction: RouteChangeAction?
    #endif

    /// For `POST /history`.
    private var playStartedAt: Date?
    private var playedMilliseconds: Double = 0

    // MARK: Radio (docs/API.md §22)

    /// The radio station playing, or nil. While there is one, it keeps the
    /// queue ten songs ahead.
    private(set) var station: RadioStation?
    /// The station an ask for more songs is out for, so a song starting
    /// meanwhile does not send a second one…
    private var radioAskingFor: String?
    /// …but asks again once it is answered, with the queue as it is then.
    private var radioAskAgain = false
    /// Asks again a minute on while the station is downloading songs.
    private var radioTimer: Task<Void, Never>?
    /// How long that minute is. A setting only so the tests need not wait.
    var radioRecheckInterval: Duration = .seconds(60)

    // MARK: Init

    #if os(iOS)
    init(
        api: any MyTunesAPI,
        session: any AudioSessionControlling = AudioSession(),
        offline: OfflineLibrary = OfflineLibrary()
    ) {
        self.api = api
        self.session = session
        self.offline = offline
        // Restored before anything plays, so the first track is already at
        // the right level rather than correcting itself a moment later.
        self.volumeEqualization = UserDefaults.standard.bool(forKey: Self.equalizationKey)
        self.volume = Self.restoredVolume()
        session.configureForLongFormPlayback()
        observePlayer()
        observeNotifications()
        configureRemoteCommands()
    }
    #else
    /// The Mac engine, which has no audio session to take, to configure, or to
    /// be interrupted out of — see `activateAudioSession()` below.
    ///
    /// `MPRemoteCommandCenter` is set up here just as it is on iOS: on macOS it
    /// is what makes this the system's Now Playing app, which is what makes the
    /// keyboard's media keys arrive as play / pause / next / previous.
    init(
        api: any MyTunesAPI,
        offline: OfflineLibrary = OfflineLibrary()
    ) {
        self.api = api
        self.offline = offline
        // Restored before anything plays, so the first track is already at
        // the right level rather than correcting itself a moment later.
        self.volumeEqualization = UserDefaults.standard.bool(forKey: Self.equalizationKey)
        self.volume = Self.restoredVolume()
        observePlayer()
        configureRemoteCommands()
        applyVolume()
    }
    #endif

    /// Takes the audio session, on the platform that has one.
    ///
    /// macOS has no `AVAudioSession`. There is no category to set, no session
    /// to activate, and no route to re-bind to when the output moves: AVPlayer
    /// plays into the system's output, and which device that is belongs to the
    /// user and to the system rather than to this app.
    ///
    /// So the Mac build has no session object. Not an object whose methods do
    /// nothing — one of those would read, at every call site, as though there
    /// were a session being managed, and the first person to debug silent
    /// playback on the Mac would go looking for it. These two calls, the
    /// interruption and route-change layer below, and `AudioSession.swift`
    /// itself are simply not part of the Mac target.
    private func activateAudioSession() {
        #if os(iOS)
        session.activate()
        #endif
    }

    private func deactivateAudioSession() {
        #if os(iOS)
        session.deactivate()
        #endif
    }

    isolated deinit {
        if let timeObserver { player.removeTimeObserver(timeObserver) }
        for token in notificationTokens + itemTokens { NotificationCenter.default.removeObserver(token) }
    }

    /// Swapped when the app signs in, signs out, or enters demo mode.
    func replaceAPI(_ api: any MyTunesAPI) {
        // Stopped on the server it was started on.
        endRadio()
        self.api = api
        Task { await stopAndClear() }
    }

    // MARK: - Transport

    /// Replaces the queue with `tracks` and starts at `index`.
    ///
    /// `picked` says the listener tapped that one song to play it — in a
    /// list or a search result — rather than playing the whole album,
    /// playlist or mix: it is a pick, and moving on from an early song for
    /// it is a skip (docs/API.md §22.4).
    func play(
        _ tracks: [Track], startingAt index: Int = 0, source: String? = nil,
        shuffled: Bool = false, picked: Bool = false
    ) {
        play(
            tracks, startingAt: index, source: source, shuffled: shuffled,
            leaving: picked ? .pickedAnother : .playedCollection, pick: picked
        )
    }

    private func play(
        _ tracks: [Track], startingAt index: Int, source: String?, shuffled: Bool,
        leaving: ListeningRules.Leaving, pick: Bool
    ) {
        guard !tracks.isEmpty else { return }
        let chosen = tracks[min(max(index, 0), tracks.count - 1)]
        // Something else is playing now, so the radio has ended.
        endRadio()
        leave(leaving, for: chosen)
        if pick { signal(.pick, chosen) }

        unshuffledQueue = tracks
        queueSource = source
        isShuffled = shuffled

        if shuffled {
            let first = tracks[min(max(index, 0), tracks.count - 1)]
            var rest = tracks
            rest.remove(at: min(max(index, 0), tracks.count - 1))
            queue = [first] + rest.shuffled()
            currentIndex = 0
        } else {
            queue = tracks
            currentIndex = min(max(index, 0), tracks.count - 1)
        }
        loadCurrentItem(autoPlay: true)
    }

    func play(_ track: Track, source: String? = nil, picked: Bool = false) {
        play([track], startingAt: 0, source: source, picked: picked)
    }

    func togglePlayPause() {
        guard currentTrack != nil else { return }
        if isPlaying {
            player.pause()
        } else {
            activateAudioSession()
            player.play()
        }
        updateNowPlayingPlaybackState()
    }

    func resume() {
        guard currentTrack != nil, !isPlaying else { return }
        activateAudioSession()
        player.play()
        updateNowPlayingPlaybackState()
    }

    func pause() {
        guard isPlaying else { return }
        player.pause()
        updateNowPlayingPlaybackState()
    }

    func next() {
        advance(userInitiated: true)
    }

    /// Restarts the current track when more than 3 seconds in — the convention
    /// every other music app uses.
    func previous() {
        guard let currentIndex else { return }
        if currentTime > 3 {
            seek(to: 0)
            return
        }
        if currentIndex > 0 {
            leave(.previous)
            self.currentIndex = currentIndex - 1
            loadCurrentItem(autoPlay: true)
        } else if repeatMode == .all, !queue.isEmpty {
            leave(.previous)
            self.currentIndex = queue.count - 1
            loadCurrentItem(autoPlay: true)
        } else {
            seek(to: 0)
        }
    }

    func seek(to seconds: Double) {
        let clamped = max(0, min(seconds, duration > 0 ? duration : seconds))
        let time = CMTime(seconds: clamped, preferredTimescale: 600)
        player.seek(to: time, toleranceBefore: .zero, toleranceAfter: .zero) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                self.currentTime = clamped
                self.updateNowPlayingPlaybackState()
            }
        }
    }

    /// Seeks a freshly installed item to where the other source was, then
    /// plays if it was playing.
    private func startAt(_ seconds: Double, play: Bool) {
        let clamped = max(0, min(seconds, duration > 0 ? duration - 1 : seconds))
        currentTime = clamped
        player.seek(
            to: CMTime(seconds: clamped, preferredTimescale: 600),
            toleranceBefore: .zero, toleranceAfter: .zero
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                if play { self.player.play() }
                self.updateNowPlayingPlaybackState()
            }
        }
    }

    func skip(by seconds: Double) {
        seek(to: currentTime + seconds)
    }

    /// Jumps to a song in the queue. `picked` when the listener tapped it in
    /// Up Next: a pick, and moving on from an early song for it a skip.
    func play(at index: Int, picked: Bool = false) {
        guard queue.indices.contains(index) else { return }
        if picked {
            leave(.pickedAnother, for: queue[index])
            signal(.pick, queue[index])
        } else {
            reportPlayIfNeeded()
        }
        currentIndex = index
        loadCurrentItem(autoPlay: true)
    }

    func stopAndClear() async {
        endRadio()
        reportPlayIfNeeded()
        player.pause()
        player.replaceCurrentItem(with: nil)
        queue = []
        unshuffledQueue = []
        currentIndex = nil
        currentTime = 0
        duration = 0
        isPlaying = false
        isPlayingLocalCopy = false
        isPlayingVideo = false
        pendingStart = nil
        videoFailedTrackIDs = []
        queueSource = nil
        MPNowPlayingInfoCenter.default().nowPlayingInfo = nil
        MPNowPlayingInfoCenter.default().playbackState = .stopped
        deactivateAudioSession()
    }

    // MARK: - Queue editing

    func playNext(_ track: Track) {
        guard let currentIndex else {
            play([track])
            return
        }
        queue.insert(track, at: min(currentIndex + 1, queue.count))
        updateNowPlayingQueueInfo()
    }

    func appendToQueue(_ tracks: [Track]) {
        guard !queue.isEmpty else {
            play(tracks)
            return
        }
        queue.append(contentsOf: tracks)
        updateNowPlayingQueueInfo()
    }

    func removeFromQueue(atOffsets offsets: IndexSet) {
        guard let currentIndex else { return }
        // Up Next is everything after the current index.
        let absolute = IndexSet(offsets.map { $0 + currentIndex + 1 })
        queue.remove(atOffsets: absolute)
        updateNowPlayingQueueInfo()
    }

    func moveInUpNext(fromOffsets offsets: IndexSet, toOffset destination: Int) {
        guard let currentIndex else { return }
        let base = currentIndex + 1
        var tail = Array(queue[base...])
        tail.move(fromOffsets: offsets, toOffset: destination)
        queue.replaceSubrange(base..., with: tail)
    }

    func toggleShuffle() {
        guard let current = currentTrack else {
            isShuffled.toggle()
            return
        }
        if isShuffled {
            queue = unshuffledQueue.isEmpty ? queue : unshuffledQueue
            currentIndex = queue.firstIndex(of: current) ?? 0
            isShuffled = false
        } else {
            if unshuffledQueue.isEmpty { unshuffledQueue = queue }
            var rest = queue
            rest.removeAll { $0.id == current.id }
            queue = [current] + rest.shuffled()
            currentIndex = 0
            isShuffled = true
        }
        updateNowPlayingQueueInfo()
    }

    func cycleRepeatMode() {
        repeatMode = repeatMode.next
    }

    /// Drops a track that has been deleted from the library out of the queue.
    ///
    /// Not cosmetic: a queue entry whose track no longer exists would be
    /// streamed from an endpoint that now answers `404`, and the user would
    /// get a playback failure for something they deliberately removed. If it
    /// is the track playing right now, playback moves on to the next one — or
    /// stops, if the queue is empty, which is what "I deleted what was
    /// playing" should do.
    func forgetDeletedTrack(trackID: Int) {
        unshuffledQueue.removeAll { $0.id == trackID }
        guard queue.contains(where: { $0.id == trackID }) else { return }

        let wasCurrent = currentTrack?.id == trackID
        // Everything before the current index that goes shifts it left.
        let removedBefore = queue.prefix(currentIndex ?? 0).count(where: { $0.id == trackID })
        queue.removeAll { $0.id == trackID }

        guard !queue.isEmpty else {
            Task { await stopAndClear() }
            return
        }
        if wasCurrent {
            // The entry at this index is now whatever followed it.
            play(at: min(max((currentIndex ?? 0) - removedBefore, 0), queue.count - 1))
        } else if let index = currentIndex {
            currentIndex = min(max(index - removedBefore, 0), queue.count - 1)
            updateNowPlayingQueueInfo()
        }
    }

    /// Mirrors a favourite toggle made elsewhere into the queue so Now Playing
    /// does not go stale.
    func updateFavorite(trackID: Int, favorite: Bool) {
        for index in queue.indices where queue[index].id == trackID {
            queue[index].favorite = favorite
        }
        for index in unshuffledQueue.indices where unshuffledQueue[index].id == trackID {
            unshuffledQueue[index].favorite = favorite
        }
    }

    // MARK: - Stall watch

    /// Escalates a long buffer into words.
    ///
    /// Two stages rather than one: a few seconds of buffering is ordinary and
    /// deserves nothing but a spinner, while twenty seconds means something is
    /// actually wrong and the user should be told what, and what to do.
    private func beginStallWatch() {
        guard stallWatch == nil else { return }
        let streaming = !isPlayingLocalCopy
        stallWatch = Task { [weak self] in
            try? await Task.sleep(for: .seconds(8))
            guard !Task.isCancelled, let self, self.isBuffering else { return }
            self.stallMessage = "Buffering…"

            try? await Task.sleep(for: .seconds(12))
            guard !Task.isCancelled, self.isBuffering else { return }
            self.stallMessage = streaming
                // Named explicitly because it is genuinely hard to guess: the
                // phone's Bluetooth and Wi-Fi share one 2.4GHz radio, so
                // headphones can starve a stream that was fine a moment ago.
                ? "Still waiting for the server. If you are on Bluetooth, it can slow Wi-Fi down — keeping favourites offline avoids this."
                : "This track is not playing. The downloaded file may be damaged."
        }
    }

    private func endStallWatch() {
        stallWatch?.cancel()
        stallWatch = nil
        stallMessage = nil
    }

    // MARK: - Item loading

    private func loadCurrentItem(autoPlay: Bool) {
        guard let track = currentTrack else { return }
        retriedCurrentItemAfterAuthFailure = false
        isBuffering = true
        lastError = nil
        currentTime = 0
        duration = Double(track.durationS)
        playStartedAt = Date()
        playedMilliseconds = 0
        updateNowPlayingInfo(for: track)
        pendingStart = nil
        isPlayingVideo = wantsVideo(for: track)
        // Per track, before the item is installed: the gain belongs to the
        // file, so a queue that mixes a loud remaster with a quiet rip is set
        // differently for each one.
        applyVolume()
        // A new song has started: the station, if one is playing, tops the
        // queue back up.
        askRadioForMore()

        // The video, where it may play, beats even an offline copy: a person
        // on Wi-Fi with the video on has asked to see it. Offline copies are
        // audio only.
        if isPlayingVideo {
            isPlayingLocalCopy = false
            resolveAndInstall(track, video: true, autoPlay: autoPlay, startAt: nil)
            return
        }

        // An offline copy beats the network every time. The check is per track
        // rather than per queue, so a queue that mixes kept and unkept tracks
        // plays each one the best way it can, mid-queue, with no reload — and a
        // local file needs no stream token at all, so there is nothing here
        // that can expire.
        if let local = offline.localURL(for: track) {
            log.notice("Playing track \(track.id, privacy: .public) from its offline copy")
            isPlayingLocalCopy = true
            install(url: local, autoPlay: autoPlay)
            return
        }
        isPlayingLocalCopy = false

        let api = self.api
        Task { [weak self] in
            do {
                let url = try await api.streamURL(for: track)
                guard let self, self.currentTrack?.id == track.id else { return }
                self.install(url: url, autoPlay: autoPlay)
            } catch {
                guard let self else { return }
                self.isBuffering = false
                self.lastError = (error as? LocalizedError)?.errorDescription
                    ?? error.localizedDescription
                log.error("Could not resolve a stream URL: \(error.localizedDescription)")
            }
        }
    }

    /// Swaps the current song between its video and its audio when what is
    /// wanted no longer matches what is playing — the network left Wi-Fi, the
    /// app went to the background, the person flipped the switch — from the
    /// same second, and playing only if it was.
    private func reconcileVideo() {
        guard let track = currentTrack else { return }
        let want = wantsVideo(for: track)
        guard want != isPlayingVideo else { return }
        let at = currentTime
        let wasPlaying = isPlaying || player.timeControlStatus == .waitingToPlayAtSpecifiedRate
        log.notice("Switching track \(track.id, privacy: .public) to its \(want ? "video" : "audio", privacy: .public) at \(Int(at))s")
        isPlayingVideo = want
        applyVolume()
        isBuffering = true
        if !want, let local = offline.localURL(for: track) {
            isPlayingLocalCopy = true
            install(url: local, autoPlay: wasPlaying, startAt: at)
            return
        }
        isPlayingLocalCopy = false
        resolveAndInstall(track, video: want, autoPlay: wasPlaying, startAt: at)
    }

    /// Fetches a tokened URL for the track's audio or video, then installs it.
    private func resolveAndInstall(_ track: Track, video: Bool, autoPlay: Bool, startAt: Double?) {
        let api = self.api
        Task { [weak self] in
            do {
                let url = video ? try await api.videoURL(for: track) : try await api.streamURL(for: track)
                guard let self, self.currentTrack?.id == track.id, self.isPlayingVideo == video else { return }
                self.install(url: url, autoPlay: autoPlay, startAt: startAt)
            } catch {
                guard let self else { return }
                self.isBuffering = false
                self.lastError = (error as? LocalizedError)?.errorDescription
                    ?? error.localizedDescription
                log.error("Could not resolve a \(video ? "video" : "stream", privacy: .public) URL: \(error.localizedDescription)")
            }
        }
    }

    /// Mirrors a song's video into the queue, so a video that finished
    /// downloading while its song was queued — or playing — is picked up.
    func updateVideos(from tracks: [Track]) {
        let byID = Dictionary(tracks.map { ($0.id, $0.video) }, uniquingKeysWith: { first, _ in first })
        var changedCurrent = false
        for index in queue.indices {
            guard let video = byID[queue[index].id], queue[index].video != video else { continue }
            queue[index].video = video
            if index == currentIndex { changedCurrent = true }
        }
        for index in unshuffledQueue.indices {
            if let video = byID[unshuffledQueue[index].id] { unshuffledQueue[index].video = video }
        }
        if changedCurrent { reconcileVideo() }
    }

    private func install(url: URL, autoPlay: Bool, startAt: Double? = nil) {
        let asset = AVURLAsset(url: url, options: [
            AVURLAssetPreferPreciseDurationAndTimingKey: true
        ])
        let item = AVPlayerItem(asset: asset)
        // 0 means "buffer as much as you sensibly can", which is what this
        // app wants. It was 10, which is a *cap*: AVPlayer was told never to
        // get more than ten seconds ahead.
        //
        // That is a reasonable setting for hour-long video where buffering
        // ahead wastes bandwidth. It is the wrong one here. These tracks are
        // three or four megabytes and download in full in a second or two on
        // a good connection, so there is nothing to save — and the cap meant
        // the buffer was always nearly empty, so any dip in throughput
        // starved playback instantly. Bluetooth is exactly such a dip: it
        // shares the 2.4GHz radio with Wi-Fi.
        //
        // Letting it run ahead means a track is usually fully buffered before
        // the radio contention matters at all.
        item.preferredForwardBufferDuration = 0
        observeStatus(of: item)
        observeLifecycle(of: item)
        if let startAt, startAt > 0.5 {
            pendingStart = (startAt, autoPlay)
            player.replaceCurrentItem(with: item)
            if autoPlay { activateAudioSession() }
            updateNowPlayingPlaybackState()
            return
        }
        pendingStart = nil
        player.replaceCurrentItem(with: item)
        if autoPlay {
            activateAudioSession()
            player.play()
        }
        updateNowPlayingPlaybackState()
    }

    /// AVPlayer cannot send an Authorization header, so an expired stream token
    /// surfaces here as a failed item. Drop the cached token, fetch a fresh one
    /// and retry exactly once.
    private func handleItemFailure(_ error: (any Error)?) {
        let nsError = error as NSError?
        handleItemFailure(
            code: nsError?.code,
            underlyingCode: (nsError?.userInfo[NSUnderlyingErrorKey] as? NSError)?.code,
            description: nsError?.localizedDescription
        )
    }

    /// Internal rather than private so the tests can drive a failure without
    /// needing AVPlayer to produce one.
    func handleItemFailure(code: Int?, underlyingCode: Int?, description: String?) {
        log.error("Player item failed: \(description ?? "unknown", privacy: .public)")

        // A video that will not play falls back to the song's audio, from the
        // same second, and the song stays on audio for the rest of the
        // session. The person came for the music; the video was extra.
        if isPlayingVideo, let track = currentTrack {
            videoFailedTrackIDs.insert(track.id)
            log.error("The video of track \(track.id, privacy: .public) would not play; playing its audio instead")
            let at = currentTime
            isPlayingVideo = false
            applyVolume()
            if let local = offline.localURL(for: track) {
                isPlayingLocalCopy = true
                install(url: local, autoPlay: true, startAt: at)
            } else {
                resolveAndInstall(track, video: false, autoPlay: true, startAt: at)
            }
            return
        }

        // A local copy that will not play is a corrupt file, or one whose name
        // promises a format its bytes are not. Throw it away and stream the
        // track instead: the user hears music now, and the next sync fetches a
        // clean copy. This is the other half of preferring local files — the
        // fallback has to exist for the preference to be safe.
        if isPlayingLocalCopy, let track = currentTrack {
            isPlayingLocalCopy = false
            offline.remove(trackID: track.id)
            log.error("The offline copy of track \(track.id, privacy: .public) would not play; streaming it instead")
            let api = self.api
            Task { [weak self] in
                do {
                    let url = try await api.streamURL(for: track)
                    guard let self, self.currentTrack?.id == track.id else { return }
                    self.install(url: url, autoPlay: true)
                } catch {
                    guard let self else { return }
                    self.isBuffering = false
                    self.lastError = "This track could not be played."
                }
            }
            return
        }

        // AVFoundation does not hand back the HTTP status, so we go by the
        // error codes that an expired stream token produces.
        let authCodes: Set<Int> = [
            NSURLErrorUserAuthenticationRequired,
            NSURLErrorNoPermissionsToReadFile,
            -12_660,  // AVFoundation's HTTP 4xx bucket
            -1_102,
        ]
        let looksLikeAuth = code.map { authCodes.contains($0) } ?? true
            || underlyingCode.map { authCodes.contains($0) } ?? false

        guard looksLikeAuth, !retriedCurrentItemAfterAuthFailure, let track = currentTrack else {
            isBuffering = false
            lastError = "This track could not be played."
            return
        }
        retriedCurrentItemAfterAuthFailure = true
        let api = self.api
        Task { [weak self] in
            await api.invalidateStreamToken()
            do {
                let url = try await api.streamURL(for: track)
                guard let self, self.currentTrack?.id == track.id else { return }
                log.notice("Retrying track \(track.id) with a fresh stream token")
                self.install(url: url, autoPlay: true)
            } catch {
                guard let self else { return }
                self.isBuffering = false
                self.lastError = "This track could not be played."
            }
        }
    }

    private func advance(userInitiated: Bool) {
        leave(userInitiated ? .next : .ended)
        guard let currentIndex else { return }

        if repeatMode == .one, !userInitiated {
            seek(to: 0)
            resume()
            return
        }
        let next = currentIndex + 1
        if queue.indices.contains(next) {
            self.currentIndex = next
            loadCurrentItem(autoPlay: true)
        } else if repeatMode != .off, !queue.isEmpty {
            self.currentIndex = 0
            loadCurrentItem(autoPlay: true)
        } else {
            // End of the queue: stop on the last track rather than tearing the
            // queue down, so the user can scrub back into it.
            player.pause()
            seek(to: 0)
            isPlaying = false
            updateNowPlayingPlaybackState()
        }
    }

    // MARK: - Observation

    private func observePlayer() {
        timeObserver = player.addPeriodicTimeObserver(
            forInterval: CMTime(seconds: 0.25, preferredTimescale: 600),
            queue: .main
        ) { [weak self] time in
            MainActor.assumeIsolated {
                guard let self, !self.isScrubbing else { return }
                self.currentTime = time.seconds.isFinite ? time.seconds : 0
                if let itemDuration = self.player.currentItem?.duration.seconds,
                   itemDuration.isFinite, itemDuration > 0 {
                    self.duration = itemDuration
                }
            }
        }

        timeControlObservation = player.observe(\.timeControlStatus, options: [.new]) { [weak self] player, _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                switch player.timeControlStatus {
                case .playing:
                    self.isPlaying = true
                    self.isBuffering = false
                    self.endStallWatch()
                case .paused:
                    self.isPlaying = false
                    self.isBuffering = false
                    self.endStallWatch()
                case .waitingToPlayAtSpecifiedRate:
                    self.isBuffering = true
                    self.beginStallWatch()
                @unknown default:
                    break
                }
                self.updateNowPlayingPlaybackState()
            }
        }
    }

    private func observeStatus(of item: AVPlayerItem) {
        statusObservation?.invalidate()
        statusObservation = item.observe(\.status, options: [.new]) { [weak self] item, _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                switch item.status {
                case .readyToPlay:
                    self.isBuffering = false
                    if item.duration.seconds.isFinite, item.duration.seconds > 0 {
                        self.duration = item.duration.seconds
                    }
                    if let start = self.pendingStart, self.player.currentItem === item {
                        self.pendingStart = nil
                        self.startAt(start.seconds, play: start.play)
                    }
                    self.updateNowPlayingPlaybackState()
                case .failed:
                    self.handleItemFailure(item.error)
                case .unknown:
                    break
                @unknown default:
                    break
                }
            }
        }
    }

    /// Observers scoped to one player item, so the handlers never need to
    /// re-check which item fired and no non-`Sendable` notification has to
    /// cross an isolation boundary.
    private func observeLifecycle(of item: AVPlayerItem) {
        let center = NotificationCenter.default
        for token in itemTokens { center.removeObserver(token) }
        itemTokens.removeAll()

        itemTokens.append(center.addObserver(
            forName: AVPlayerItem.didPlayToEndTimeNotification, object: item, queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.advance(userInitiated: false)
            }
        })

        itemTokens.append(center.addObserver(
            forName: AVPlayerItem.failedToPlayToEndTimeNotification, object: item, queue: .main
        ) { [weak self] notification in
            let error = notification.userInfo?[AVPlayerItemFailedToPlayToEndTimeErrorKey] as? NSError
            let code = error?.code
            let underlying = (error?.userInfo[NSUnderlyingErrorKey] as? NSError)?.code
            let description = error?.localizedDescription
            MainActor.assumeIsolated {
                self?.handleItemFailure(code: code, underlyingCode: underlying, description: description)
            }
        }) 
    }

    // MARK: - Interruptions and route changes
    //
    // Every notification below is an `AVAudioSession` notification, and
    // `AVAudioSession` is iOS-only: there is no interruption to be told about
    // on a Mac (no phone calls, nothing taking audio focus away from a
    // long-form player), and no route change either — the user picks an output
    // device in the system, and AVPlayer follows it without being asked.
    //
    // This whole layer, and the tests that drive it, belong to the phone.

    #if os(iOS)

    private func observeNotifications() {
        let center = NotificationCenter.default

        // Phone calls, Siri, other apps taking the session.
        notificationTokens.append(center.addObserver(
            forName: AVAudioSession.interruptionNotification, object: nil, queue: .main
        ) { [weak self] notification in
            let typeRaw = notification.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt
            let optionsRaw = notification.userInfo?[AVAudioSessionInterruptionOptionKey] as? UInt
            MainActor.assumeIsolated {
                self?.handleInterruption(typeRaw: typeRaw, optionsRaw: optionsRaw ?? 0)
            }
        })

        // Headphones unplugged, Bluetooth out of range: pause.
        notificationTokens.append(center.addObserver(
            forName: AVAudioSession.routeChangeNotification, object: nil, queue: .main
        ) { [weak self] notification in
            let reasonRaw = notification.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt
            MainActor.assumeIsolated {
                self?.handleRouteChange(reasonRaw: reasonRaw)
            }
        })

        notificationTokens.append(center.addObserver(
            forName: AVAudioSession.mediaServicesWereResetNotification, object: nil, queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                log.notice("Media services were reset; rebuilding the audio session")
                self.session.markInactive()
                self.session.configureForLongFormPlayback()
                if self.isPlaying { self.loadCurrentItem(autoPlay: true) }
            }
        })
    }

    private func handleInterruption(typeRaw: UInt?, optionsRaw: UInt) {
        guard let typeRaw, let type = AVAudioSession.InterruptionType(rawValue: typeRaw) else { return }

        switch type {
        case .began:
            // The system has already silenced us; mirror it in our state.
            player.pause()
            isPlaying = false
            // iOS deactivates our session for the duration of an interruption.
            // Record that, or `isActive` stays true and the guarded activate()
            // below would skip re-activating when the interruption ends.
            session.markInactive()
            updateNowPlayingPlaybackState()
        case .ended:
            let options = AVAudioSession.InterruptionOptions(rawValue: optionsRaw)
            if options.contains(.shouldResume) {
                session.activate()
                player.play()
                updateNowPlayingPlaybackState()
            }
        @unknown default:
            break
        }
    }

    // MARK: - Route changes

    /// What a route change does.
    enum RouteChangeAction: String, Equatable, Sendable {
        /// The output we were using has gone — headphones pulled out, a
        /// Bluetooth device out of range. Stop, rather than carry on into
        /// whatever iOS fell back to, which is usually the speaker.
        case pausePlayback
        /// Everything else. iOS moves the output itself when a device
        /// connects; there is nothing for the app to do.
        case ignore
    }

    /// The decision, as a pure function so it can be tested for every reason
    /// without a real route to change.
    nonisolated static func routeChangeAction(for reason: AVAudioSession.RouteChangeReason) -> RouteChangeAction {
        reason == .oldDeviceUnavailable ? .pausePlayback : .ignore
    }

    /// Internal rather than private so the tests can call it directly; it is
    /// otherwise only ever called by the `routeChangeNotification` observer.
    func handleRouteChange(reasonRaw: UInt?) {
        guard let reasonRaw, let reason = AVAudioSession.RouteChangeReason(rawValue: reasonRaw) else { return }
        let action = Self.routeChangeAction(for: reason)
        lastRouteChangeAction = action
        if action == .pausePlayback {
            player.pause()
            isPlaying = false
            updateNowPlayingPlaybackState()
        }
    }

    #endif

    // MARK: - Remote command centre

    private func configureRemoteCommands() {
        let centre = MPRemoteCommandCenter.shared()

        centre.playCommand.isEnabled = true
        centre.playCommand.addTarget { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self, self.currentTrack != nil else { return .noActionableNowPlayingItem }
                self.resume()
                return .success
            }
        }

        centre.pauseCommand.isEnabled = true
        centre.pauseCommand.addTarget { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self, self.currentTrack != nil else { return .noActionableNowPlayingItem }
                self.pause()
                return .success
            }
        }

        centre.togglePlayPauseCommand.isEnabled = true
        centre.togglePlayPauseCommand.addTarget { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self, self.currentTrack != nil else { return .noActionableNowPlayingItem }
                self.togglePlayPause()
                return .success
            }
        }

        centre.nextTrackCommand.isEnabled = true
        centre.nextTrackCommand.addTarget { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self, self.currentTrack != nil else { return .noActionableNowPlayingItem }
                self.next()
                return .success
            }
        }

        centre.previousTrackCommand.isEnabled = true
        centre.previousTrackCommand.addTarget { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self, self.currentTrack != nil else { return .noActionableNowPlayingItem }
                self.previous()
                return .success
            }
        }

        centre.changePlaybackPositionCommand.isEnabled = true
        centre.changePlaybackPositionCommand.addTarget { [weak self] event in
            MainActor.assumeIsolated {
                guard let self,
                      let event = event as? MPChangePlaybackPositionCommandEvent
                else { return .commandFailed }
                self.seek(to: event.positionTime)
                return .success
            }
        }

        centre.changeShuffleModeCommand.isEnabled = true
        centre.changeShuffleModeCommand.addTarget { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return .commandFailed }
                self.toggleShuffle()
                return .success
            }
        }

        centre.changeRepeatModeCommand.isEnabled = true
        centre.changeRepeatModeCommand.addTarget { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return .commandFailed }
                self.cycleRepeatMode()
                return .success
            }
        }

        // Seek commands only make sense for long-form audio; skip them so the
        // lock screen shows track skip buttons instead.
        centre.skipForwardCommand.isEnabled = false
        centre.skipBackwardCommand.isEnabled = false
    }

    // MARK: - Now Playing info

    private func updateNowPlayingInfo(for track: Track) {
        var info: [String: Any] = [
            MPMediaItemPropertyTitle: track.title,
            MPMediaItemPropertyArtist: track.artist,
            MPMediaItemPropertyAlbumTitle: track.album,
            MPMediaItemPropertyAlbumTrackNumber: track.number,
            MPMediaItemPropertyPlaybackDuration: duration > 0 ? duration : Double(track.durationS),
            MPNowPlayingInfoPropertyElapsedPlaybackTime: currentTime,
            MPNowPlayingInfoPropertyPlaybackRate: isPlaying ? 1.0 : 0.0,
            MPNowPlayingInfoPropertyMediaType: MPNowPlayingInfoMediaType.audio.rawValue,
            MPNowPlayingInfoPropertyIsLiveStream: false,
        ]
        if let currentIndex {
            info[MPNowPlayingInfoPropertyPlaybackQueueIndex] = currentIndex
            info[MPNowPlayingInfoPropertyPlaybackQueueCount] = queue.count
        }
        // Keep the previous artwork while the new one loads, so the lock screen
        // never flashes empty.
        if let existing = MPNowPlayingInfoCenter.default().nowPlayingInfo?[MPMediaItemPropertyArtwork],
           nowPlayingArtworkKey == track.albumID {
            info[MPMediaItemPropertyArtwork] = existing
        }
        MPNowPlayingInfoCenter.default().nowPlayingInfo = info
        loadNowPlayingArtwork(for: track)
    }

    private func updateNowPlayingPlaybackState() {
        guard var info = MPNowPlayingInfoCenter.default().nowPlayingInfo else {
            if let track = currentTrack { updateNowPlayingInfo(for: track) }
            return
        }
        info[MPNowPlayingInfoPropertyElapsedPlaybackTime] = currentTime
        info[MPNowPlayingInfoPropertyPlaybackRate] = isPlaying ? 1.0 : 0.0
        if duration > 0 { info[MPMediaItemPropertyPlaybackDuration] = duration }
        MPNowPlayingInfoCenter.default().nowPlayingInfo = info
        MPNowPlayingInfoCenter.default().playbackState = isPlaying ? .playing : .paused
    }

    private func updateNowPlayingQueueInfo() {
        guard var info = MPNowPlayingInfoCenter.default().nowPlayingInfo, let currentIndex else { return }
        info[MPNowPlayingInfoPropertyPlaybackQueueIndex] = currentIndex
        info[MPNowPlayingInfoPropertyPlaybackQueueCount] = queue.count
        MPNowPlayingInfoCenter.default().nowPlayingInfo = info
    }

    private func loadNowPlayingArtwork(for track: Track) {
        let api = self.api
        let albumID = track.albumID
        let seed = "\(track.artist) \(track.album)"
        Task { [weak self] in
            var image: PlatformImage?
            if let url = await api.artworkURL(albumID: albumID, size: .md),
               let (data, _) = try? await URLSession.shared.data(from: url) {
                image = PlatformImage(data: data)
            }
            // Generated cover, so the lock screen is never blank.
            let artwork = image ?? ArtworkFactory.placeholderImage(seed: seed, side: 600)
            guard let self, self.currentTrack?.id == track.id else { return }
            self.nowPlayingArtworkKey = albumID
            var info = MPNowPlayingInfoCenter.default().nowPlayingInfo ?? [:]
            // The handler must be `@Sendable`: MediaPlayer calls it on its own
            // queue, and an actor-inherited closure would trip the Swift 6
            // isolation check and trap.
            info[MPMediaItemPropertyArtwork] = MPMediaItemArtwork(
                boundsSize: artwork.size
            ) { @Sendable _ in artwork }
            MPNowPlayingInfoCenter.default().nowPlayingInfo = info
        }
    }

    // MARK: - Radio (docs/API.md §22)

    /// Plays a station the server has just started (§22.1).
    ///
    /// Started on the song playing, that song carries on and the station's
    /// songs replace what follows it. Started on another song, that song
    /// plays and the station's follow it. Started on an artist, the
    /// station's songs play from the first.
    func playRadio(_ page: RadioPage, from seed: Track? = nil) {
        if let seed, seed.id == currentTrack?.id {
            endRadio()
            queueSource = page.station.title
            replaceUpNext(with: page.tracks)
        } else if let seed {
            // Moving on to another song by choice, as a tap in a list is.
            play(
                [seed] + page.tracks, startingAt: 0, source: page.station.title, shuffled: false,
                leaving: .pickedAnother, pick: false
            )
        } else {
            guard !page.tracks.isEmpty else { return }
            play(page.tracks, source: page.station.title)
        }
        station = page.station
        scheduleRadioCheck()
    }

    /// Stop Radio in Up Next: ends the station and keeps what it queued.
    func stopRadio() {
        endRadio()
    }

    /// Ends the station, telling the server (§22.3) without waiting for it.
    private func endRadio() {
        guard let station else { return }
        self.station = nil
        radioAskingFor = nil
        radioAskAgain = false
        radioTimer?.cancel()
        radioTimer = nil
        let api = self.api
        Task.detached { await api.stopRadio(stationID: station.id) }
    }

    /// Asks the station for enough songs to be ten ahead again (§22.2).
    ///
    /// A 404 means the station is gone — the server restarted, or forgot it
    /// — so a new one starts on the song playing and its songs replace what
    /// follows. Any other failure is left for the next song to try again:
    /// the radio is never worth interrupting the music for.
    private func askRadioForMore() {
        guard let station else { return }
        guard radioAskingFor != station.id else {
            radioAskAgain = true
            return
        }
        radioAskingFor = station.id
        radioAskAgain = false
        let ahead = upNext.count
        let current = currentTrack?.id
        let api = self.api
        Task { [weak self] in
            var page: RadioPage?
            var restarted = false
            do {
                page = try await api.radioNext(stationID: station.id, ahead: ahead)
            } catch let error as APIError where error.isNotFound {
                if let current {
                    page = try? await api.startRadio(.track(current))
                    restarted = true
                }
            } catch {}
            guard let self, self.station?.id == station.id else { return }
            self.radioAskingFor = nil
            if let page {
                self.station = page.station
                if restarted {
                    self.replaceUpNext(with: page.tracks)
                } else {
                    self.appendToUpNext(page.tracks)
                }
            }
            if page != nil, self.radioAskAgain {
                // Songs started while it was asking: ask for them too.
                self.askRadioForMore()
            } else {
                self.radioAskAgain = false
                self.scheduleRadioCheck()
            }
        }
    }

    /// While the station is downloading songs, asks again in a minute: each
    /// joins the queue on the first ask after it has landed.
    private func scheduleRadioCheck() {
        radioTimer?.cancel()
        radioTimer = nil
        guard let station, station.isDownloading else { return }
        let interval = radioRecheckInterval
        radioTimer = Task { [weak self] in
            try? await Task.sleep(for: interval)
            guard !Task.isCancelled, let self, self.station?.id == station.id else { return }
            self.askRadioForMore()
        }
    }

    /// Everything after the song playing becomes `tracks`, in order.
    private func replaceUpNext(with tracks: [Track]) {
        guard let currentIndex else { return }
        queue = Array(queue[...currentIndex]) + tracks
        unshuffledQueue = queue
        isShuffled = false
        updateNowPlayingQueueInfo()
    }

    private func appendToUpNext(_ tracks: [Track]) {
        guard !tracks.isEmpty else { return }
        queue.append(contentsOf: tracks)
        // Turning shuffle off goes back to this copy, which must not lose them.
        if !unshuffledQueue.isEmpty { unshuffledQueue.append(contentsOf: tracks) }
        updateNowPlayingQueueInfo()
    }

    // MARK: - Skips and picks (docs/API.md §22.4)

    /// Moving on from the song playing. A skip when the listener chose to
    /// before half of it was heard; its play counted (§6) either way, if it
    /// played long enough. `next` is the song being moved to, when one was
    /// chosen: choosing the song already playing again is not leaving it.
    private func leave(_ leaving: ListeningRules.Leaving, for next: Track? = nil) {
        if let track = currentTrack, playStartedAt != nil, next?.id != track.id {
            let heard = max(playedMilliseconds / 1_000, currentTime)
            let length = duration > 0 ? duration : Double(track.durationS)
            if ListeningRules.isSkip(leaving, heard: heard, duration: length) {
                signal(.skip, track, msPlayed: Int(heard * 1_000))
            }
        }
        reportPlayIfNeeded()
    }

    /// Fire and forget: a skip or a pick never holds up playback.
    private func signal(_ kind: ListeningSignal.Kind, _ track: Track, msPlayed: Int? = nil) {
        let signal = ListeningSignal(trackID: track.id, kind: kind, msPlayed: msPlayed)
        let api = self.api
        Task.detached { await api.sendSignal(signal) }
    }

    // MARK: - History

    /// Reports the track we are leaving, per `POST /history` (fire and forget).
    private func reportPlayIfNeeded() {
        defer {
            playStartedAt = nil
            playedMilliseconds = 0
        }
        guard let track = currentTrack, let startedAt = playStartedAt else { return }
        let played = max(playedMilliseconds, currentTime * 1_000)
        // Below 10 seconds it is a skip, not a play.
        guard played >= 10_000 else { return }
        let api = self.api
        Task.detached {
            await api.recordPlay(trackID: track.id, playedAt: startedAt, msPlayed: Int(played))
        }
    }
}
