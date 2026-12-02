// Frames a Mac window capture at 2880x1800, the size the Mac App Store asks for.
//   swift release/frame-mac-screenshot.swift in.png out.png
import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

let args = CommandLine.arguments
guard args.count == 3,
      let src = CGImageSourceCreateWithURL(URL(fileURLWithPath: args[1]) as CFURL, nil),
      let window = CGImageSourceCreateImageAtIndex(src, 0, nil) else {
    FileHandle.standardError.write("usage: frame-mac-screenshot in.png out.png\n".data(using: .utf8)!)
    exit(2)
}
let W = 2880, H = 1800
let ctx = CGContext(data: nil, width: W, height: H, bitsPerComponent: 8, bytesPerRow: 0,
                    space: CGColorSpaceCreateDeviceRGB(),
                    bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue)!
let gradient = CGGradient(colorsSpace: CGColorSpaceCreateDeviceRGB(), colors: [
    CGColor(red: 0.36, green: 0.10, blue: 0.22, alpha: 1),
    CGColor(red: 0.07, green: 0.06, blue: 0.10, alpha: 1),
] as CFArray, locations: [0, 1])!
ctx.drawLinearGradient(gradient, start: CGPoint(x: 0, y: CGFloat(H)), end: CGPoint(x: CGFloat(W), y: 0), options: [])

let margin: CGFloat = 150
let scale = min((CGFloat(W) - margin * 2) / CGFloat(window.width), (CGFloat(H) - margin * 2) / CGFloat(window.height))
let w = CGFloat(window.width) * scale, h = CGFloat(window.height) * scale
let rect = CGRect(x: (CGFloat(W) - w) / 2, y: (CGFloat(H) - h) / 2, width: w, height: h)
ctx.saveGState()
ctx.setShadow(offset: CGSize(width: 0, height: -30), blur: 90, color: CGColor(gray: 0, alpha: 0.6))
let path = CGPath(roundedRect: rect, cornerWidth: 28, cornerHeight: 28, transform: nil)
ctx.addPath(path); ctx.setFillColor(CGColor(gray: 0.1, alpha: 1)); ctx.fillPath()
ctx.restoreGState()
ctx.addPath(path); ctx.clip()
ctx.interpolationQuality = .high
ctx.draw(window, in: rect)

let dest = CGImageDestinationCreateWithURL(URL(fileURLWithPath: args[2]) as CFURL, UTType.png.identifier as CFString, 1, nil)!
CGImageDestinationAddImage(dest, ctx.makeImage()!, nil)
exit(CGImageDestinationFinalize(dest) ? 0 : 1)
