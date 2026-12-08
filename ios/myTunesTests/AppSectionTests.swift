//
//  AppSectionTests.swift
//  myTunesTests
//
//  Which parts of the app exist.
//
//  This rule lived inside the tab bar, where it could only be checked by
//  running the app against a server configured the right way. It is now
//  `AppSection.available(for:)`, which the Mac sidebar is built from and which
//  the phone's tabs are to be pointed at next — so the thing docs/PLUGINS.md
//  actually requires of a client can be stated as a test:
//
//    "The client knows nothing about providers and discovers what it can do at
//     runtime. A server with no providers is a complete library client."
//
//  The point of each case below is that a section which does not exist is
//  *absent*, not disabled: there is no row to click, so there is no screen to
//  land on that would have nothing in it.
//

import XCTest
@testable import myTunes

final class AppSectionTests: XCTestCase {

    private func sections(canSearch: Bool, hasQueue: Bool) -> [AppSection] {
        AppSection.available(
            for: AppSection.Conditions(canSearch: canSearch, hasQueue: hasQueue)
        )
    }

    // MARK: - A server with no providers

    func testAServerThatCannotSearchHasALibrarySearchButNoWanted() {
        let available = sections(canSearch: false, hasQueue: false)

        // Search is a library search there — a child's account, or a server
        // with no providers, still wants to find a song it already has.
        XCTAssertEqual(available, [.home, .library, .search, .playlists])
        XCTAssertFalse(available.contains(.wanted))
    }

    func testHomeIsFirstAndAlwaysThere() {
        // Home is where the app opens (docs/API.md §19.8), so it has to exist
        // under every condition — including a server with no providers, where
        // it is made of the library alone.
        for canSearch in [true, false] {
            for hasQueue in [true, false] {
                XCTAssertEqual(
                    sections(canSearch: canSearch, hasQueue: hasQueue).first, .home,
                    "home not first with canSearch=\(canSearch) hasQueue=\(hasQueue)"
                )
            }
        }
    }

    func testTheLibrarySearchAndPlaylistsAreAlwaysThere() {
        // Every combination of conditions there is.
        for canSearch in [true, false] {
            for hasQueue in [true, false] {
                let available = sections(canSearch: canSearch, hasQueue: hasQueue)
                XCTAssertTrue(
                    available.contains(.library),
                    "library missing with canSearch=\(canSearch) hasQueue=\(hasQueue)"
                )
                XCTAssertTrue(
                    available.contains(.search),
                    "search missing with canSearch=\(canSearch) hasQueue=\(hasQueue)"
                )
                XCTAssertTrue(
                    available.contains(.playlists),
                    "playlists missing with canSearch=\(canSearch) hasQueue=\(hasQueue)"
                )
            }
        }
    }

    // MARK: - A server that can search

    func testWantedArrivesWithAProviderThatCanSearch() {
        let available = sections(canSearch: true, hasQueue: false)

        XCTAssertEqual(available, [.home, .library, .search, .wanted, .playlists])
    }

    func testWantedExistsExactlyWhenAProviderCanSearch() {
        // You want what a provider's search found. A Wanted screen on a
        // server that cannot search would list nothing and offer nothing.
        XCTAssertFalse(AppSection.wanted.exists(under: .init(canSearch: false, hasQueue: true)))
        XCTAssertTrue(AppSection.wanted.exists(under: .init(canSearch: true, hasQueue: true)))
    }

    func testTheWantedSectionSaysWanted() {
        // Renamed from Requests; the person never reads the old word.
        XCTAssertEqual(AppSection.wanted.title, "Wanted")
        XCTAssertFalse(AppSection.allCases.contains { $0.title == "Requests" })
    }

    // MARK: - The queue

    func testQueueExistsOnlyWhileThereIsAQueue() {
        XCTAssertFalse(sections(canSearch: true, hasQueue: false).contains(.queue))
        XCTAssertTrue(sections(canSearch: true, hasQueue: true).contains(.queue))
    }

    func testEverythingAtOnce() {
        XCTAssertEqual(
            sections(canSearch: true, hasQueue: true),
            [.home, .library, .search, .wanted, .playlists, .queue]
        )
    }

    // MARK: - Order and presentation

    func testOrderFollowsTheDeclarationOrder() {
        // The displayed order is `allCases`, so adding a section is one case
        // in one place rather than an edit to a phone list and a Mac list.
        let available = sections(canSearch: true, hasQueue: true)
        XCTAssertEqual(available, AppSection.allCases)
    }

    func testEverySectionHasATitleAndASymbol() {
        for section in AppSection.allCases {
            XCTAssertFalse(section.title.isEmpty, "\(section) has no title")
            XCTAssertFalse(section.systemImage.isEmpty, "\(section) has no symbol")
            XCTAssertEqual(section.id, section.rawValue)
        }
    }
}
