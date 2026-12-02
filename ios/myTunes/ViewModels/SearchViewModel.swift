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

    private let api: any MyTunesAPI
    private var searchTask: Task<Void, Never>?

    init(api: any MyTunesAPI) {
        self.api = api
    }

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
            try? await Task.sleep(for: .milliseconds(350))
            guard !Task.isCancelled else { return }
            await self?.search()
        }
    }

    func search() async {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        isSearching = true
        errorMessage = nil
        providerUnavailable = false
        do {
            results = try await api.search(query: trimmed, scope: scope, limit: 50)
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
