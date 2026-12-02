// Generates Assets.xcassets/AppIcon.appiconset/AppIcon-1024.png.
// Run:  swift ios/scripts/make-appicon.swift <output-path> [side]
//
// The mark is a record: a near-black disc on a plum-to-coral gradient, three
// grooves, a coral label, and a straight channel cut through the grooves where
// a needle would travel.
//
// It replaced a music note, which said "audio" and nothing else. A record says
// *collection*, which is what this app is for — the library you already own,
// on your own server. The channel is what keeps three concentric circles from
// reading as a target or a wifi glyph, and it is the detail that makes the
// icon this app's rather than any music app's.
//
// Everything is a fraction of the side, so the 1024 master downscales cleanly.
// The rules it is drawn to, having been looked at at 1024, 180, 120, 58 and 40:
//
//   - Three shapes carry it when it is small: the disc, the label, the
//     channel. Nothing thinner than ~2% of the side is load-bearing, and the
//     grooves are allowed to soften into texture as it shrinks.
//   - The silhouette is high contrast — near-black on saturated colour — so it
//     survives being 58px on a home screen.
//   - Full bleed, opaque, square corners, no text. iOS does the masking.
import AppKit
import Foundation

let side: CGFloat = CommandLine.arguments.count > 2
    ? CGFloat(Double(CommandLine.arguments[2]) ?? 1024)
    : 1024
let output = CommandLine.arguments.count > 1
    ? CommandLine.arguments[1]
    : "AppIcon-1024.png"

let srgb = CGColorSpace(name: CGColorSpace.sRGB)!

guard let context = CGContext(
    data: nil,
    width: Int(side),
    height: Int(side),
    bitsPerComponent: 8,
    bytesPerRow: 0,
    space: srgb,
    bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
) else { fatalError("no context") }

func rgb(_ r: Double, _ g: Double, _ b: Double, _ a: Double = 1) -> CGColor {
    CGColor(red: r, green: g, blue: b, alpha: a)
}

func gradient(_ colors: [CGColor], _ locations: [CGFloat]) -> CGGradient {
    CGGradient(colorsSpace: srgb, colors: colors as CFArray, locations: locations)!
}

func circle(_ centre: CGPoint, _ radius: CGFloat) -> CGRect {
    CGRect(x: centre.x - radius, y: centre.y - radius, width: radius * 2, height: radius * 2)
}

// MARK: - Background
//
// The app's own plum-and-coral family, pushed harder than the UI uses it: a
// deep plum corner for the disc to sit against, a hot coral one for it to
// glow out of. Kept as one clean diagonal with no washed-out middle, because
// a muddy midpoint is what makes a gradient icon look cheap.

context.drawLinearGradient(
    gradient(
        [
            rgb(0.13, 0.04, 0.18),
            rgb(0.47, 0.07, 0.30),
            rgb(1.00, 0.35, 0.30),
        ],
        [0, 0.5, 1]
    ),
    start: CGPoint(x: side * 0.02, y: side),
    end: CGPoint(x: side * 0.98, y: 0),
    options: [.drawsBeforeStartLocation, .drawsAfterEndLocation]
)

// MARK: - The record
//
// Placed a shade up and left of centre so the coral corner stays visible and
// the composition is not a bullseye.

let centre = CGPoint(x: side * 0.485, y: side * 0.515)
let discRadius = side * 0.375

context.saveGState()
context.setShadow(
    offset: CGSize(width: side * 0.004, height: -side * 0.022),
    blur: side * 0.09,
    color: rgb(0.06, 0.01, 0.04, 0.6)
)
context.setFillColor(rgb(0.06, 0.035, 0.06))
context.fillEllipse(in: circle(centre, discRadius))
context.restoreGState()

// Vinyl is never flat black: it takes the colour of what is above it.
context.saveGState()
context.addEllipse(in: circle(centre, discRadius))
context.clip()
context.drawLinearGradient(
    gradient([rgb(0.20, 0.12, 0.19), rgb(0.07, 0.04, 0.07)], [0, 1]),
    start: CGPoint(x: side * 0.18, y: side * 0.86),
    end: CGPoint(x: side * 0.82, y: side * 0.16),
    options: [.drawsBeforeStartLocation, .drawsAfterEndLocation]
)

// Grooves, with the needle's channel cut clean through them. The channel is
// an even-odd hole in the clip, so the groove ends are square against it
// rather than fading out — crisp at every size.
let channel = CGMutablePath()
channel.addRect(
    CGRect(x: 0, y: -side * 0.022, width: discRadius * 1.3, height: side * 0.044),
    transform: CGAffineTransform(translationX: centre.x, y: centre.y)
        .rotated(by: -34.0 * .pi / 180)
)
let grooveRegion = CGMutablePath()
grooveRegion.addEllipse(in: circle(centre, discRadius))
grooveRegion.addPath(channel)
context.saveGState()
context.addPath(grooveRegion)
context.clip(using: .evenOdd)
context.setStrokeColor(rgb(1, 0.95, 0.93, 0.86))
context.setLineWidth(side * 0.021)
for radius in [discRadius * 0.90, discRadius * 0.715, discRadius * 0.53] {
    context.strokeEllipse(in: circle(centre, radius))
}
context.restoreGState()

context.restoreGState()

// A warm lit rim, so the disc separates from the coral corner at any size.
context.setStrokeColor(rgb(1, 0.86, 0.82, 0.20))
context.setLineWidth(side * 0.006)
context.strokeEllipse(in: circle(centre, discRadius - side * 0.003))

// MARK: - The label
//
// The one saturated thing inside the disc, and the shape that still reads
// when the icon is 40pt.

let labelRadius = side * 0.125
context.saveGState()
context.addEllipse(in: circle(centre, labelRadius))
context.clip()
context.drawLinearGradient(
    gradient(
        [
            rgb(1.00, 0.55, 0.33),
            rgb(0.97, 0.26, 0.33),
            rgb(0.76, 0.10, 0.33),
        ],
        [0, 0.55, 1]
    ),
    start: CGPoint(x: centre.x - labelRadius, y: centre.y + labelRadius),
    end: CGPoint(x: centre.x + labelRadius, y: centre.y - labelRadius),
    options: [.drawsBeforeStartLocation, .drawsAfterEndLocation]
)
context.restoreGState()

// The spindle hole.
context.setFillColor(rgb(0.06, 0.035, 0.06))
context.fillEllipse(in: circle(centre, side * 0.020))

// MARK: - Write it out

guard let image = context.makeImage() else { fatalError("no image") }
let rep = NSBitmapImageRep(cgImage: image)
rep.size = NSSize(width: side, height: side)
guard let data = rep.representation(using: .png, properties: [:]) else { fatalError("no png") }
try data.write(to: URL(fileURLWithPath: output))
print("wrote \(output) at \(Int(side))px")
