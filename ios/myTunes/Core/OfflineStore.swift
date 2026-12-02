//
//  OfflineStore.swift
//  myTunes
//
//  "Keep favourites available offline": one switch in Settings, after which
//  favouriting a track is the gesture that means *keep this with me*. Off by
//  default, and there is deliberately no second per-track download button —
//  the favourite already says what the user wants, and a parallel set of
//  "downloaded but not favourite" tracks would be a second library to keep in
//  sync for no gain.
//
//  Three pieces, in order of how little they know:
//
//    * `OfflineLibrary` — where the bytes live. Pure file-system bookkeeping,
//      no networking and no mutable state, so anything may ask it where a
//      track is. `PlayerEngine` does, on every track load.
//    * `OfflineDownloader` — a background `URLSession`. A plain data task dies
//      with the app's foreground; these files are megabytes, so "start one,
//      switch apps, come back" has to keep working.
//    * `OfflineManager` — the policy. What to fetch, what to delete, what
//      Settings shows, and the single retry that an expired stream token needs.
//

import Foundation
import Observation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "offline")

// MARK: - What this needs from the server

/// The slice of the API that keeping favourites offline uses: the favourite
/// list, a URL fit for a transfer rather than for playback, and a way to throw
/// away a token that turned out to have expired.
///
/// Narrow on purpose, and refined by `MyTunesAPI` so every existing client
/// already satisfies it. It is what lets the policy below be tested against a
/// stub of three methods instead of the whole contract.
protocol OfflineSource: AnyObject, Sendable {
    func favorites(limit: Int, offset: Int) async throws -> Page<Track>
    func downloadURL(for track: Track) async throws -> URL
    func invalidateStreamToken() async
}

// MARK: - The preference

enum OfflineSettings {
    private static let key = "dev.notdone.mytunes.keepFavoritesOffline"

    /// Off until the user asks for it: downloading a library nobody wanted is
    /// not a default worth having.
    static var isEnabled: Bool {
        get { UserDefaults.standard.bool(forKey: key) }
        set { UserDefaults.standard.set(newValue, forKey: key) }
    }
}

// MARK: - Where the bytes live

/// The offline folder, as a value. No state of its own, so it is free to copy
/// and safe to hold anywhere.
struct OfflineLibrary: Sendable {

    /// Application Support, **not** Caches.
    ///
    /// iOS purges the caches directory under storage pressure, so music kept
    /// there would silently vanish exactly when the phone is full — the moment
    /// the user is most glad to have it. The cost of the better directory is
    /// that it is backed up by default, which re-downloadable audio has no
    /// business doing, so the folder is marked excluded from backup instead.
    static let defaultFolderName = "OfflineAudio"

    /// Injectable only so the tests get a folder of their own rather than
    /// writing into the one a real install would use.
    let folderName: String

    init(folderName: String = OfflineLibrary.defaultFolderName) {
        self.folderName = folderName
    }

    /// Headroom to leave on the volume. A download that takes the last of the
    /// disk is worse than one that never starts.
    static let diskHeadroom: Int64 = 250 * 1024 * 1024

    private static let finalPrefix = "track-"
    private static let stagingPrefix = "incoming-"

    /// The contract (docs/API.md §5) says `Content-Type` comes from the file
    /// and names one of these; there is no transcoding in v1.
    private static let extensionsByMIMEType: [String: String] = [
        "audio/mpeg": "mp3",
        "audio/mp3": "mp3",
        "audio/mp4": "m4a",
        "audio/aac": "m4a",
        "audio/x-m4a": "m4a",
        "audio/m4a": "m4a",
        "audio/flac": "flac",
        "audio/x-flac": "flac",
        "audio/ogg": "ogg",
        "audio/opus": "opus",
        "audio/wav": "wav",
        "audio/x-wav": "wav",
        "audio/wave": "wav",
        "audio/aiff": "aiff",
        "audio/x-aiff": "aiff",
    ]

    private static let knownExtensions: Set<String> = [
        "mp3", "m4a", "aac", "flac", "wav", "aiff", "aif", "ogg", "opus", "alac",
    ]

    // MARK: Locating

