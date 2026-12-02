// Draws one App Preview caption: white bold text on a dark, rounded pill,
// on a transparent canvas the width of the preview video.
//
//   swift release/appstore/caption-card.swift "Made for listening" out.png [width]
import AppKit

let args = CommandLine.arguments
guard args.count >= 3 else {
    FileHandle.standardError.write("usage: caption-card text out.png [width]\n".data(using: .utf8)!)
    exit(2)
}
let text = args[1], out = args[2]
let W: CGFloat = args.count > 3 ? CGFloat(Double(args[3]) ?? 886) : 886
let H: CGFloat = 150

let font = NSFont.systemFont(ofSize: 44, weight: .bold)
let attrs: [NSAttributedString.Key: Any] = [.font: font, .foregroundColor: NSColor.white, .kern: -0.6]
let s = NSAttributedString(string: text, attributes: attrs)
let size = s.size()
let pill = NSRect(x: (W - size.width) / 2 - 40, y: (H - 92) / 2, width: size.width + 80, height: 92)

let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(W), pixelsHigh: Int(H),
                           bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                           colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
NSColor.clear.setFill()
NSRect(x: 0, y: 0, width: W, height: H).fill()
let path = NSBezierPath(roundedRect: pill, xRadius: 46, yRadius: 46)
// The app's accent, deepened so white text reads on it.
NSColor(srgbRed: 0.62, green: 0.10, blue: 0.26, alpha: 0.92).setFill()
path.fill()
NSColor(white: 1, alpha: 0.18).setStroke()
path.lineWidth = 2
path.stroke()
s.draw(at: NSPoint(x: (W - size.width) / 2, y: (H - size.height) / 2 + 2))
NSGraphicsContext.current = nil
try! rep.representation(using: .png, properties: [:])!.write(to: URL(fileURLWithPath: out))
