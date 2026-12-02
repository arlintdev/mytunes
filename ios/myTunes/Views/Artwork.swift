//
//  Artwork.swift
//  myTunes
//
//  Album art, and what to draw when there isn't any. The contract says
//  `/albums/{id}/art` returns 404 when artwork is absent and the app should
//  draw a placeholder rather than retry — so the placeholder had better look
//  deliberate.
//

import CryptoKit
import SwiftUI
import UIKit

// MARK: - Generated placeholder

enum ArtworkFactory {
    /// A UIImage version of the SwiftUI placeholder, for MPNowPlayingInfoCenter.
    static func placeholderImage(seed: String, side: CGFloat) -> UIImage {
        let hash = Array(SHA256.hash(data: Data(seed.utf8)))
        let hue = CGFloat(hash[0]) / 255
        let hue2 = (hue + 0.08 + CGFloat(hash[1]) / 255 * 0.12).truncatingRemainder(dividingBy: 1)
        let saturation = 0.42 + CGFloat(hash[2]) / 255 * 0.3

        let format = UIGraphicsImageRendererFormat.default()
        format.opaque = true
        let renderer = UIGraphicsImageRenderer(
            size: CGSize(width: side, height: side), format: format
        )
        return renderer.image { context in
            let cg = context.cgContext
            let colors = [
                UIColor(hue: hue, saturation: saturation, brightness: 0.52, alpha: 1).cgColor,
                UIColor(hue: hue2, saturation: saturation * 0.9, brightness: 0.26, alpha: 1).cgColor,
            ]
            if let gradient = CGGradient(
                colorsSpace: CGColorSpaceCreateDeviceRGB(),
                colors: colors as CFArray,
                locations: [0, 1]
            ) {
                cg.drawLinearGradient(
                    gradient,
                    start: .zero,
                    end: CGPoint(x: side, y: side),
                    options: []
                )
            }
            let glyph = "\u{266B}"
            let attributes: [NSAttributedString.Key: Any] = [
                .font: UIFont.systemFont(ofSize: side * 0.34, weight: .semibold),
                .foregroundColor: UIColor.white.withAlphaComponent(0.28),
            ]
            let size = (glyph as NSString).size(withAttributes: attributes)
            (glyph as NSString).draw(
                at: CGPoint(x: (side - size.width) / 2, y: (side - size.height) / 2),
                withAttributes: attributes
            )
        }
    }
}

// MARK: - Shape

/// How artwork is cut out, chosen by where it appears rather than by number.
///
/// Two things this fixes. The corners are iOS's continuous curve — the
/// squircle — not the circular arc `RoundedRectangle` defaults to, which reads
/// subtly wrong beside system chrome that is all continuous. And the radius
/// scales with the art: roughly 8% of the side at every size, so a grid tile
/// gets a generous curve and a 24pt mini-player thumbnail gets a small one,
/// and the *curvature* looks like one decision instead of one radius applied
/// to everything.
///
/// Every piece of artwork in the app goes through here, placeholders included
/// — a generated placeholder that was a different shape from real art would
/// give away which rows have covers.
enum ArtworkShape: Hashable {
    /// The now-playing canvas, around 340pt.
    case hero
    /// An album or playlist header, around 280pt.
    case detail
    /// A library grid tile, around 170pt.
    case tile
    /// A list row, 44–52pt.
    case row
    /// Mini-player and other compact chrome, around 38pt.
    case thumbnail
    /// The inline mini-player chip, around 24pt — the smallest art drawn.
    case micro
    /// Artists, who are round everywhere in this app and in every other.
    case circle

    var radius: CGFloat {
        switch self {
        case .hero: 26
        case .detail: 22
        case .tile: 14
        case .row: 8
        case .thumbnail: 6
        case .micro: 4
        case .circle: 0
        }
    }

    /// The clip shape. Erased so one property can be a squircle or a circle.
    var clipShape: AnyShape {
        switch self {
        case .circle: AnyShape(Circle())
        default: AnyShape(RoundedRectangle(cornerRadius: radius, style: .continuous))
        }
    }
}

// MARK: - Placeholder view

struct ArtworkPlaceholder: View {
    let seed: String
    var glyph: String = "music.note"

    var body: some View {
        Theme.placeholderGradient(for: seed)
            .overlay {
                GeometryReader { proxy in
                    Image(systemName: glyph)
                        .font(.system(size: min(proxy.size.width, proxy.size.height) * 0.3))
                        .foregroundStyle(.white.opacity(0.3))
                        .frame(width: proxy.size.width, height: proxy.size.height)
                }
            }
    }
}

// MARK: - Artwork view

/// Resolves an artwork URL through the API (which appends the stream token),
/// then loads it. Falls back to the generated placeholder on any failure, with
/// no retry, exactly as the contract prescribes.
struct ArtworkView: View {
    enum Source: Equatable {
        case album(id: Int)
        case path(String?)
    }

    let source: Source
    let seed: String
    var size: ArtSize = .md
    /// Where this artwork appears, which is what decides its corners.
    var shape: ArtworkShape = .row
    var glyph: String = "music.note"

    @Environment(AppModel.self) private var app
    @State private var resolved: URL?
    @State private var failed = false

    var body: some View {
        // A square box that the artwork fills and is cropped to, rather than
        // the image deciding its own size.
        //
        // Without this, `scaledToFill` on an unconstrained image lays out at
        // the image's intrinsic size and `clipShape` clips to *that*. A
        // caller's `.frame(width: 44, height: 44)` is applied afterwards, so
        // it only changes the layout slot — the oversized content has already
        // been drawn and spills over whatever is beside it. Album art is
        // usually square so the bug stayed hidden; YouTube thumbnails are 4:3
        // and made every list row overlap its neighbour and its own text.
        //
        // Colour.clear takes the proposed size, the overlay fills it, and the
        // clip happens at the right size. The aspect ratio keeps it square
        // even where a caller gives only a width.
        Color.clear
            .aspectRatio(1, contentMode: .fit)
            .overlay { content }
            .clipShape(shape.clipShape)
            .accessibilityHidden(true)
            .task(id: source) { await resolve() }
    }

    @ViewBuilder
    private var content: some View {
        Group {
            if let resolved, !failed {
                AsyncImage(url: resolved, transaction: Transaction(animation: .easeOut(duration: 0.2))) { phase in
                    switch phase {
                    case .success(let image):
                        image.resizable().scaledToFill()
                    case .failure:
                        ArtworkPlaceholder(seed: seed, glyph: glyph)
                    case .empty:
                        ZStack {
                            Theme.surfaceRaised
                            ProgressView().controlSize(.small).tint(Theme.tertiaryText)
                        }
                    @unknown default:
                        ArtworkPlaceholder(seed: seed, glyph: glyph)
                    }
                }
            } else {
                ArtworkPlaceholder(seed: seed, glyph: glyph)
            }
        }
    }

    private func resolve() async {
        switch source {
        case .album(let id):
            resolved = await app.api.artworkURL(albumID: id, size: size)
        case .path(let path):
            resolved = await app.api.artworkURL(path: path, size: size)
        }
        failed = false
    }
}

// MARK: - Equatable conformance for .task(id:)

extension ArtworkView.Source: Hashable {}
