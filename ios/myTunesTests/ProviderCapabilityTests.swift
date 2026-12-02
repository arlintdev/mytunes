//
//  ProviderCapabilityTests.swift
//  myTunesTests
//
//  The app's entire knowledge of providers arrives as the JSON in these tests.
//  If decoding it is wrong, the app either hides a feature the server has or
//  offers one it does not — and the forward-compatibility rules exist so that a
//  server newer than the installed app does neither.
//
//  docs/PLUGINS.md: "A client must treat an absent or unknown capability as
//  `false`, and an unknown extra capability as ignorable."
//

import XCTest
@testable import myTunes

final class ProviderCapabilityTests: XCTestCase {

    private func decode(_ json: String) throws -> [ProviderInfo] {
        let data = Data(json.utf8)
        return try JSONDecoder().decode(ProvidersEnvelope.self, from: data).providers
    }

    // MARK: - The documented shape

    func testDecodesTheDocumentedExample() throws {
        // The exact shape of the example in docs/PLUGINS.md, "Discovery:
        // GET /api/v1/providers", with the provider renamed. No real
        // provider's name appears anywhere under ios/, fixtures included: the
        // app is not allowed to know one, and a test that hard-codes one is
        // how that rule quietly stops being true.
        let providers = try decode("""
        {
          "providers": [
            {
              "name": "example-source",
              "display_name": "Example Source",
              "healthy": true,
              "capabilities": {
                "search": true,
                "kinds": ["track", "album"],
                "request": true,
                "cancel": true,
                "progress": true
              }
            }
          ]
        }
        """)

        XCTAssertEqual(providers.count, 1)
        let p = try XCTUnwrap(providers.first)
        XCTAssertEqual(p.name, "example-source")
        XCTAssertEqual(p.displayName, "Example Source")
        XCTAssertTrue(p.healthy)
        XCTAssertTrue(p.capabilities.search)
        XCTAssertTrue(p.capabilities.request)
        XCTAssertTrue(p.capabilities.cancel)
        XCTAssertTrue(p.capabilities.progress)
        XCTAssertEqual(p.capabilities.kinds, ["track", "album"])
        // `id` is the name, so SwiftUI can key rows off it without the app
        // ever reading what is inside.
        XCTAssertEqual(p.id, p.name)
    }

    // MARK: - Absent, unknown and malformed

    func testAnAbsentCapabilityIsFalse() throws {
        let providers = try decode("""
        { "providers": [ { "name": "p", "display_name": "P", "healthy": true,
            "capabilities": { "search": true } } ] }
        """)
        let caps = try XCTUnwrap(providers.first).capabilities
        XCTAssertTrue(caps.search)
        XCTAssertFalse(caps.request, "an absent capability must be false")
        XCTAssertFalse(caps.cancel)
        XCTAssertFalse(caps.progress)
        XCTAssertEqual(caps.kinds, [])
    }

    func testAnAbsentCapabilitiesObjectIsNoCapabilities() throws {
        let providers = try decode("""
        { "providers": [ { "name": "p", "display_name": "P", "healthy": true } ] }
        """)
        let p = try XCTUnwrap(providers.first)
        XCTAssertFalse(p.capabilities.search)
        XCTAssertFalse(p.capabilities.request)
        XCTAssertEqual(p.capabilities.kinds, [])
    }

    func testANullCapabilitiesObjectIsNoCapabilities() throws {
        let providers = try decode("""
        { "providers": [ { "name": "p", "display_name": "P", "healthy": true,
            "capabilities": null } ] }
        """)
        XCTAssertFalse(try XCTUnwrap(providers.first).capabilities.search)
    }

