//
//  CatalogViewModels.swift
//  myTunes
//
//  Catalog artist and album pages (docs/API.md §20.4, §20.5), and wanting
//  something from them (§20.7).
//

import Foundation
import Observation

/// What a catalog error says to a person. The server's own sentence where it
/// wrote one for people — a catalog that is down says which and why (§20) —
/// and the app's usual wording otherwise.
func catalogErrorMessage(_ error: any Error) -> String {
    if case let APIError.server(_, code, message) = error,
       !message.isEmpty, code != .unauthorized, code != .internalError {
        return message
    }
    return (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
}

/// How a want went: the server's message to show as it is, or why it failed.
enum CatalogWantOutcome: Equatable {
    case done(String)
    case failed(String)
}

/// The buttons a page is waiting on. A want can take half a minute, so only
/// the tapped button shows progress, and the rest of the page stays usable.
@MainActor
@Observable
final class CatalogWants {
    private(set) var inFlight: Set<String> = []

    func isWorking(_ request: CatalogWantRequest) -> Bool { inFlight.contains(request.key) }

    func want(_ request: CatalogWantRequest, api: any MyTunesAPI) async -> CatalogWantOutcome? {
        guard !inFlight.contains(request.key) else { return nil }
        inFlight.insert(request.key)
        defer { inFlight.remove(request.key) }
        do {
            return .done(try await api.catalogWant(request).message)
        } catch {
            return .failed(catalogErrorMessage(error))
        }
    }
}

@MainActor
@Observable
final class CatalogArtistViewModel {
    private(set) var page: CatalogArtistPage?
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    let wants = CatalogWants()

    let ref: String
    private let api: any MyTunesAPI

    init(api: any MyTunesAPI, ref: String) {
        self.api = api
        self.ref = ref
    }

    var groups: [CatalogShelf] {
        CatalogAlbumGroup.grouped(page?.albums ?? [])
    }

    /// Want buttons only when the server says wanting can work.
    var canWant: Bool { page?.canWant ?? false }

    func load() async {
        guard page == nil else { return }
        await reload()
    }

    /// Keeps the page on screen while it reloads, so a reload after a want
    /// changes only what changed.
    func reload() async {
        isLoading = true
        errorMessage = nil
        do {
            page = try await api.catalogArtist(ref: ref)
        } catch is CancellationError {
        } catch APIError.cancelled {
        } catch {
            errorMessage = catalogErrorMessage(error)
        }
        isLoading = false
    }

    func want(_ request: CatalogWantRequest) async -> CatalogWantOutcome? {
        let outcome = await wants.want(request, api: api)
        if case .done = outcome { await reload() }
        return outcome
    }
}

@MainActor
@Observable
final class CatalogAlbumViewModel {
    private(set) var page: CatalogAlbumPage?
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    let wants = CatalogWants()

    let ref: String
    private let api: any MyTunesAPI

    init(api: any MyTunesAPI, ref: String) {
        self.api = api
        self.ref = ref
    }

    var canWant: Bool { page?.canWant ?? false }

    func load() async {
        guard page == nil else { return }
        await reload()
    }

    func reload() async {
        isLoading = true
        errorMessage = nil
        do {
            page = try await api.catalogAlbum(ref: ref)
        } catch is CancellationError {
        } catch APIError.cancelled {
        } catch {
            errorMessage = catalogErrorMessage(error)
        }
        isLoading = false
    }

    func want(_ request: CatalogWantRequest) async -> CatalogWantOutcome? {
        let outcome = await wants.want(request, api: api)
        if case .done = outcome { await reload() }
        return outcome
    }
}

/// A mix of music like what you play (§21.2), from `GET /discover/mixes/{id}`.
///
/// Most of its songs are not in the library: those offer Want, and the ones
/// the library has play. Until the catalog lookups behind it have finished
/// the server says `pending` with no mix; the page says it is finding songs
/// and asks once more a few seconds on.
@MainActor
@Observable
final class SimilarMixViewModel {
    private(set) var detail: DiscoverMixDetail?
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    /// Whether "Play" is resolving the library's songs into playable ones.
    private(set) var isPreparingPlay = false
    let wants = CatalogWants()

    let id: String
    private let api: any MyTunesAPI
    private var retry: Task<Void, Never>?
    private var hasRetried = false

    /// How long to wait before asking again while `pending`. The contract
    /// asks for one retry after about five seconds; a test sets it to nothing.
    var pendingRetryDelay: Duration = .seconds(5)

    init(api: any MyTunesAPI, id: String) {
        self.api = api
        self.id = id
    }

    var tracks: [CatalogTrack] { detail?.tracks ?? [] }
    var canWant: Bool { detail?.canWant ?? false }
    /// Still being put together: "Finding songs…".
    var isFinding: Bool { detail?.isPending ?? false }
    /// Songs the library has, which Play plays.
    var libraryCount: Int { tracks.filter { $0.libraryTrackID != nil }.count }
    /// Whether "Want all" has anything left to ask for.
    var hasWantable: Bool { tracks.contains { $0.libraryTrackID == nil && $0.wanted == nil } }

    func load() async {
        guard detail == nil, errorMessage == nil else { return }
        await reload()
    }

    /// Keeps what is on screen while it reloads, so a reload after a want
    /// changes only what changed.
    func reload() async {
        isLoading = true
        errorMessage = nil
        do {
            let fresh = try await api.discoverMix(id: id)
            detail = fresh
            scheduleRetryIfPending()
        } catch is CancellationError {
        } catch APIError.cancelled {
        } catch {
            // A 404 says why in a sentence: a mix that came out too short, or
            // an artist this account can't see. Shown as the server wrote it.
            errorMessage = catalogErrorMessage(error)
        }
        isLoading = false
    }

    private func scheduleRetryIfPending() {
        guard detail?.isPending == true, !hasRetried else { return }
        hasRetried = true
        let delay = pendingRetryDelay
        retry?.cancel()
        retry = Task { [weak self] in
            try? await Task.sleep(for: delay)
            guard !Task.isCancelled, let self else { return }
            await self.reload()
        }
    }

    /// Waits for the pending retry, if one is scheduled. For tests.
    func settleRetry() async {
        await retry?.value
    }

    func want(_ request: CatalogWantRequest) async -> CatalogWantOutcome? {
        let outcome = await wants.want(request, api: api)
        if case .done = outcome { await reload() }
        return outcome
    }

    /// The library's songs in this mix, in its order, ready to play.
    func playableTracks() async -> [Track] {
        isPreparingPlay = true
        defer { isPreparingPlay = false }
        return await Self.libraryTracks(in: tracks, api: api)
    }

    /// Turns catalog songs the library has into library tracks, keeping their
    /// order. Each album they come from is read once; a song with no album
    /// is looked for by title. One that can't be found is left out.
    nonisolated static func libraryTracks(in songs: [CatalogTrack], api: any MyTunesAPI) async -> [Track] {
        let owned = songs.filter { $0.libraryTrackID != nil }
        guard !owned.isEmpty else { return [] }
        var byID: [Int: Track] = [:]
        let albumIDs = Set(owned.compactMap(\.libraryAlbumID))
        await withTaskGroup(of: [Track].self) { group in
            for albumID in albumIDs {
                group.addTask { (try? await api.album(id: albumID).tracks) ?? [] }
            }
            for await list in group {
                for track in list { byID[track.id] = track }
            }
        }
        for song in owned {
            guard let id = song.libraryTrackID, byID[id] == nil else { continue }
            let page = try? await api.tracks(albumID: nil, artistID: nil, query: song.title, limit: 50, offset: 0)
            if let track = page?.items.first(where: { $0.id == id }) { byID[id] = track }
        }
        var seen: Set<Int> = []
        return owned.compactMap { song in
            guard let id = song.libraryTrackID, seen.insert(id).inserted else { return nil }
            return byID[id]
        }
    }
}

/// Settings › Find New Music (§20.8).
@MainActor
@Observable
final class CatalogSettingsViewModel {
    private(set) var catalogs: [AdminCatalog] = []
    private(set) var isLoading = false
    private(set) var hasLoaded = false
    /// The catalog whose switch is being saved.
    private(set) var saving: String?
    private(set) var errorMessage: String?

    private let api: any CatalogAdminAPI

    init(api: any CatalogAdminAPI) {
        self.api = api
    }

    func load() async {
        isLoading = true
        errorMessage = nil
        do {
            catalogs = try await api.adminCatalogs()
        } catch {
            errorMessage = catalogErrorMessage(error)
        }
        hasLoaded = true
        isLoading = false
    }

    /// Sends the whole enabled list, then shows what the server answered.
    /// Returns whether anything changed, so the caller can re-read
    /// `GET /catalogs`.
    func set(_ catalog: AdminCatalog, on: Bool) async -> Bool {
        guard saving == nil, catalog.enabled != on else { return false }
        saving = catalog.name
        defer { saving = nil }
        errorMessage = nil
        let list = AdminCatalogList.enabledList(catalogs, setting: catalog.name, to: on)
        do {
            catalogs = try await api.setEnabledCatalogs(list)
            return true
        } catch {
            errorMessage = catalogErrorMessage(error)
            return false
        }
    }
}
