//
//  LibrarySearchTests.swift
//  myTunesTests
//
//  Search answers from the library first, then from a provider — and on a
//  server with no provider, from the library alone.
//

import Foundation
import Testing
@testable import myTunes

@MainActor
struct LibrarySearchTests {

    private let source = ProviderInfo(
        name: "demo", displayName: "Demo",
        capabilities: ProviderCapabilities(search: true, kinds: ["album"], request: true)
    )

    @Test("One search fills both sections: the library's songs and albums, and the provider's results")
    func both() async {
        let model = SearchViewModel(api: MockAPIClient(autoSignIn: true))
        model.updateSources([source])
        model.query = "Juniper"
        await model.search()

        #expect(model.hasSearchedLibrary)
        #expect(!model.libraryTracks.isEmpty)
        #expect(model.libraryTracks.allSatisfy { $0.artist == "Juniper Atlas" })
        #expect(model.libraryAlbums.map(\.title).sorted() == ["Low Tide Radio", "Postcards From the Coast"])
        #expect(model.hasSearched)
        #expect(!model.results.isEmpty)
    }

    @Test("With no provider that can search, Search is a library search and asks no provider")
    func libraryOnly() async {
        let model = SearchViewModel(api: MockAPIClient(autoSignIn: true))
        model.updateSources([])
        model.query = "Radio"
        await model.search()

        #expect(!model.searchesProviders)
        #expect(model.libraryTracks.contains { $0.title == "Low Tide Radio" })
        #expect(!model.hasSearched, "there is no provider to have searched")
        #expect(model.results.isEmpty)
    }

    @Test("Albums come from the matching songs, each once, in the order the songs name them")
    func albumGrouping() {
        func track(_ id: Int, album: Int, _ title: String) -> Track {
            Track(id: id, albumID: album, artist: "A", album: "Album \(album)", title: title,
                  number: id, durationS: 60)
        }
        let tracks = [track(1, album: 9, "x"), track(2, album: 3, "y"), track(3, album: 9, "z")]
        #expect(SearchViewModel.albums(in: tracks).map(\.id) == [9, 3])
        #expect(SearchViewModel.albums(in: tracks).first?.title == "Album 9")
        #expect(SearchViewModel.albums(in: tracks, limit: 1).count == 1)
    }

    @Test("Clearing the query clears both sections")
    func clearing() async {
        let model = SearchViewModel(api: MockAPIClient(autoSignIn: true))
        model.updateSources([source])
        model.query = "Juniper"
        await model.search()
        model.query = "J"
        model.queryChanged()
        #expect(model.libraryTracks.isEmpty)
        #expect(model.libraryAlbums.isEmpty)
        #expect(model.results.isEmpty)
        #expect(!model.hasSearchedLibrary)
    }
}
