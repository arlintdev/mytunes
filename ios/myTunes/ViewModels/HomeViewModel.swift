//
//  HomeViewModel.swift
//  myTunes
//
//  The Home tab (docs/API.md §19): one `GET /home`, and the few decisions the
//  app makes on top of it — the greeting, the tile grid, which rows show, and
//  adding a suggestion to Wanted in one tap.
//
//  The server does all the recommending. Everything here is presentation, and
//  the parts worth testing are static functions of their inputs.
//

import Foundation
import Observation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "home")

@MainActor
@Observable
final class HomeViewModel {

    private(set) var home: Home?
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    private(set) var hasLoadedOnce = false

    /// False once this server has answered `GET /home` with a 404: it is from
    /// before §19, so it has no mixes and no radio either. Read by the track
    /// menus and the artist page, which offer radio only where it can work.
    private(set) var serverHasMixes = true

    /// Suggestions on their way to Wanted, and ones that got there. Kept by
    /// `ref` across refreshes, so a card that is still in a cached suggestion
    /// list after the tap goes on saying Wanted rather than offering it again.
    private(set) var wanting: Set<String> = []
    private(set) var wantedRefs: Set<String> = []

    /// "Songs you might like" on their way to Wanted (§21). The same
    /// buttons a catalog page has, so only the tapped one spins.
    let songWants = CatalogWants()

    private let api: any MyTunesAPI
    private var loadedAt: Date?
    private var suggestionRetry: Task<Void, Never>?
    private var similarRetry: Task<Void, Never>?

    /// How long the server takes to finish looking, when it says `pending`.
    /// The contract asks for one retry after about five seconds; a test sets
    /// it to nothing.
    var pendingRetryDelay: Duration = .seconds(5)

    init(api: any MyTunesAPI) {
        self.api = api
    }

    // MARK: Loading

    func load() async {
        if hasLoadedOnce { return }
        await reload()
    }

    /// With a spinner the first time, and with the pull-to-refresh one after.
    func reload() async {
        isLoading = true
        errorMessage = nil
        await fetch()
        isLoading = false
    }

    /// Without any spinner: a change noticed elsewhere, or coming back to the
    /// tab. A failure here keeps what is on screen — Home a minute old is
    /// better than Home replaced by an error.
    func refresh() async {
        await fetch(quietly: true)
    }

    /// Re-reads Home when it has been a while. Playing something does not move
    /// any sync fingerprint (§17), but it is exactly what changes "Recently
    /// played" — so coming back to the tab is the moment to look again.
    func refreshIfStale(after interval: TimeInterval = 120) async {
        guard hasLoadedOnce, let loadedAt, Date().timeIntervalSince(loadedAt) > interval else { return }
        await refresh()
    }

    private func fetch(quietly: Bool = false, isSimilarRetry: Bool = false) async {
        do {
            let fresh = try await api.home()
            apply(fresh, isSimilarRetry: isSimilarRetry)
            serverHasMixes = true
        } catch is CancellationError {
            return
        } catch let error as APIError where error.isNotFound {
            // A server from before Home. The app still opens here, so give it
            // what such a server can say: what was added lately, and Liked
            // Songs. Everything else on the screen is simply absent.
            serverHasMixes = false
            apply(await fallbackHome())
        } catch {
            log.notice("Home did not load: \(error.localizedDescription, privacy: .public)")
            if !quietly || home == nil {
                errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            }
        }
    }

    private func apply(_ fresh: Home, isSimilarRetry: Bool = false) {
        home = fresh
        hasLoadedOnce = true
        loadedAt = Date()
        errorMessage = nil
        scheduleSuggestionRetryIfPending()
        // The retry itself must not schedule another: once, not a loop.
        if !isSimilarRetry { scheduleSimilarRetryIfPending() }
    }

    private func fallbackHome() async -> Home {
        async let added = try? api.albums(artistID: nil, sort: .added, limit: 12, offset: 0)
        async let favourites = try? api.favorites(limit: 1, offset: 0)
        let albums = await added?.items ?? []
        let liked = await favourites?.total ?? 0
        return Home(favoritesCount: liked, recentlyAdded: albums, suggestionsStatus: .unavailable)
    }

    /// `pending` means the server is still looking in the background. Ask
    /// once more, a few seconds on — once, so a provider that never finishes
    /// costs one request rather than a loop.
    private func scheduleSuggestionRetryIfPending() {
        suggestionRetry?.cancel()
        suggestionRetry = nil
        guard home?.suggestionsStatus == .pending else { return }
        let delay = pendingRetryDelay
        suggestionRetry = Task { [weak self] in
            try? await Task.sleep(for: delay)
            guard !Task.isCancelled, let self else { return }
            await self.retrySuggestions()
        }
    }

    private func retrySuggestions() async {
        guard let page = try? await api.suggestions(limit: 10, offset: 0) else { return }
        home?.suggestions = page.items
        home?.suggestionsStatus = page.status
    }

    /// Waits for the pending-suggestions retry, if one is scheduled. For tests.
    func settleSuggestionRetry() async {
        await suggestionRetry?.value
    }

