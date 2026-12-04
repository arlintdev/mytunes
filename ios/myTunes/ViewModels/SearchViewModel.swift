//
//  SearchViewModel.swift
//  myTunes
//

import Foundation
import Observation

@MainActor
@Observable
final class SearchViewModel {
    var query: String = ""
    var scope: SearchScope = .all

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

    /// The scope filter the chosen source supports. Empty means it deals in
    /// one kind of thing and a filter would be noise.
    var scopes: [SearchScope] { selectedSource?.searchScopes ?? [] }

    /// True when the chosen source is known to be down. The library is
    /// unaffected by this, and says so on screen.
    var isSourceUnavailable: Bool {
        guard let source = selectedSource else { return false }
        return !source.healthy
    }

    /// Whether this source accepts requests at all. A catalogue that cannot
    /// acquire anything is still worth searching — the results may already be
    /// in the library — but it must not be offered a Request button.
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
        // Nor can a scope the newly chosen source does not deal in.
        let available = scopes
        if !available.isEmpty, !available.contains(scope) {
            scope = .all
        } else if available.isEmpty, scope != .all {
            scope = .all
        }
    }

    func selectSource(_ source: ProviderInfo) {
        guard source.name != selectedSource?.name else { return }
        selectedSourceName = source.name
        results = []
        hasSearched = false
        errorMessage = nil
        providerUnavailable = false
        if !scopes.contains(scope) { scope = .all }
        guard !isSourceUnavailable else { return }
        Task { await search() }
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

    func search() async {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        // A source the server has told us is down is not worth asking.
        guard !isSourceUnavailable else { return }
        isSearching = true
        errorMessage = nil
        providerUnavailable = false
        do {
            // The source's own `name`, handed back unread. Always sent when we
            // have one: the server's default provider is not necessarily the
            // one that can search.
            results = try await api.search(
                query: trimmed,
                scope: scope,
                limit: 50,
                source: selectedSource?.name
            )
            hasSearched = true
        } catch is CancellationError {
        } catch let error as APIError where error.isProviderUnavailable {
            providerUnavailable = true
            results = []
            hasSearched = true
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
            hasSearched = true
        }
        isSearching = false
    }

    /// `POST /requests`. Optimistically flips the row to "Requested" and rolls
    /// back on failure. A 409 means somebody already asked, which is a success
    /// from the user's point of view, so the row stays flipped.
    func request(_ result: SearchResult, note: String? = nil) async {
        guard result.isRequestable, !submitting.contains(result.ref) else { return }
        submitting.insert(result.ref)
        defer { submitting.remove(result.ref) }

        do {
            let created = try await api.createRequest(ref: result.ref, note: note)
            apply(requestID: created.id, to: result.ref)
            lastRequestConfirmation = "Requested \(result.title)"
        } catch let error as APIError where error.code == .conflict {
            apply(requestID: result.requestID, to: result.ref)
            lastRequestConfirmation = "\(result.title) was already requested"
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
