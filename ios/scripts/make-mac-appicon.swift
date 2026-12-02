// Generates the macOS app icon set from the iOS 1024 master.
// Run:  swift ios/scripts/make-mac-appicon.swift \
//           ios/myTunes/Assets.xcassets/AppIcon.appiconset/AppIcon-1024.png \
//           ios/macOS/Assets.xcassets/AppIcon.appiconset
//
// Same mark, different rules. An iOS icon is full-bleed and square and the
// system masks it; a Mac icon is a free-standing object on a transparent
// canvas, drawn to Apple's grid — the body fills 824 of a 1024 canvas with a
// 185.4 corner radius, and the margin is where the Dock's shadow and
// reflection go. Handing the iOS artwork to a Mac target unchanged gives a
// hard-edged square in the Dock beside a row of rounded ones, which is the
// giveaway that an icon was never looked at.
//
// Ten files rather than one, because that is what the `mac` idiom asks for:
// 16, 32, 128, 256 and 512 points, at 1x and 2x.
import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

let arguments = CommandLine.arguments
guard arguments.count > 2 else {
    FileHandle.standardError.write(
        Data("usage: make-mac-appicon.swift <master.png> <output.appiconset>\n".utf8)
    )
    exit(2)
}
let masterPath = arguments[1]
let outputDirectory = URL(fileURLWithPath: arguments[2])

guard let source = CGImageSourceCreateWithURL(URL(fileURLWithPath: masterPath) as CFURL, nil),
      let master = CGImageSourceCreateImageAtIndex(source, 0, nil)
else {
    FileHandle.standardError.write(Data("cannot read \(masterPath)\n".utf8))
    exit(1)
}

try? FileManager.default.createDirectory(
    at: outputDirectory, withIntermediateDirectories: true
)

/// A rounded rectangle on Apple's icon grid, in a `side`-pixel canvas.
func body(in side: CGFloat) -> CGPath {
    let inset = side * 100 / 1024
    let radius = side * 185.4 / 1024
    let rect = CGRect(x: inset, y: inset, width: side - inset * 2, height: side - inset * 2)
    return CGPath(roundedRect: rect, cornerWidth: radius, cornerHeight: radius, transform: nil)
}

func write(pixels: Int, to name: String) {
    let side = CGFloat(pixels)
    guard let space = CGColorSpace(name: CGColorSpace.sRGB),
          let context = CGContext(
            data: nil,
            width: pixels,
            height: pixels,
            bitsPerComponent: 8,
            bytesPerRow: 0,
            space: space,
            bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue
          )
    else {
        FileHandle.standardError.write(Data("no context for \(pixels)\n".utf8))
        exit(1)
    }
    context.interpolationQuality = .high
    context.addPath(body(in: side))
    context.clip()
    let inset = side * 100 / 1024
    context.draw(
        master,
        in: CGRect(x: inset, y: inset, width: side - inset * 2, height: side - inset * 2)
    )

    guard let image = context.makeImage() else { exit(1) }
    let url = outputDirectory.appendingPathComponent(name)
    guard let destination = CGImageDestinationCreateWithURL(
        url as CFURL, UTType.png.identifier as CFString, 1, nil
    ) else { exit(1) }
    CGImageDestinationAddImage(destination, image, nil)
    guard CGImageDestinationFinalize(destination) else { exit(1) }
    print("wrote \(name) (\(pixels)px)")
}

// point size -> the two files the `mac` idiom wants for it
let points = [16, 32, 128, 256, 512]
var entries: [String] = []
for point in points {
    for scale in [1, 2] {
        let suffix = scale == 1 ? "" : "@2x"
        let name = "icon_\(point)x\(point)\(suffix).png"
        write(pixels: point * scale, to: name)
        entries.append("""
            {
              "filename" : "\(name)",
              "idiom" : "mac",
              "scale" : "\(scale)x",
              "size" : "\(point)x\(point)"
            }
        """)
    }
}

let contents = """
{
  "images" : [
\(entries.joined(separator: ",\n"))
  ],
  "info" : {
    "author" : "xcode",
    "version" : 1
  }
}

"""
try contents.write(
    to: outputDirectory.appendingPathComponent("Contents.json"),
    atomically: true,
    encoding: .utf8
)
print("wrote Contents.json")
