//
//  SearchViewModel.swift
//  myTunes
//
//  One search, two answers: what is already in the library, first, and then
//  what a provider could fetch ("Find something new"). The library half needs
//  nothing but the library, so Search exists on every server — on one with no
//  provider, or for a child's account, it is simply a library search.
//
//  The provider half is exactly what Search always was: `results`,
//  `hasSearched` and the source selection all describe it, and nothing about
//  it changed except that it now shares a query with the library.
//

import Foundation
import Observation

@MainActor
@Observable
final class SearchViewModel {
    var query: String = ""

    // MARK: In your library

    /// Songs in the library matching the query, as `GET /library/tracks?q=`
    /// returns them.
    private(set) var libraryTracks: [Track] = []
    /// The distinct albums those songs are on, in the order they first
    /// appear — the same grouping the web player makes.
    private(set) var libraryAlbums: [Album] = []
    private(set) var isSearchingLibrary = false
    private(set) var hasSearchedLibrary = false
    private(set) var libraryError: String?

    // MARK: Artists (docs/API.md §20.3)

    /// Whether a catalog is on, so whether to look for artists at all. Set by
    /// the app whenever it re-reads `GET /catalogs`.
    var searchesCatalogs = false {
        didSet {
            guard !searchesCatalogs else { return }
            catalogArtists = []
            hasSearchedCatalog = false
            catalogError = nil
        }
    }
    /// Artists from the catalogs, best match first.
    private(set) var catalogArtists: [CatalogArtist] = []
    private(set) var isSearchingCatalog = false
    private(set) var hasSearchedCatalog = false
    private(set) var catalogError: String?

    // MARK: Find something new

    private(set) var results: [SearchResult] = []
    private(set) var isSearching = false
    private(set) var errorMessage: String?
    /// Set when the backend reports `provider_unavailable`, which is not the
    /// same as the app being broken — the library still works.
    private(set) var providerUnavailable = false
    private(set) var hasSearched = false
    /// Refs currently being submitted, so the row can show a spinner.
    private(set) var submitting: Set<String> = []
    var lastRequestConfirmation: String?

    /// The sources that can be searched, as the server described them. The app
    /// renders `displayName` and passes `name` back; it knows nothing else
    /// about any of them.
    private(set) var sources: [ProviderInfo] = []
    /// Which source the user picked, by `name`. Nil means the first one, which
    /// is the server's own default.
    private(set) var selectedSourceName: String?

    private let api: any MyTunesAPI
    private var searchTask: Task<Void, Never>?

    init(api: any MyTunesAPI) {
        self.api = api
    }

    // MARK: - Sources

    /// A selector is offered only when there is a choice to make. With exactly
    /// one source there is no picker at all — just a search field.
    var showsSourceSelector: Bool { sources.count > 1 }

    var selectedSource: ProviderInfo? {
        if let selectedSourceName, let match = sources.first(where: { $0.name == selectedSourceName }) {
            return match
        }
        return sources.first
    }

    /// Whether there is a provider half at all. With no source that can
    /// search, Search is a library search and says nothing about providers.
    var searchesProviders: Bool { !sources.isEmpty }

    /// True when the chosen source is known to be down. The library is
    /// unaffected by this, and says so on screen.
    var isSourceUnavailable: Bool {
        guard let source = selectedSource else { return false }
        return !source.healthy
    }

    /// Whether this source accepts requests at all. A catalogue that cannot
    /// acquire anything is still worth searching — the results may already be
    /// in the library — but it must not be offered a Want button.
    var canRequest: Bool { selectedSource?.capabilities.request ?? false }

    /// Called whenever the app re-reads `GET /providers`.
    func updateSources(_ list: [ProviderInfo]) {
        sources = list

        // A source that has gone away cannot stay selected, and its results
        // are no longer answers to anything.
        if let selectedSourceName, !list.contains(where: { $0.name == selectedSourceName }) {
            self.selectedSourceName = nil
            results = []
            hasSearched = false
        }
        if list.isEmpty {
            results = []
            hasSearched = false
        }
    }

    func selectSource(_ source: ProviderInfo) {
        guard source.name != selectedSource?.name else { return }
        selectedSourceName = source.name
        results = []
        hasSearched = false
        errorMessage = nil
        providerUnavailable = false
        guard !isSourceUnavailable else { return }
        // Only the provider half: the library's answer does not depend on
        // which source is picked.
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.count >= 2 else { return }
        Task { await searchProvider(trimmed) }
    }

    /// How long typing has to stop before a search starts. A provider search
    /// can take seconds and is not free (yt-dlp, a Lidarr indexer), so a pause
    /// in the middle of a word must not start one; submitting searches at once.
    /// The web player and the Android app use the same delay.
    static let debounce: Duration = .milliseconds(800)

    /// Debounced: `.searchable` fires on every keystroke.
    func queryChanged() {
        searchTask?.cancel()
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.count >= 2 else {
            results = []
            hasSearched = false
            errorMessage = nil
            providerUnavailable = false
            libraryTracks = []
            libraryAlbums = []
            hasSearchedLibrary = false
            libraryError = nil
            catalogArtists = []
            hasSearchedCatalog = false
            catalogError = nil
            return
        }
        searchTask = Task { [weak self] in
            try? await Task.sleep(for: Self.debounce)
            guard !Task.isCancelled else { return }
            await self?.search()
        }
    }

