//
//  WantedViewModel.swift
//  myTunes
//
//  The Wanted list. Its items are `MusicRequest`s and the endpoints are the
//  `/requests` ones: the server answers to both names (docs/API.md §4), and
//  the older one is the one every myTunes server has.
//

import Foundation
import Observation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "wanted")

@MainActor
@Observable
final class WantedViewModel {
    private(set) var requests: [MusicRequest] = []
    private(set) var isLoading = false
    private(set) var errorMessage: String?
    private(set) var hasLoadedOnce = false
    var statusFilter: RequestStatus?

    private let api: any MyTunesAPI
    private var pollTask: Task<Void, Never>?

    init(api: any MyTunesAPI) {
        self.api = api
    }

    var filtered: [MusicRequest] {
        guard let statusFilter else { return requests }
        return requests.filter { $0.status == statusFilter }
    }

    var openRequests: [MusicRequest] { requests.filter { $0.status.isOpen } }
    var settledRequests: [MusicRequest] { requests.filter { !$0.status.isOpen } }
    var hasOpenRequests: Bool { !openRequests.isEmpty }

    func load() async {
        if hasLoadedOnce { return }
        await reload()
    }

    func reload() async {
        isLoading = true
        errorMessage = nil
        do {
            requests = try await api.requests(status: nil, limit: 100, offset: 0).items
            hasLoadedOnce = true
        } catch is CancellationError {
        } catch {
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
        isLoading = false
    }

    /// Polls while the screen is on and something is still in flight. Stops as
    /// soon as every request has settled, so an idle app makes no traffic.
    func startPolling() {
        pollTask?.cancel()
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(5))
                guard !Task.isCancelled, let self else { return }
                guard self.hasOpenRequests else { continue }
                await self.refreshQuietly()
            }
        }
    }

    func stopPolling() {
        pollTask?.cancel()
        pollTask = nil
    }

    private func refreshQuietly() async {
        do {
            requests = try await api.requests(status: nil, limit: 100, offset: 0).items
        } catch {
            log.debug("Quiet refresh failed: \(error.localizedDescription)")
        }
    }

    func cancel(_ request: MusicRequest) async {
        guard request.status.isCancellable else { return }
        let previous = requests
        if let index = requests.firstIndex(where: { $0.id == request.id }) {
            requests[index].status = .cancelled
            requests[index].progress = nil
            requests[index].statusDetail = "Cancelling…"
        }
        do {
            try await api.cancelRequest(id: request.id)
            await refreshQuietly()
        } catch {
            requests = previous
            errorMessage = (error as? LocalizedError)?.errorDescription ?? error.localizedDescription
        }
    }
}
