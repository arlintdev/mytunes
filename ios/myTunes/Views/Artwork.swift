//
//  Artwork.swift
//  myTunes
//
//  Album art, and what to draw when there isn't any. The contract says
//  `/albums/{id}/art` returns 404 when artwork is absent and the app should
//  draw a placeholder rather than retry — so the placeholder had better look
//  deliberate.
//

import CoreGraphics
import CryptoKit
import SwiftUI

// MARK: - Generated placeholder

/// The bitmap twin of `ArtworkPlaceholder`, for `MPNowPlayingInfoCenter` —
/// which wants a real image, not a view, so the lock screen (iOS) and the Now
/// Playing panel (macOS) are never blank.
///
/// Drawn straight into a `CGContext`, in Core Graphics only.
///
/// It used to be `UIGraphicsImageRenderer` plus a `UIFont`-attributed "♫",
/// which is a perfectly good way to draw it on a phone and no way at all to
/// draw it on a Mac. Nothing here is a compatibility shim: a gradient and a
/// path are what the drawing always was, and the glyph is now a path too, so
/// the mark no longer depends on a font that happens to carry U+266B.
enum ArtworkFactory {

    /// A `side`×`side` opaque cover for `seed`, one pixel per point.
    ///
    /// Deterministic: the same seed always gives the same cover, matching
    /// `Theme.placeholderGradient(for:)` so a track's generated art looks the
    /// same in the library as it does in Now Playing.
    static func placeholderImage(seed: String, side: CGFloat) -> PlatformImage {
        let hash = Array(SHA256.hash(data: Data(seed.utf8)))
        let hue = CGFloat(hash[0]) / 255
        let hue2 = (hue + 0.08 + CGFloat(hash[1]) / 255 * 0.12).truncatingRemainder(dividingBy: 1)
        let saturation = 0.42 + CGFloat(hash[2]) / 255 * 0.3

        let pixels = max(1, Int(side.rounded()))
        guard let space = CGColorSpace(name: CGColorSpace.sRGB),
              let context = CGContext(
                data: nil,
                width: pixels,
                height: pixels,
                bitsPerComponent: 8,
                bytesPerRow: 0,
                space: space,
                bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
              )
        else {
            return PlatformImage()
        }

        let edge = CGFloat(pixels)
        if let gradient = CGGradient(
            colorsSpace: space,
            colors: [
                rgb(hue: hue, saturation: saturation, brightness: 0.52),
                rgb(hue: hue2, saturation: saturation * 0.9, brightness: 0.26),
            ] as CFArray,
            locations: [0, 1]
        ) {
            // Top-left to bottom-right, as the SwiftUI gradient runs. Core
            // Graphics has the origin at the bottom, hence the flip.
            context.drawLinearGradient(
                gradient,
                start: CGPoint(x: 0, y: edge),
                end: CGPoint(x: edge, y: 0),
                options: []
            )
        }

        context.setFillColor(gray: 1, alpha: 0.28)
        context.addPath(notePath(in: edge))
        context.fillPath()

        guard let image = context.makeImage() else { return PlatformImage() }
        return PlatformImage.fromDrawn(image)
    }

    /// A quarter note, as a path, centred in a `side`-square box.
    ///
    /// Every measurement is a fraction of the side so it is the same mark at
    /// 600 points and at 60.
    private static func notePath(in side: CGFloat) -> CGPath {
        let path = CGMutablePath()
        let headCentre = CGPoint(x: side * 0.44, y: side * 0.355)
        let headRadius = CGSize(width: side * 0.105, height: side * 0.078)
        let stemWidth = side * 0.032
        let stemRight = headCentre.x + headRadius.width
        let stemTop = side * 0.70

        // The head, an ellipse tilted the way a note head is tilted.
        let tilt = CGAffineTransform(translationX: headCentre.x, y: headCentre.y)
            .rotated(by: .pi / 9)
        path.addEllipse(
            in: CGRect(
                x: -headRadius.width,
                y: -headRadius.height,
                width: headRadius.width * 2,
                height: headRadius.height * 2
            ),
            transform: tilt
        )

        // The stem, and the flag at the top of it.
        path.move(to: CGPoint(x: stemRight - stemWidth, y: headCentre.y))
        path.addLine(to: CGPoint(x: stemRight - stemWidth, y: stemTop - side * 0.02))
        path.addCurve(
            to: CGPoint(x: side * 0.63, y: side * 0.60),
            control1: CGPoint(x: side * 0.60, y: stemTop + side * 0.02),
            control2: CGPoint(x: side * 0.64, y: side * 0.66)
        )
        path.addCurve(
            to: CGPoint(x: stemRight, y: stemTop),
            control1: CGPoint(x: side * 0.60, y: side * 0.63),
            control2: CGPoint(x: stemRight, y: side * 0.65)
        )
        path.addLine(to: CGPoint(x: stemRight, y: headCentre.y))
        path.closeSubpath()
        return path
    }

    /// HSB to sRGB, so the generated cover is the same colour as the SwiftUI
    /// gradient built from the same three numbers.
    private static func rgb(hue: CGFloat, saturation: CGFloat, brightness: CGFloat) -> CGColor {
        let sector = (hue - hue.rounded(.down)) * 6
        let index = Int(sector)
        let fraction = sector - CGFloat(index)
        let p = brightness * (1 - saturation)
        let q = brightness * (1 - saturation * fraction)
        let t = brightness * (1 - saturation * (1 - fraction))
        let (r, g, b): (CGFloat, CGFloat, CGFloat)
        switch index % 6 {
        case 0: (r, g, b) = (brightness, t, p)
        case 1: (r, g, b) = (q, brightness, p)
        case 2: (r, g, b) = (p, brightness, t)
        case 3: (r, g, b) = (p, q, brightness)
        case 4: (r, g, b) = (t, p, brightness)
        default: (r, g, b) = (brightness, p, q)
        }
        return CGColor(red: r, green: g, blue: b, alpha: 1)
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
    /// One cover in a mix's collage: square, because the collage as a whole
    /// is what gets the rounded corners.
    case cell

    var radius: CGFloat {
        switch self {
        case .hero: 26
        case .detail: 22
        case .tile: 14
        case .row: 8
        case .thumbnail: 6
        case .micro: 4
        case .circle: 0
        case .cell: 0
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