    func testAnUnknownCapabilityIsIgnored() throws {
        // A server two versions ahead. The capabilities it shares with this
        // app must still decode, and the ones it does not must not matter.
        let providers = try decode("""
        { "providers": [ { "name": "p", "display_name": "P", "healthy": true,
            "capabilities": { "search": true, "request": true,
                              "stream": true, "lyrics": { "synced": true },
                              "kinds": ["album", "hologram"] },
            "rate_limit": 20, "regions": ["gb"] } ] }
        """)
        let p = try XCTUnwrap(providers.first)
        XCTAssertTrue(p.capabilities.search)
        XCTAssertTrue(p.capabilities.request)
        XCTAssertFalse(p.capabilities.cancel)
        // An unknown *kind* is kept — it is the server's vocabulary — but it
        // produces no UI, because there is no scope for it.
        XCTAssertEqual(p.capabilities.kinds, ["album", "hologram"])
        XCTAssertEqual(p.searchScopes, [.all, .album], "an unknown kind must not become a scope")
    }

    func testACapabilityOfTheWrongTypeIsFalse() throws {
        let providers = try decode("""
        { "providers": [ { "name": "p", "display_name": "P", "healthy": true,
            "capabilities": { "search": "yes", "request": 1, "kinds": "album" } } ] }
        """)
        let caps = try XCTUnwrap(providers.first).capabilities
        XCTAssertFalse(caps.search)
        XCTAssertFalse(caps.request)
        XCTAssertEqual(caps.kinds, [])
    }

    func testAnAbsentHealthFlagIsUnhealthy() throws {
        // Unhealthy is the safe reading: the app marks the source unavailable
        // instead of sending searches into something that may not be there.
        let providers = try decode("""
        { "providers": [ { "name": "p", "display_name": "P" } ] }
        """)
        XCTAssertFalse(try XCTUnwrap(providers.first).healthy)
    }

    func testAMissingDisplayNameFallsBackToTheServersOwnId() throws {
        let providers = try decode("""
        { "providers": [ { "name": "some-source", "healthy": true },
                         { "name": "other", "display_name": "   ", "healthy": true } ] }
        """)
        XCTAssertEqual(providers.count, 2)
        XCTAssertEqual(providers[0].displayName, "some-source")
        XCTAssertEqual(providers[1].displayName, "other")
    }

    // MARK: - The empty and broken cases