    /// Creates the folder on first use and marks it excluded from backup.
    @discardableResult
    func directory() throws -> URL {
        let base = try FileManager.default.url(
            for: .applicationSupportDirectory, in: .userDomainMask,
            appropriateFor: nil, create: true
        )
        var directory = base.appending(path: folderName, directoryHint: .isDirectory)
        if !FileManager.default.fileExists(atPath: directory.path(percentEncoded: false)) {
            try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        }
        // Set every time rather than only at creation: it costs nothing, and a
        // folder restored from an older build would otherwise stay in backups.
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try? directory.setResourceValues(values)
        return directory
    }

    /// The folder only if it is already there. A read-only lookup that creates
    /// nothing, because the player asks on every track load and must not make
    /// a directory for a feature the user never turned on.
    func existingDirectory() -> URL? {
        guard let base = try? FileManager.default.url(
            for: .applicationSupportDirectory, in: .userDomainMask,
            appropriateFor: nil, create: false
        ) else { return nil }
        let directory = base.appending(path: folderName, directoryHint: .isDirectory)
        return FileManager.default.fileExists(atPath: directory.path(percentEncoded: false))
            ? directory
            : nil
    }

    /// The local file for `track`, or `nil` when there is not a usable one.
    ///
    /// The extension is whatever the server's `Content-Type` said, so the file
    /// is found by scanning for the `track-<id>.` prefix rather than by
    /// guessing it back. A zero-length file counts as absent: that is what a
    /// download interrupted at the worst possible moment would leave.
    func localURL(for track: Track) -> URL? {
        localURL(forTrackID: track.id)
    }

