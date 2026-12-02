// Generates Assets.xcassets/AppIcon.appiconset/AppIcon-1024.png.
// Run:  swift ios/scripts/make-appicon.swift <output-path>
import AppKit
import Foundation

let side: CGFloat = 1024
let output = CommandLine.arguments.count > 1
    ? CommandLine.arguments[1]
    : "AppIcon-1024.png"

guard let context = CGContext(
    data: nil,
    width: Int(side),
    height: Int(side),
    bitsPerComponent: 8,
    bytesPerRow: 0,
    space: CGColorSpace(name: CGColorSpace.sRGB)!,
    bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue
) else { fatalError("no context") }

// Deep plum-to-coral gradient, matching Theme.accentGradient's family.
let colors = [
    CGColor(red: 0.07, green: 0.06, blue: 0.10, alpha: 1),
    CGColor(red: 0.42, green: 0.08, blue: 0.24, alpha: 1),
    CGColor(red: 0.98, green: 0.30, blue: 0.36, alpha: 1),
]
let gradient = CGGradient(
    colorsSpace: CGColorSpace(name: CGColorSpace.sRGB)!,
    colors: colors as CFArray,
    locations: [0, 0.55, 1]
)!
context.drawLinearGradient(
    gradient,
    start: CGPoint(x: 0, y: side),
    end: CGPoint(x: side, y: 0),
    options: []
)

// Soft highlight behind the glyph.
let glow = CGGradient(
    colorsSpace: CGColorSpace(name: CGColorSpace.sRGB)!,
    colors: [
        CGColor(red: 1, green: 1, blue: 1, alpha: 0.22),
        CGColor(red: 1, green: 1, blue: 1, alpha: 0),
    ] as CFArray,
    locations: [0, 1]
)!
context.drawRadialGradient(
    glow,
    startCenter: CGPoint(x: side * 0.5, y: side * 0.56),
    startRadius: 0,
    endCenter: CGPoint(x: side * 0.5, y: side * 0.56),
    endRadius: side * 0.46,
    options: []
)

// Two stacked note heads with a joined beam — a "library of music" mark.
context.setFillColor(CGColor(red: 1, green: 1, blue: 1, alpha: 0.97))
context.setStrokeColor(CGColor(red: 1, green: 1, blue: 1, alpha: 0.97))

let stemWidth: CGFloat = side * 0.045
let headRadius: CGFloat = side * 0.105
let leftX = side * 0.335
let rightX = side * 0.665
let lowY = side * 0.33
let highY = side * 0.42
let topY = side * 0.74

// Stems
context.fill(CGRect(x: leftX - stemWidth / 2, y: lowY, width: stemWidth, height: topY - lowY))
context.fill(CGRect(x: rightX - stemWidth / 2, y: highY, width: stemWidth, height: topY - highY))

// Beam joining the two stems, flush with their tops.
let beamHeight = side * 0.09
context.fill(CGRect(
    x: leftX - stemWidth / 2,
    y: topY - beamHeight,
    width: (rightX + stemWidth / 2) - (leftX - stemWidth / 2),
    height: beamHeight
))

// Note heads, slightly tilted ellipses.
for (x, y) in [(leftX, lowY), (rightX, highY)] {
    context.saveGState()
    context.translateBy(x: x, y: y)
    context.rotate(by: -0.28)
    context.fillEllipse(in: CGRect(
        x: -headRadius * 1.22, y: -headRadius * 0.86,
        width: headRadius * 2.44, height: headRadius * 1.72
    ))
    context.restoreGState()
}

guard let image = context.makeImage() else { fatalError("no image") }
let rep = NSBitmapImageRep(cgImage: image)
rep.size = NSSize(width: side, height: side)
guard let data = rep.representation(using: .png, properties: [:]) else { fatalError("no png") }
try data.write(to: URL(fileURLWithPath: output))
print("wrote \(output)")