    /// `similar_status` pending (§21.1): the catalog lookups are running.
    /// Its rows have no endpoint of their own, so Home is read once more,
    /// quietly, a few seconds on — once, as for suggestions.
    private func scheduleSimilarRetryIfPending() {
        similarRetry?.cancel()
        similarRetry = nil
        guard home?.similarStatus == .pending else { return }
        let delay = pendingRetryDelay
        similarRetry = Task { [weak self] in
            try? await Task.sleep(for: delay)
            guard !Task.isCancelled, let self else { return }
            await self.fetch(quietly: true, isSimilarRetry: true)
        }
    }

    /// Waits for the pending-similar retry, if one is scheduled. For tests.
    func settleSimilarRetry() async {
        await similarRetry?.value
    }

    // MARK: Wanting a song like what you play (§21)

    /// `POST /catalog/want` with the song as Home gave it. When the server
    /// took it, Home is re-read so the song shows its Wanted status.
    func want(song: CatalogTrack) async -> CatalogWantOutcome? {
        let outcome = await songWants.want(.track(song), api: api)
        if case .done = outcome { await refresh() }
        return outcome
    }

    // MARK: Wanting a suggestion

    enum WantState: Equatable { case idle, working, wanted }

    func state(of suggestion: Suggestion) -> WantState {
        if wanting.contains(suggestion.result.ref) { return .working }
        if wantedRefs.contains(suggestion.result.ref) || suggestion.result.requested { return .wanted }
        return .idle
    }

    /// `POST /wanted` with the suggestion's `ref` — or `/requests`, the same
    /// endpoint under its older name (see `APIClient.createRequest`).
    ///
    /// A 409 means it was already wanted, which from the person's side is the
    /// thing they asked for. Then Home is re-read: the server takes the album
    /// out of suggestions and puts it in the Wanted row. The pause before that
    /// is so the card is seen to say Wanted before it leaves.
    func want(_ suggestion: Suggestion, settle: Duration = .milliseconds(1200)) async {
        let ref = suggestion.result.ref
        guard state(of: suggestion) == .idle else { return }
        wanting.insert(ref)
        do {
            _ = try await api.createRequest(ref: ref, note: nil)
            wantedRefs.insert(ref)
        } catch let error as APIError where error.code == .conflict {
            wantedRefs.insert(ref)
        } catch {
            wanting.remove(ref)
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            return
        }
        wanting.remove(ref)
        try? await Task.sleep(for: settle)
        await refresh()
    }

    // MARK: Presentation

    /// Good morning, afternoon or evening — the client's job, since only it
    /// knows the person's time of day (§19.2).
    nonisolated static func greeting(at date: Date = .now, calendar: Calendar = .current) -> String {
        switch calendar.component(.hour, from: date) {
        case 5..<12: "Good morning"
        case 12..<18: "Good afternoon"
        default: "Good evening"
        }
    }

    /// One tile in the grid under the greeting.
    enum Tile: Identifiable, Hashable {
        case likedSongs(count: Int)
        case album(Album)

        var id: String {
            switch self {
            case .likedSongs: "liked"
            case .album(let album): "album-\(album.id)"
            }
        }
    }

    /// Liked Songs first when there are any, then what was played most
    /// recently. Capped at an even number so the two-column grid never ends
    /// on half a row.
    nonisolated static func tiles(for home: Home, limit: Int = 8) -> [Tile] {
        var tiles: [Tile] = []
        if home.favoritesCount > 0 { tiles.append(.likedSongs(count: home.favoritesCount)) }
        tiles += home.recentlyPlayed.map(Tile.album)
        let even = min(limit, tiles.count) - min(limit, tiles.count) % 2
        // A single tile is still worth showing; only a dangling odd one goes.
        return Array(tiles.prefix(max(even, min(tiles.count, 1))))
    }

    /// "You might like" shows when there is something in it and the server
    /// has not said there never will be.
    nonisolated static func showsSuggestions(_ home: Home) -> Bool {
        home.suggestionsStatus != .unavailable && !home.suggestions.isEmpty
    }

    /// "Artists like …" rows with something in them (§21.3). None when the
    /// server says there never will be.
    nonisolated static func similarRows(_ home: Home) -> [SimilarRow] {
        guard home.similarStatus != .unavailable else { return [] }
        return home.similar.filter { !$0.isEmpty }
    }

    /// "Songs you might like" shows when it has songs and is not unavailable.
    nonisolated static func showsSimilarSongs(_ home: Home) -> Bool {
        home.similarStatus != .unavailable && !home.similarSongs.isEmpty
    }

    /// Whether Home has anything at all to show, for the empty state.
    nonisolated static func isEmpty(_ home: Home) -> Bool {
        tiles(for: home).isEmpty && home.mixes.isEmpty && home.jumpBackIn.isEmpty
            && home.topArtists.isEmpty && home.fansAlsoLike == nil && home.rediscover.isEmpty
            && home.recentlyAdded.isEmpty && !showsSuggestions(home) && home.wanted.isEmpty
            && similarRows(home).isEmpty && !showsSimilarSongs(home)
    }
}