    func localURL(forTrackID trackID: Int) -> URL? {
        guard let directory = existingDirectory() else { return nil }
        let prefix = "\(Self.finalPrefix)\(trackID)."
        guard let names = try? FileManager.default.contentsOfDirectory(
            atPath: directory.path(percentEncoded: false)
        ) else { return nil }
        for name in names where name.hasPrefix(prefix) {
            let url = directory.appending(path: name)
            let size = (try? url.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0
            if size > 0 { return url }
        }
        return nil
    }

    // MARK: Writing

    /// Moves a finished download into place.
    ///
    /// Two moves on purpose. The bytes land under an `incoming-…` name first
    /// and are renamed to `track-…` only once they are all there, so a process
    /// killed mid-install leaves a file nothing will ever try to play rather
    /// than a truncated one that looks perfectly playable. (A background
    /// `URLSession` already keeps partial downloads in its own container, so
    /// this is belt and braces — but it is the braces that hold when the move
    /// itself is what gets interrupted.)
    @discardableResult
    func install(downloadedFile temporary: URL, trackID: Int, mimeType: String?, format: String?) throws -> URL {
        let directory = try self.directory()
        let staging = directory.appending(
            path: "\(Self.stagingPrefix)\(trackID)-\(UUID().uuidString).part"
        )
        let destination = directory.appending(
            path: "\(Self.finalPrefix)\(trackID).\(Self.fileExtension(mimeType: mimeType, format: format))"
        )
        try? FileManager.default.removeItem(at: staging)
        try FileManager.default.moveItem(at: temporary, to: staging)
        // Re-downloading a track we already have has to work, and the old copy
        // may be under a different extension.
        remove(trackID: trackID)
        try FileManager.default.moveItem(at: staging, to: destination)
        return destination
    }

    func remove(trackID: Int) {
        guard let directory = existingDirectory() else { return }
        let prefix = "\(Self.finalPrefix)\(trackID)."
        guard let names = try? FileManager.default.contentsOfDirectory(
            atPath: directory.path(percentEncoded: false)
        ) else { return }
        for name in names where name.hasPrefix(prefix) {
            try? FileManager.default.removeItem(at: directory.appending(path: name))
        }
    }

    /// Everything, folder included. Unfavouriting reclaims one track; this is
    /// for the switch going off and for signing out.
    func removeAll() {
        guard let directory = existingDirectory() else { return }
        try? FileManager.default.removeItem(at: directory)
    }

    /// Leftover `incoming-…` files from a process that died mid-install.
    func removeStagingFiles() {
        guard let directory = existingDirectory() else { return }
        guard let names = try? FileManager.default.contentsOfDirectory(
            atPath: directory.path(percentEncoded: false)
        ) else { return }
        for name in names where name.hasPrefix(Self.stagingPrefix) {
            try? FileManager.default.removeItem(at: directory.appending(path: name))
        }
    }

    // MARK: Accounting

    func storedTrackIDs() -> Set<Int> {
        guard let directory = existingDirectory(),
              let names = try? FileManager.default.contentsOfDirectory(
                  atPath: directory.path(percentEncoded: false)
              )
        else { return [] }
        var ids: Set<Int> = []
        for name in names where name.hasPrefix(Self.finalPrefix) {
            let body = name.dropFirst(Self.finalPrefix.count)
            guard let dot = body.firstIndex(of: "."), let id = Int(body[body.startIndex..<dot]) else { continue }
            ids.insert(id)
        }
        return ids
    }

    /// What Settings shows, so the space is visible rather than mysterious.
    func totalBytes() -> Int64 {
        guard let directory = existingDirectory(),
              let names = try? FileManager.default.contentsOfDirectory(
                  atPath: directory.path(percentEncoded: false)
              )
        else { return 0 }
        var total: Int64 = 0
        for name in names {
            let url = directory.appending(path: name)
            let size = (try? url.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0
            total += Int64(size)
        }
        return total
    }

    /// Whether `bytes` more would still leave the volume some room. An unknown
    /// size (the contract makes `size` optional) is treated as fine: refusing
    /// to download a track because the server did not say how big it was would
    /// be worse than trying.
    func hasRoom(forAdditional bytes: Int64) -> Bool {
        guard bytes > 0 else { return true }
        let probe = existingDirectory() ?? (try? FileManager.default.url(
            for: .applicationSupportDirectory, in: .userDomainMask,
            appropriateFor: nil, create: false
        ))
        guard let probe,
              let available = try? probe.resourceValues(
                  forKeys: [.volumeAvailableCapacityForImportantUsageKey]
              ).volumeAvailableCapacityForImportantUsage
        else { return true }
        return available > bytes + Self.diskHeadroom
    }

    // MARK: Naming

    /// The extension to store a file under.
    ///
    /// `AVURLAsset` leans on the extension to work out what a local file is,
    /// so this matters. The response's `Content-Type` is the best source,
    /// `Track.format` the next best. The last resort is `m4a` because this
    /// library is AAC — and if that guess is ever wrong, the player deletes the
    /// file it cannot open and streams the track instead, so a bad guess costs
    /// one re-download rather than a track that will not play.
    static func fileExtension(mimeType: String?, format: String?) -> String {
        if let mimeType {
            let bare = mimeType.lowercased()
                .split(separator: ";").first
                .map { $0.trimmingCharacters(in: .whitespaces) } ?? ""
            if let known = extensionsByMIMEType[bare] { return known }
        }
        if let format = format?.lowercased().trimmingCharacters(in: .whitespaces),
           knownExtensions.contains(format) {
            return format
        }
        return "m4a"
    }
}

// MARK: - Downloading

enum OfflineDownloadOutcome: Sendable, Equatable {
    case installed(bytes: Int64)
    /// The `?token=` in the media URL had expired by the time the server was
    /// asked for the bytes.
    case unauthorized
    case failed(String)
    case cancelled
}

enum OfflineDownloadEvent: Sendable {
    case progress(trackID: Int, fraction: Double)
    case finished(trackID: Int, outcome: OfflineDownloadOutcome)
}

/// What the manager needs from `URLSession`.
///
/// A protocol so the policy — enqueue once, retry a 401 exactly once, cancel,
/// delete — is testable without a network and without a background session,
/// which a unit test cannot have more than one of per process anyway.
protocol OfflineDownloading: AnyObject, Sendable {
    /// Called on the main actor; every event it delivers is hopped there too.
    func setEventHandler(_ handler: @escaping @Sendable (OfflineDownloadEvent) -> Void)
    func start(trackID: Int, from url: URL, format: String?)
    func cancel(trackID: Int)
    func cancelAll()
    /// Track ids this session is still working on. After a relaunch the
    /// session's own task list is the only record of what was in flight.
    func activeTrackIDs() -> Set<Int>
}

/// A background `URLSession`, because the alternative does not survive the
/// user switching apps mid-download.
///
/// `@unchecked Sendable` with a lock, rather than an actor: `URLSession` calls
/// its delegate on its own queue, synchronously, and the one thing that must
/// happen inside `didFinishDownloadingTo` — moving the file before the system
/// deletes it — cannot wait for an actor hop.
final class OfflineDownloader: NSObject, OfflineDownloading, URLSessionDownloadDelegate, @unchecked Sendable {

    static let sessionIdentifier = "dev.notdone.mytunes.offline"

    private let library: OfflineLibrary
    private let lock = NSLock()
    private var handler: (@Sendable (OfflineDownloadEvent) -> Void)?
    private var tasks: [Int: URLSessionDownloadTask] = [:]

    /// Written exactly once, at the end of `init`, and only read afterwards.
    ///
    /// It cannot be a `let`: a `URLSession`'s delegate is fixed when the
    /// session is created and cannot be set later, and `self` does not exist
    /// until `super.init()` has run. The session holds this object strongly
    /// until it is invalidated, which it never is — there is one downloader for
    /// the lifetime of the app, and a background session outliving the app is
    /// the whole point of using one.
    private var session: URLSession!

    init(library: OfflineLibrary = OfflineLibrary()) {
        self.library = library
        super.init()
        let configuration = URLSessionConfiguration.background(
            withIdentifier: Self.sessionIdentifier
        )
        // The user asked for these files, so they are not discretionary: iOS
        // should not sit on them waiting for a charger.
        configuration.isDiscretionary = false
        configuration.sessionSendsLaunchEvents = true
        configuration.allowsCellularAccess = true
        // No network is not a failure: a background session waits for one and
        // starts when it arrives, which is the behaviour we want anyway.
        configuration.waitsForConnectivity = true
        configuration.httpMaximumConnectionsPerHost = 2
        session = URLSession(configuration: configuration, delegate: self, delegateQueue: nil)
        adoptTasksFromPreviousLaunch()
    }

    func setEventHandler(_ handler: @escaping @Sendable (OfflineDownloadEvent) -> Void) {
        lock.withLock { self.handler = handler }
    }

    private func emit(_ event: OfflineDownloadEvent) {
        let handler = lock.withLock { self.handler }
        handler?(event)
    }

    // MARK: Enqueueing

    func start(trackID: Int, from url: URL, format: String?) {
        let task = session.downloadTask(with: URLRequest(url: url))
        // Survives the app being killed: after a relaunch reattaches to the
        // session, this is the only thing that says which track a task is for,
        // and which extension its bytes should be stored under.
        task.taskDescription = Self.describe(trackID: trackID, format: format)
        lock.withLock { tasks[trackID] = task }
        task.resume()
        log.notice("Queued track \(trackID, privacy: .public) for offline keeping")
    }

    func cancel(trackID: Int) {
        let task = lock.withLock { tasks.removeValue(forKey: trackID) }
        task?.cancel()
    }

    func cancelAll() {
        let all = lock.withLock {
            let snapshot = tasks
            tasks = [:]
            return snapshot
        }
        for task in all.values { task.cancel() }
    }

    func activeTrackIDs() -> Set<Int> {
        lock.withLock { Set(tasks.keys) }
    }

    /// Reattaches to whatever the session was still doing when the app was last
    /// killed, so a relaunch does not start a second download of the same
    /// track beside one that is already running.
    private func adoptTasksFromPreviousLaunch() {
        session.getTasksWithCompletionHandler { [weak self] _, _, downloads in
            guard let self else { return }
            var adopted: [Int: URLSessionDownloadTask] = [:]
            for task in downloads {
                guard let (trackID, _) = Self.parse(task.taskDescription) else { continue }
                adopted[trackID] = task
            }
            guard !adopted.isEmpty else { return }
            self.lock.withLock {
                for (trackID, task) in adopted where self.tasks[trackID] == nil {
                    self.tasks[trackID] = task
                }
            }
            log.notice("Adopted \(adopted.count, privacy: .public) download(s) from a previous launch")
        }
    }

    // MARK: Delegate

    func urlSession(
        _ session: URLSession,
        downloadTask: URLSessionDownloadTask,
        didFinishDownloadingTo location: URL
    ) {
        guard let (trackID, format) = Self.parse(downloadTask.taskDescription) else { return }
        let response = downloadTask.response as? HTTPURLResponse
        let status = response?.statusCode ?? 0

        // An error page is a successful download as far as URLSession is
        // concerned, so the status has to be read before the bytes are kept.
        guard status == 200 || status == 206 else {
            try? FileManager.default.removeItem(at: location)
            let outcome: OfflineDownloadOutcome = (status == 401 || status == 403)
                ? .unauthorized
                : .failed("The server answered \(status).")
            emit(.finished(trackID: trackID, outcome: outcome))
            return
        }

        // This has to happen here, synchronously: `location` is deleted the
        // moment this method returns.
        do {
            let installed = try library.install(
                downloadedFile: location, trackID: trackID,
                mimeType: response?.mimeType, format: format
            )
            let bytes = (try? installed.resourceValues(forKeys: [.fileSizeKey]).fileSize) ?? 0
            emit(.finished(trackID: trackID, outcome: .installed(bytes: Int64(bytes))))
        } catch {
            log.error("Could not store track \(trackID, privacy: .public): \(error.localizedDescription, privacy: .public)")
            emit(.finished(trackID: trackID, outcome: .failed(error.localizedDescription)))
        }
    }

    func urlSession(
        _ session: URLSession,
        downloadTask: URLSessionDownloadTask,
        didWriteData bytesWritten: Int64,
        totalBytesWritten: Int64,
        totalBytesExpectedToWrite: Int64
    ) {
        guard let (trackID, _) = Self.parse(downloadTask.taskDescription),
              totalBytesExpectedToWrite > 0
        else { return }
        let fraction = Double(totalBytesWritten) / Double(totalBytesExpectedToWrite)
        emit(.progress(trackID: trackID, fraction: min(max(fraction, 0), 1)))
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: (any Error)?) {
        guard let (trackID, _) = Self.parse(task.taskDescription) else { return }
        lock.withLock { tasks[trackID] = nil }
        guard let error = error as NSError? else { return }  // success was reported above
        if error.code == NSURLErrorCancelled {
            emit(.finished(trackID: trackID, outcome: .cancelled))
            return
        }
        emit(.finished(trackID: trackID, outcome: .failed(error.localizedDescription)))
    }

    func urlSessionDidFinishEvents(forBackgroundURLSession session: URLSession) {
        log.notice("Background session finished delivering events")
    }

    // MARK: Task description

    private static func describe(trackID: Int, format: String?) -> String {
        "\(trackID)|\(format ?? "")"
    }

    private static func parse(_ description: String?) -> (trackID: Int, format: String?)? {
        guard let description else { return nil }
        let parts = description.split(separator: "|", maxSplits: 1, omittingEmptySubsequences: false)
        guard let first = parts.first, let trackID = Int(first) else { return nil }
        let format = parts.count > 1 ? String(parts[1]) : ""
        return (trackID, format.isEmpty ? nil : format)
    }
}

// MARK: - The policy

@MainActor
@Observable
final class OfflineManager {

    enum State: Equatable, Sendable {
        /// Queued. A background session may be waiting for a network before it
        /// starts, which is not an error and is not worth a different word.
        case waiting
        case downloading(Double)
        case stored
        case failed(String)
    }

    // MARK: Observable state

    private(set) var isEnabled: Bool
    private(set) var states: [Int: State] = [:]
    private(set) var usedBytes: Int64 = 0
    private(set) var storedCount: Int = 0
    /// The last thing that went wrong, for Settings. Downloads are a background
    /// activity; failing them in silence is how a feature becomes mysterious.
    private(set) var lastError: String?

    var activeCount: Int {
        states.values.filter {
            switch $0 {
            case .waiting, .downloading: true
            case .stored, .failed: false
            }
        }.count
    }

    var isWorking: Bool { activeCount > 0 }

    var usedDescription: String {
        usedBytes.formatted(.byteCount(style: .file))
    }

    // MARK: Private state

    private var api: any OfflineSource
    private let library: OfflineLibrary
    private let downloader: any OfflineDownloading
    /// One retry per track per launch. A second 401 is a real refusal, not an
    /// expired token.
    private var retriedAfterUnauthorized: Set<Int> = []
    /// Tracks we have been asked to keep, by id. A retry has to build a second
    /// URL, and an id on its own cannot.
    private var known: [Int: Track] = [:]
    private var isSynchronising = false

    // MARK: Init

    init(
        api: any OfflineSource,
        library: OfflineLibrary = OfflineLibrary(),
        downloader: (any OfflineDownloading)? = nil
    ) {
        self.api = api
        self.library = library
        self.downloader = downloader ?? OfflineDownloader(library: library)
        isEnabled = OfflineSettings.isEnabled

        self.downloader.setEventHandler { [weak self] event in
            Task { @MainActor in self?.handle(event) }
        }
        // A previous run may have been killed between the two moves.
        library.removeStagingFiles()
        for trackID in library.storedTrackIDs() { states[trackID] = .stored }
        refreshUsage()
    }

    /// Swapped when the app signs in, signs out, or enters demo mode.
    func replaceAPI(_ api: any OfflineSource) {
        self.api = api
    }

    // MARK: - The switch

    func setEnabled(_ enabled: Bool) async {
        guard enabled != isEnabled else { return }
        isEnabled = enabled
        OfflineSettings.isEnabled = enabled
        lastError = nil

        if enabled {
            await synchronise()
        } else {
            // A download still running when the switch goes off is cancelled,
            // not left to finish into a folder nobody will ever read.
            downloader.cancelAll()
            library.removeAll()
            states = [:]
            known = [:]
            retriedAfterUnauthorized = []
            refreshUsage()
            log.notice("Offline favourites turned off; everything kept has been deleted")
        }
    }

    // MARK: - Favourites

    /// The one call the favourite buttons make. Favouriting means keep this;
    /// unfavouriting means the space can go back.
    func favoriteChanged(_ track: Track, isFavorite: Bool) {
        guard isEnabled else { return }
        if isFavorite {
            known[track.id] = track
            enqueue(track)
        } else {
            discard(trackID: track.id)
        }
    }

    /// A track that has been deleted from the library.
    ///
    /// Separate from `favoriteChanged` because it is not a change of mind
    /// about keeping something — the track no longer exists to keep. It runs
    /// whether or not the feature is switched on, because a copy kept while it
    /// was on is still occupying the phone's storage after it goes off, and a
    /// deleted track that keeps its megabytes is the one way this feature
    /// could leak space with nothing in the UI to reclaim it.
    func forgetDeletedTrack(trackID: Int) {
        discard(trackID: trackID)
    }

    private func discard(trackID: Int) {
        downloader.cancel(trackID: trackID)
        library.remove(trackID: trackID)
        states[trackID] = nil
        known[trackID] = nil
        retriedAfterUnauthorized.remove(trackID)
        refreshUsage()
    }

    /// Brings the folder in line with the server's favourites: fetch what is
    /// missing, delete what is no longer a favourite.
    ///
    /// Run when the switch goes on, at launch and when the app comes back to
    /// the foreground, so a favourite added on another device arrives too.
    func synchronise() async {
        guard isEnabled, !isSynchronising else { return }
        isSynchronising = true
        defer { isSynchronising = false }

        let favourites: [Track]
        do {
            favourites = try await allFavorites()
        } catch {
            // No network, or the server is down. The files already here are
            // still playable, which is the entire point of the feature, so
            // this is not an error worth showing — try again next time.
            log.notice("Could not read favourites to sync: \(error.localizedDescription, privacy: .public)")
            return
        }

        let wanted = Set(favourites.map(\.id))
        for trackID in library.storedTrackIDs() where !wanted.contains(trackID) {
            discard(trackID: trackID)
        }
        for track in favourites {
            known[track.id] = track
            enqueue(track)
        }
        refreshUsage()
    }

    /// Every favourite, paged. 25 tracks today, but `limit` is capped at 200 by
    /// the contract and a library does not get smaller.
    private func allFavorites() async throws -> [Track] {
        var collected: [Track] = []
        var offset = 0
        while collected.count < Self.favoriteCeiling {
            let page = try await api.favorites(limit: 200, offset: offset)
            collected.append(contentsOf: page.items)
            offset += page.items.count
            if page.items.isEmpty || collected.count >= page.total { break }
        }
        return collected
    }

    private static let favoriteCeiling = 5_000

    // MARK: - Enqueueing

    private func enqueue(_ track: Track) {
        guard isEnabled else { return }

        // Already here. Favouriting the same track twice, or syncing twice,
        // must not download it twice.
        if library.localURL(for: track) != nil {
            states[track.id] = .stored
            return
        }
        switch states[track.id] {
        case .waiting, .downloading:
            return
        case .stored, .failed, nil:
            break
        }
        if downloader.activeTrackIDs().contains(track.id) {
            // Adopted from a previous launch and still going.
            states[track.id] = .waiting
            return
        }

        let expected = Int64(track.size ?? 0)
        guard library.hasRoom(forAdditional: expected) else {
            states[track.id] = .failed("Not enough space")
            lastError = "There is not enough free space on this iPhone to keep every favourite offline."
            return
        }

        states[track.id] = .waiting
        let api = self.api
        Task { [weak self] in
            do {
                // A fresh-enough token. The `?token=` in a media URL lasts an
                // hour, and a multi-megabyte background download queued a
                // minute before that would 401 halfway through — so the
                // download path asks for one with real life left in it rather
                // than taking whatever the player last cached.
                let url = try await api.downloadURL(for: track)
                guard let self, self.isEnabled, self.states[track.id] == .waiting else { return }
                if url.isFileURL {
                    // Demo mode synthesises its audio locally, so there is
                    // nothing to download and keeping a copy is a copy. Worth
                    // supporting rather than special-casing demo mode out of
                    // the feature: it exercises exactly the same bookkeeping.
                    self.installLocalCopy(of: url, track: track)
                } else {
                    self.downloader.start(trackID: track.id, from: url, format: track.format)
                }
            } catch {
                guard let self else { return }
                let message = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
                self.states[track.id] = .failed(message)
                self.lastError = message
            }
        }
    }

    private func installLocalCopy(of url: URL, track: Track) {
        do {
            let temporary = FileManager.default.temporaryDirectory
                .appending(path: "offline-\(track.id)-\(UUID().uuidString)")
            try? FileManager.default.removeItem(at: temporary)
            try FileManager.default.copyItem(at: url, to: temporary)
            try library.install(
                downloadedFile: temporary, trackID: track.id,
                mimeType: nil, format: url.pathExtension
            )
            states[track.id] = .stored
            refreshUsage()
        } catch {
            states[track.id] = .failed(error.localizedDescription)
        }
    }

    // MARK: - Download events

    private func handle(_ event: OfflineDownloadEvent) {
        switch event {
        case .progress(let trackID, let fraction):
            guard states[trackID] != .stored else { return }
            states[trackID] = .downloading(fraction)

        case .finished(let trackID, .installed(let bytes)):
            states[trackID] = .stored
            retriedAfterUnauthorized.remove(trackID)
            refreshUsage()
            log.notice("Kept track \(trackID, privacy: .public) offline (\(bytes, privacy: .public) bytes)")

        case .finished(let trackID, .unauthorized):
            retryWithFreshToken(trackID: trackID)

        case .finished(let trackID, .cancelled):
            if states[trackID] != .stored { states[trackID] = nil }

        case .finished(let trackID, .failed(let message)):
            states[trackID] = .failed(message)
            lastError = message
            log.error("Offline copy of track \(trackID, privacy: .public) failed: \(message, privacy: .public)")
        }
    }

    /// The media token expires after an hour, and a download that was queued
    /// near that edge comes back 401 with the file half written. Drop the
    /// cached token, mint a new one and try exactly once more; a second 401 is
    /// a refusal rather than an expiry, and retrying it forever would be a
    /// loop.
    private func retryWithFreshToken(trackID: Int) {
        guard isEnabled, !retriedAfterUnauthorized.contains(trackID), let track = known[trackID] else {
            states[trackID] = .failed("The server refused the download.")
            lastError = "The server refused to send a track for offline keeping."
            return
        }
        retriedAfterUnauthorized.insert(trackID)
        log.notice("Track \(trackID, privacy: .public) 401'd mid-download; retrying with a fresh stream token")
        states[trackID] = .waiting
        let api = self.api
        Task { [weak self] in
            await api.invalidateStreamToken()
            do {
                let url = try await api.downloadURL(for: track)
                guard let self, self.isEnabled else { return }
                self.downloader.start(trackID: trackID, from: url, format: track.format)
            } catch {
                guard let self else { return }
                let message = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
                self.states[trackID] = .failed(message)
                self.lastError = message
            }
        }
    }

    // MARK: - Sign-out

    /// Track ids are the previous server's, and so are the bytes. Signing out
    /// takes both with it; the preference is the user's and stays.
    func purge() {
        downloader.cancelAll()
        library.removeAll()
        states = [:]
        known = [:]
        retriedAfterUnauthorized = []
        refreshUsage()
    }

    // MARK: - Accounting

    /// Off the main actor: it is a directory scan, and it is on the path of
    /// every favourite toggle.
    private func refreshUsage() {
        let library = self.library
        Task.detached(priority: .utility) {
            let bytes = library.totalBytes()
            let stored = library.storedTrackIDs().count
            await MainActor.run { [weak self] in
                self?.usedBytes = bytes
                self?.storedCount = stored
            }
        }
    }
}