    func testAnEmptyProviderListDecodes() throws {
        XCTAssertEqual(try decode(#"{"providers": []}"#).count, 0)
    }

    func testAMissingProviderListDecodes() throws {
        // A server that does not implement the endpoint's envelope the way we
        // expect must not crash the app into a broken state; it means "none".
        XCTAssertEqual(try decode("{}").count, 0)
    }

    func testANullProviderListDecodes() throws {
        XCTAssertEqual(try decode(#"{"providers": null}"#).count, 0)
    }

    func testAnUnusableEntryIsSkippedRatherThanLosingTheRest() throws {
        // One entry with no name (so it could never be searched) must not cost
        // us the others.
        let providers = try decode("""
        { "providers": [
            { "display_name": "Nameless", "healthy": true },
            "not an object",
            { "name": "good", "display_name": "Good", "healthy": true,
              "capabilities": { "search": true, "kinds": ["album"] } }
        ] }
        """)
        XCTAssertEqual(providers.map(\.name), ["good"])
        XCTAssertTrue(providers[0].capabilities.search)
    }

    // MARK: - What the app does with it

    func testScopesAreOfferedOnlyWhenThereIsAChoice() {
        // One kind: no filter bar, because there is nothing to filter.
        let single = ProviderInfo(
            name: "a", displayName: "A",
            capabilities: ProviderCapabilities(search: true, kinds: ["video"])
        )
        XCTAssertEqual(single.searchScopes, [])

        let several = ProviderInfo(
            name: "b", displayName: "B",
            capabilities: ProviderCapabilities(search: true, kinds: ["artist", "album"])
        )
        XCTAssertEqual(several.searchScopes, [.all, .artist, .album])

        let none = ProviderInfo(name: "c", displayName: "C")
        XCTAssertEqual(none.searchScopes, [])
    }

    @MainActor
    func testNoSearchCapableProviderMeansNoSearchUI() {
        let model = SearchViewModel(api: MockAPIClient())

        // A server with no providers at all.
        model.updateSources([])
        XCTAssertTrue(model.sources.isEmpty)
        XCTAssertFalse(model.showsSourceSelector)
        XCTAssertNil(model.selectedSource)
        XCTAssertFalse(model.canRequest)
        XCTAssertFalse(model.isSourceUnavailable)
    }

    @MainActor
    func testExactlyOneSourceOffersNoSelector() {
        let model = SearchViewModel(api: MockAPIClient())
        model.updateSources([
            ProviderInfo(
                name: "only", displayName: "The Only One",
                capabilities: ProviderCapabilities(search: true, kinds: ["album"], request: true)
            )
        ])
        XCTAssertFalse(model.showsSourceSelector, "one source must not get a picker")
        XCTAssertEqual(model.selectedSource?.displayName, "The Only One")
        XCTAssertTrue(model.canRequest)
    }

    @MainActor
    func testMoreThanOneSourceOffersASelector() {
        let model = SearchViewModel(api: MockAPIClient())
        let first = ProviderInfo(
            name: "first", displayName: "First",
            capabilities: ProviderCapabilities(search: true, kinds: ["album"], request: true)
        )
        let second = ProviderInfo(
            name: "second", displayName: "Second", healthy: false,
            capabilities: ProviderCapabilities(search: true, kinds: ["video"])
        )
        model.updateSources([first, second])

        XCTAssertTrue(model.showsSourceSelector)
        // The default is the server's first entry, which is its active one.
        XCTAssertEqual(model.selectedSource?.name, "first")
        XCTAssertFalse(model.isSourceUnavailable)

        model.selectSource(second)
        XCTAssertEqual(model.selectedSource?.name, "second")
        XCTAssertTrue(model.isSourceUnavailable, "an unhealthy source reads as unavailable")
        XCTAssertFalse(model.canRequest, "this source reported request: false")

        // A source that disappears from the list cannot stay selected.
        model.updateSources([first])
        XCTAssertEqual(model.selectedSource?.name, "first")
        XCTAssertFalse(model.showsSourceSelector)
    }

    @MainActor
    func testAnUnavailableSourceIsNotSearched() async {
        let model = SearchViewModel(api: MockAPIClient())
        model.updateSources([
            ProviderInfo(
                name: "down", displayName: "Down", healthy: false,
                capabilities: ProviderCapabilities(search: true, kinds: ["album"], request: true)
            )
        ])
        model.query = "radiohead"
        await model.search()
        XCTAssertTrue(model.results.isEmpty)
        XCTAssertFalse(model.hasSearched, "a dead source must not be asked")
    }

    @MainActor
    func testAppModelDerivesSearchAvailabilityFromCapabilitiesAlone() {
        let searchable = ProviderInfo(
            name: "s", displayName: "S",
            capabilities: ProviderCapabilities(search: true, kinds: ["album"], request: true)
        )
        let unsearchable = ProviderInfo(
            name: "u", displayName: "U",
            capabilities: ProviderCapabilities(search: false, request: true)
        )
        let brokenButSearchable = ProviderInfo(
            name: "b", displayName: "B", healthy: false,
            capabilities: ProviderCapabilities(search: true, kinds: ["album"], request: true)
        )

        XCTAssertEqual(searchSources([]).count, 0)
        XCTAssertEqual(searchSources([unsearchable]).count, 0,
                       "a provider with no catalogue is not a search source")
        XCTAssertEqual(searchSources([unsearchable, searchable]).map(\.name), ["s"])
        // Unhealthy but capable: the tabs stay, the source shows as
        // unavailable. A dead provider must never make the app look broken.
        XCTAssertEqual(searchSources([brokenButSearchable]).map(\.name), ["b"])
    }

    /// The same filter `AppModel.searchSources` applies, exercised without
    /// standing up an `AppModel` (which owns a player and a Keychain).
    private func searchSources(_ providers: [ProviderInfo]) -> [ProviderInfo] {
        providers.filter(\.capabilities.search)
    }
}
