//
//  DemoArtwork.swift
//  myTunes
//
//  Cover art for demo mode, drawn rather than shipped.
//
//  Demo mode's library is invented — invented artists, invented albums — so
//  there is no real artwork it could show, and showing someone else's would be
//  worse than showing none. A grid of identical placeholders, on the other
//  hand, makes the app look broken in exactly the place people judge it first.
//  So each demo album gets a cover generated from its id: one of a handful of
//  abstract designs in its own palette, with the title set on it the way a
//  sleeve would. Same id, same cover, every launch.
//
//  Written to a PNG in the caches directory and handed out as a file URL, so
//  the real artwork path (AsyncImage, the colour sampling behind Now Playing)
//  runs unchanged.
//

import CoreGraphics
import CoreText
import Foundation
import ImageIO
import UniformTypeIdentifiers

actor DemoArtworkFactory {
    static let shared = DemoArtworkFactory()

    /// What a cover shows, beyond its design.
    struct Cover: Sendable, Hashable {
        let key: String
        let title: String
        let subtitle: String
    }

    private var cache: [String: URL] = [:]

    private lazy var directory: URL = {
        let dir = FileManager.default.temporaryDirectory.appending(path: "mytunes-demo-art-v2")
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }()

    func url(for cover: Cover) async -> URL? {
        if let cached = cache[cover.key], FileManager.default.fileExists(atPath: cached.path) {
            return cached
        }
        let safe = cover.key.map { $0.isLetter || $0.isNumber ? $0 : "-" }
        let destination = directory.appending(path: "\(String(safe)).png")
        if !FileManager.default.fileExists(atPath: destination.path) {
            let written = await Task.detached(priority: .userInitiated) {
                Self.render(cover, to: destination)
            }.value
            guard written else { return nil }
        }
        cache[cover.key] = destination
        return destination
    }

    // MARK: - Drawing

    private static let side = 900

    private static func render(_ cover: Cover, to url: URL) -> Bool {
        let space = CGColorSpaceCreateDeviceRGB()
        guard let ctx = CGContext(
            data: nil, width: side, height: side, bitsPerComponent: 8, bytesPerRow: 0,
            space: space, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
        ) else { return false }

        var rng = SplitMix(seed: stableHash(cover.key))
        let palette = palettes[Int(rng.next() % UInt64(palettes.count))]
        let s = CGFloat(side)

        switch Int(rng.next() % 6) {
        case 0: horizon(ctx, s, palette, &rng)
        case 1: rings(ctx, s, palette, &rng)
        case 2: stripes(ctx, s, palette, &rng)
        case 3: dots(ctx, s, palette, &rng)
        case 4: waves(ctx, s, palette, &rng)
        default: blocks(ctx, s, palette, &rng)
        }
        typeset(ctx, s, cover, palette)

        guard let image = ctx.makeImage(),
              let dest = CGImageDestinationCreateWithURL(url as CFURL, UTType.png.identifier as CFString, 1, nil)
        else { return false }
        CGImageDestinationAddImage(dest, image, nil)
        return CGImageDestinationFinalize(dest)
    }

    private struct Palette: Sendable {
        let top: CGColor
        let bottom: CGColor
        let a: CGColor
        let b: CGColor
        let ink: CGColor
    }

    private static func rgb(_ hex: UInt32, _ alpha: CGFloat = 1) -> CGColor {
        CGColor(
            red: CGFloat((hex >> 16) & 0xFF) / 255,
            green: CGFloat((hex >> 8) & 0xFF) / 255,
            blue: CGFloat(hex & 0xFF) / 255,
            alpha: alpha
        )
    }

    private static let palettes: [Palette] = [
        Palette(top: rgb(0x1B1A3A), bottom: rgb(0xF25F5C), a: rgb(0xFFE066), b: rgb(0x247BA0), ink: rgb(0xFFFFFF)),
        Palette(top: rgb(0x0B3954), bottom: rgb(0x087E8B), a: rgb(0xFF5A5F), b: rgb(0xBFD7EA), ink: rgb(0xFFFFFF)),
        Palette(top: rgb(0xF4E9D8), bottom: rgb(0xE8C9A0), a: rgb(0xD1495B), b: rgb(0x00798C), ink: rgb(0x1F1A17)),
        Palette(top: rgb(0x2D1E2F), bottom: rgb(0x5F0F40), a: rgb(0xFB8B24), b: rgb(0xE36414), ink: rgb(0xFFF3E0)),
        Palette(top: rgb(0x10451D), bottom: rgb(0x2D6A4F), a: rgb(0xB7E4C7), b: rgb(0xFFD166), ink: rgb(0xFFFFFF)),
        Palette(top: rgb(0x14213D), bottom: rgb(0x000000), a: rgb(0xFCA311), b: rgb(0xE5E5E5), ink: rgb(0xFFFFFF)),
        Palette(top: rgb(0xFFCAD4), bottom: rgb(0xF4ACB7), a: rgb(0x9D8189), b: rgb(0x3A0CA3), ink: rgb(0x22223B)),
        Palette(top: rgb(0x3D348B), bottom: rgb(0x7678ED), a: rgb(0xF7B801), b: rgb(0xF35B04), ink: rgb(0xFFFFFF)),
        Palette(top: rgb(0x001219), bottom: rgb(0x005F73), a: rgb(0x94D2BD), b: rgb(0xEE9B00), ink: rgb(0xE9D8A6)),
        Palette(top: rgb(0xEDE7E3), bottom: rgb(0xD6CCC2), a: rgb(0x16425B), b: rgb(0xD9DCD6), ink: rgb(0x16425B)),
    ]

    private static func gradient(_ ctx: CGContext, _ s: CGFloat, _ p: Palette) {
        let g = CGGradient(colorsSpace: CGColorSpaceCreateDeviceRGB(),
                           colors: [p.top, p.bottom] as CFArray, locations: [0, 1])!
        // CoreGraphics' origin is bottom-left: "top" is at y = s.
        ctx.drawLinearGradient(g, start: CGPoint(x: 0, y: s), end: CGPoint(x: 0, y: 0), options: [])
    }

    private static func horizon(_ ctx: CGContext, _ s: CGFloat, _ p: Palette, _ rng: inout SplitMix) {
        gradient(ctx, s, p)
        let r = s * (0.2 + rng.unit() * 0.12)
        let cx = s * (0.3 + rng.unit() * 0.4)
        ctx.setFillColor(p.a)
        ctx.fillEllipse(in: CGRect(x: cx - r, y: s * 0.42, width: r * 2, height: r * 2))
        // Bands cut through the lower half of the sun, thickening downwards.
        ctx.setFillColor(p.bottom)
        var y = s * 0.42
        var h: CGFloat = 6
        while y < s * 0.62 {
            ctx.fill(CGRect(x: 0, y: y, width: s, height: h))
            y += h + 22
            h *= 0.8
        }
        ctx.setFillColor(p.b.copy(alpha: 0.9)!)
        ctx.fill(CGRect(x: 0, y: 0, width: s, height: s * 0.42))
        ctx.setStrokeColor(p.a.copy(alpha: 0.35)!)
        ctx.setLineWidth(3)
        for i in 1...7 {
            let ly = s * 0.42 * (1 - pow(CGFloat(i) / 8, 1.6))
            ctx.move(to: CGPoint(x: 0, y: ly))
            ctx.addLine(to: CGPoint(x: s, y: ly))
        }
        ctx.strokePath()
    }

    private static func rings(_ ctx: CGContext, _ s: CGFloat, _ p: Palette, _ rng: inout SplitMix) {
        ctx.setFillColor(p.top)
        ctx.fill(CGRect(x: 0, y: 0, width: s, height: s))
        let center = CGPoint(x: s * (0.35 + rng.unit() * 0.3), y: s * (0.4 + rng.unit() * 0.3))
        let colors = [p.a, p.b, p.bottom, p.ink.copy(alpha: 0.85)!]
        var r = s * 0.95
        var i = 0
        while r > 10 {
            ctx.setFillColor(colors[i % colors.count])
            ctx.fillEllipse(in: CGRect(x: center.x - r, y: center.y - r, width: r * 2, height: r * 2))
            r -= s * (0.035 + rng.unit() * 0.05)
            i += 1
        }
    }

    private static func stripes(_ ctx: CGContext, _ s: CGFloat, _ p: Palette, _ rng: inout SplitMix) {
        gradient(ctx, s, p)
        ctx.saveGState()
        ctx.translateBy(x: s / 2, y: s / 2)
        ctx.rotate(by: (rng.unit() > 0.5 ? 1 : -1) * .pi / 6)
        let colors = [p.a, p.b, p.ink.copy(alpha: 0.15)!]
        var x = -s
        var i = 0
        while x < s {
            let w = s * (0.03 + rng.unit() * 0.09)
            if i % 2 == 0 {
                ctx.setFillColor(colors[(i / 2) % colors.count])
                ctx.fill(CGRect(x: x, y: -s, width: w, height: s * 2))
            }
            x += w
            i += 1
        }
        ctx.restoreGState()
    }

    private static func dots(_ ctx: CGContext, _ s: CGFloat, _ p: Palette, _ rng: inout SplitMix) {
        gradient(ctx, s, p)
        let n = 11
        let step = s / CGFloat(n)
        let phase = rng.unit() * .pi * 2
        let freq = 0.5 + rng.unit() * 0.8
        for row in 0..<n {
            for col in 0..<n {
                let v = (sin(CGFloat(col) * freq + phase) + cos(CGFloat(row) * freq * 0.8 + phase)) / 4 + 0.5
                let r = step * 0.42 * v
                ctx.setFillColor((row + col).isMultiple(of: 3) ? p.b : p.a)
                ctx.fillEllipse(in: CGRect(
                    x: (CGFloat(col) + 0.5) * step - r, y: (CGFloat(row) + 0.5) * step - r,
                    width: r * 2, height: r * 2
                ))
            }
        }
    }

    private static func waves(_ ctx: CGContext, _ s: CGFloat, _ p: Palette, _ rng: inout SplitMix) {
        gradient(ctx, s, p)
        let layers = 6
        let colors = [p.a, p.b, p.bottom, p.top]
        for i in 0..<layers {
            let base = s * (0.75 - CGFloat(i) * 0.12)
            let amp = s * (0.02 + rng.unit() * 0.05)
            let freq = 1.5 + rng.unit() * 2.5
            let shift = rng.unit() * .pi * 2
            ctx.beginPath()
            ctx.move(to: CGPoint(x: 0, y: 0))
            var x: CGFloat = 0
            while x <= s {
                ctx.addLine(to: CGPoint(x: x, y: base + amp * sin(x / s * .pi * 2 * freq + shift)))
                x += 6
            }
            ctx.addLine(to: CGPoint(x: s, y: 0))
            ctx.closePath()
            ctx.setFillColor(colors[i % colors.count].copy(alpha: 0.55 + CGFloat(i) * 0.07)!)
            ctx.fillPath()
        }
    }

    private static func blocks(_ ctx: CGContext, _ s: CGFloat, _ p: Palette, _ rng: inout SplitMix) {
        ctx.setFillColor(p.top)
        ctx.fill(CGRect(x: 0, y: 0, width: s, height: s))
        let cells = 3
        let c = s / CGFloat(cells)
        let colors = [p.a, p.b, p.bottom, p.ink.copy(alpha: 0.9)!]
        for row in 0..<cells {
            for col in 0..<cells {
                let rect = CGRect(x: CGFloat(col) * c, y: CGFloat(row) * c, width: c, height: c)
                let color = colors[Int(rng.next() % UInt64(colors.count))]
                ctx.setFillColor(color)
                switch rng.next() % 4 {
                case 0:
                    ctx.fill(rect)
                case 1:
                    ctx.fillEllipse(in: rect.insetBy(dx: c * 0.08, dy: c * 0.08))
                case 2:
                    // A quarter circle anchored in one corner.
                    let corner = CGPoint(x: rng.unit() > 0.5 ? rect.minX : rect.maxX,
                                         y: rng.unit() > 0.5 ? rect.minY : rect.maxY)
                    ctx.move(to: corner)
                    ctx.addArc(center: corner, radius: c, startAngle: 0, endAngle: .pi * 2, clockwise: false)
                    ctx.saveGState()
                    ctx.clip(to: rect)
                    ctx.fillPath()
                    ctx.restoreGState()
                default:
                    ctx.fill(CGRect(x: rect.minX, y: rect.midY - c * 0.12, width: c, height: c * 0.24))
                }
            }
        }
    }

    /// The artist small and spaced at the top, the title large at the bottom,
    /// on a soft scrim so it reads over any design.
    private static func typeset(_ ctx: CGContext, _ s: CGFloat, _ cover: Cover, _ p: Palette) {
        let margin = s * 0.07

        let scrim = CGGradient(colorsSpace: CGColorSpaceCreateDeviceRGB(),
                               colors: [rgb(0x000000, 0.6), rgb(0x000000, 0)] as CFArray,
                               locations: [0, 1])!
        let lightInk = p.ink.components.map { $0.prefix(3).reduce(0, +) > 1.5 } ?? true
        if lightInk {
            ctx.drawLinearGradient(scrim, start: .zero, end: CGPoint(x: 0, y: s * 0.38), options: [])
        }

        let titleFont = boldSystemFont(size: s * 0.085)
        let attributes: [CFString: Any] = [
            kCTFontAttributeName: titleFont,
            kCTForegroundColorAttributeName: p.ink,
        ]
        let title = CFAttributedStringCreate(nil, cover.title as CFString, attributes as CFDictionary)!
        let framesetter = CTFramesetterCreateWithAttributedString(title)
        let width = s - margin * 2
        let fit = CTFramesetterSuggestFrameSizeWithConstraints(
            framesetter, CFRange(location: 0, length: 0), nil,
            CGSize(width: width, height: s * 0.4), nil
        )
        let frame = CTFramesetterCreateFrame(
            framesetter, CFRange(location: 0, length: 0),
            CGPath(rect: CGRect(x: margin, y: margin, width: width, height: ceil(fit.height)), transform: nil),
            nil
        )
        CTFrameDraw(frame, ctx)

        let small = CTFontCreateUIFontForLanguage(.system, s * 0.034, nil)!
        let label = CFAttributedStringCreate(nil, cover.subtitle.uppercased() as CFString, [
            kCTFontAttributeName: small,
            kCTForegroundColorAttributeName: p.ink.copy(alpha: 0.85)!,
            kCTKernAttributeName: s * 0.006,
        ] as CFDictionary)!
        let line = CTLineCreateWithAttributedString(label)
        ctx.textPosition = CGPoint(x: margin, y: s - margin - s * 0.034)
        CTLineDraw(line, ctx)
    }

    private static func boldSystemFont(size: CGFloat) -> CTFont {
        let base = CTFontCreateUIFontForLanguage(.emphasizedSystem, size, nil)!
        return CTFontCreateCopyWithSymbolicTraits(base, size, nil, .traitBold, .traitBold) ?? base
    }

    // MARK: - Determinism

    /// FNV-1a. `String.hashValue` is randomised per launch, which would give
    /// every album a new cover each time the app opened.
    static func stableHash(_ string: String) -> UInt64 {
        var hash: UInt64 = 0xcbf2_9ce4_8422_2325
        for byte in string.utf8 {
            hash ^= UInt64(byte)
            hash = hash &* 0x0000_0100_0000_01B3
        }
        return hash
    }

    private struct SplitMix {
        var state: UInt64
        init(seed: UInt64) { state = seed }
        mutating func next() -> UInt64 {
            state &+= 0x9E37_79B9_7F4A_7C15
            var z = state
            z = (z ^ (z >> 30)) &* 0xBF58_476D_1CE4_E5B9
            z = (z ^ (z >> 27)) &* 0x94D0_49BB_1331_11EB
            return z ^ (z >> 31)
        }
        mutating func unit() -> CGFloat { CGFloat(next() % 10_000) / 10_000 }
    }
}
