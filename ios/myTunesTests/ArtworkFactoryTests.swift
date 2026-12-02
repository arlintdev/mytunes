//
//  ArtworkFactoryTests.swift
//  myTunesTests
//
//  The generated cover that goes to `MPNowPlayingInfoCenter` when the server
//  has no artwork.
//
//  It was drawn with `UIGraphicsImageRenderer` and a `UIFont`-attributed music
//  glyph, which is UIKit twice over and could not be compiled for the Mac. It
//  is now Core Graphics only — a gradient and a path — and these tests are
//  what that rewrite is checked against: the same seed must still give the
//  same cover (the library would otherwise shuffle its own artwork between
//  launches), two seeds must still differ, and it must survive the small sizes
//  as well as the 600-point one the player asks for.
//

import CoreGraphics
import XCTest
@testable import myTunes

final class ArtworkFactoryTests: XCTestCase {

    /// The drawn pixels, so two covers can be compared for real rather than
    /// through whatever `isEqual` means for an image object.
    private func pixels(_ image: PlatformImage) throws -> Data {
        let cgImage = try XCTUnwrap(image.cgImage)
        let provider = try XCTUnwrap(cgImage.dataProvider)
        return try XCTUnwrap(provider.data) as Data
    }

    func testIsTheSizeItWasAskedFor() {
        let image = ArtworkFactory.placeholderImage(seed: "Lemon Jelly Lost Horizons", side: 600)

        XCTAssertEqual(image.size.width, 600, accuracy: 0.5)
        XCTAssertEqual(image.size.height, 600, accuracy: 0.5)
        XCTAssertEqual(image.cgImage?.width, 600)
        XCTAssertEqual(image.cgImage?.height, 600)
    }

    func testTheSameSeedAlwaysDrawsTheSameCover() throws {
        let first = ArtworkFactory.placeholderImage(seed: "Boards of Canada Geogaddi", side: 128)
        let second = ArtworkFactory.placeholderImage(seed: "Boards of Canada Geogaddi", side: 128)

        XCTAssertEqual(try pixels(first), try pixels(second))
    }

    func testDifferentSeedsDrawDifferentCovers() throws {
        let one = ArtworkFactory.placeholderImage(seed: "Boards of Canada Geogaddi", side: 128)
        let other = ArtworkFactory.placeholderImage(seed: "Lemon Jelly Lost Horizons", side: 128)

        XCTAssertNotEqual(try pixels(one), try pixels(other))
    }

    func testTheCoverIsNotFlat() throws {
        // A gradient and a note, not a rectangle of one colour: if the drawing
        // silently did nothing, every pixel would be identical and the lock
        // screen would show a blank square.
        let data = try pixels(ArtworkFactory.placeholderImage(seed: "anything at all", side: 64))
        let bytes = Array(data)
        XCTAssertGreaterThan(bytes.count, 0)
        XCTAssertFalse(bytes.allSatisfy { $0 == bytes[0] }, "the cover is a single flat colour")
    }

    func testSurvivesSmallAndAwkwardSizes() {
        for side in [1.0, 2.0, 17.0, 63.5] as [CGFloat] {
            let image = ArtworkFactory.placeholderImage(seed: "edge case", side: side)
            XCTAssertEqual(
                image.cgImage?.width,
                max(1, Int(side.rounded())),
                "side \(side) came back the wrong size"
            )
        }
    }
}
