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