    /// The keyboard's Search key: search now, and drop the pending debounced
    /// search so the same query is not sent twice.
    func submit() {
        searchTask?.cancel()
        searchTask = Task { [weak self] in await self?.search() }
    }

    /// Both halves at once. The library answers in milliseconds and a
    /// provider can take seconds, so neither waits for the other: the library
    /// section fills in first, and the provider's below it when it comes.
    func search() async {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        async let library: Void = searchLibrary(trimmed)
        async let artists: Void = searchCatalog(trimmed)
        async let provider: Void = searchProvider(trimmed)
        _ = await (library, artists, provider)
    }

    /// Artists from the catalogs, shown after the library (§20.9).
    func searchCatalog(_ trimmed: String) async {
        guard searchesCatalogs else { return }
        isSearchingCatalog = true
        catalogError = nil
        do {
            let found = try await api.catalogSearch(query: trimmed, limit: 12)
            guard !Task.isCancelled else { return }
            catalogArtists = found
            hasSearchedCatalog = true
        } catch is CancellationError {
        } catch let error as APIError where error.isNotFound {
            // Every catalog was turned off since we last asked: no row.
            guard !Task.isCancelled else { return }
            catalogArtists = []
            hasSearchedCatalog = true
        } catch {
            guard !Task.isCancelled else { return }
            catalogArtists = []
            catalogError = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            hasSearchedCatalog = true
        }
        isSearchingCatalog = false
    }

    func searchLibrary(_ trimmed: String) async {
        isSearchingLibrary = true
        libraryError = nil
        do {
            let page = try await api.tracks(albumID: nil, artistID: nil, query: trimmed, limit: 50, offset: 0)
            // A newer keystroke has taken over; its answer is the one to show.
            guard !Task.isCancelled else { return }
            libraryTracks = page.items
            libraryAlbums = Self.albums(in: page.items)
            hasSearchedLibrary = true
        } catch is CancellationError {
        } catch {
            guard !Task.isCancelled else { return }
            libraryError = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            hasSearchedLibrary = true
        }
        isSearchingLibrary = false
    }

    func searchProvider(_ trimmed: String) async {
        // No provider that can search: this is a library search, and there is
        // nobody to ask.
        guard searchesProviders else { return }
        // A source the server has told us is down is not worth asking.
        guard !isSourceUnavailable else { return }
        isSearching = true
        errorMessage = nil
        providerUnavailable = false
        do {
            // The source's own `name`, handed back unread. Always sent when we
            // have one: the server's default provider is not necessarily the
            // one that can search.
            let found = try await api.search(
                query: trimmed,
                scope: .all,
                limit: 25,
                source: selectedSource?.name
            )
            guard !Task.isCancelled else { return }
            results = found
            hasSearched = true
        } catch is CancellationError {
        } catch let error as APIError where error.isProviderUnavailable {
            providerUnavailable = true
            results = []
            hasSearched = true
        } catch {
            guard !Task.isCancelled else { return }
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            hasSearched = true
        }
        isSearching = false
    }

    /// The albums a list of songs is on, each once, in the order the songs
    /// first mention them. Built from the songs rather than fetched, so the
    /// albums shown are exactly the ones the songs below came from.
    ///
    /// The album is a stub — an id, a title, an artist — which is all a tile
    /// needs; the album page loads the rest, as it does for a search result
    /// already in the library.
    nonisolated static func albums(in tracks: [Track], limit: Int = 12) -> [Album] {
        var seen: Set<Int> = []
        var out: [Album] = []
        for track in tracks where !seen.contains(track.albumID) {
            seen.insert(track.albumID)
            out.append(Album(
                id: track.albumID, artistID: 0, artist: track.artist,
                title: track.album.isEmpty ? track.title : track.album,
                trackCount: 0, durationS: 0
            ))
            if out.count == limit { break }
        }
        return out
    }

    /// A song's heart changed from a search result: keep the row in step.
    func favoriteChanged(_ track: Track, to favorite: Bool) {
        guard let index = libraryTracks.firstIndex(where: { $0.id == track.id }) else { return }
        libraryTracks[index].favorite = favorite
    }

    /// `POST /requests`. Optimistically flips the row to "Wanted" and rolls
    /// back on failure. A 409 means somebody already asked, which is a success
    /// from the user's point of view, so the row stays flipped.
    func request(_ result: SearchResult, note: String? = nil) async {
        guard result.isRequestable, !submitting.contains(result.ref) else { return }
        submitting.insert(result.ref)
        defer { submitting.remove(result.ref) }

        do {
            let created = try await api.createRequest(ref: result.ref, note: note)
            apply(requestID: created.id, to: result.ref)
            lastRequestConfirmation = "Added \(result.title) to Wanted"
        } catch let error as APIError where error.code == .conflict {
            apply(requestID: result.requestID, to: result.ref)
            lastRequestConfirmation = "\(result.title) was already in Wanted"
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }

    private func apply(requestID: Int?, to ref: String) {
        guard let index = results.firstIndex(where: { $0.ref == ref }) else { return }
        results[index].requested = true
        results[index].requestID = requestID
    }

    func isSubmitting(_ result: SearchResult) -> Bool { submitting.contains(result.ref) }
}
