// Turns plain screenshots into App Store marketing images: a headline and a
// line of copy over a dark, accent-lit background, with the screen shown in
// a drawn iPhone or as a Mac window.
//
//   swift release/appstore/frame-screenshots.swift iphone in.png out.png "Headline" "Copy" [variant]
//   swift release/appstore/frame-screenshots.swift mac    in.png out.png "Headline" "Copy" [variant]
//
// iphone: `in` is a 1320x2868 simulator screenshot; `out` is 1320x2868
//         (the 6.9" display size App Store Connect asks for).
// mac:    `in` is a window capture of any size; `out` is 2880x1800.
// variant (0-4) moves the background glow so a row of images doesn't repeat.
//
// The phone is drawn here rather than taken from Apple's device artwork, so
// there is nothing to download and nothing under someone else's licence.
import AppKit

let args = CommandLine.arguments
guard args.count >= 6, ["iphone", "mac"].contains(args[1]),
      let shot = NSImage(contentsOfFile: args[2]) else {
    FileHandle.standardError.write("usage: frame-screenshots iphone|mac in.png out.png headline copy [variant]\n".data(using: .utf8)!)
    exit(2)
}
let isPhone = args[1] == "iphone"
let outPath = args[3], headline = args[4], copy = args[5]
let variant = args.count > 6 ? Int(args[6]) ?? 0 : 0

let W: CGFloat = isPhone ? 1320 : 2880
let H: CGFloat = isPhone ? 2868 : 1800

// Theme.accent and Theme.accentSecondary from the app.
let accent = NSColor(srgbRed: 0.98, green: 0.24, blue: 0.42, alpha: 1)
let accent2 = NSColor(srgbRed: 0.99, green: 0.55, blue: 0.35, alpha: 1)

let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(W), pixelsHigh: Int(H),
                           bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                           colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
rep.size = NSSize(width: W, height: H)
let gc = NSGraphicsContext(bitmapImageRep: rep)!
// Draw top-down: y grows downwards, like the layout below is written.
let flipped = NSGraphicsContext(cgContext: gc.cgContext, flipped: true)
NSGraphicsContext.current = flipped
gc.cgContext.translateBy(x: 0, y: H)
gc.cgContext.scaleBy(x: 1, y: -1)

// MARK: Background

NSGradient(colors: [
    NSColor(srgbRed: 0.13, green: 0.05, blue: 0.10, alpha: 1),
    NSColor(srgbRed: 0.05, green: 0.04, blue: 0.07, alpha: 1),
])!.draw(in: NSRect(x: 0, y: 0, width: W, height: H), angle: 90)

func glow(_ color: NSColor, at p: NSPoint, radius: CGFloat, alpha: CGFloat) {
    NSGradient(colors: [color.withAlphaComponent(alpha), color.withAlphaComponent(0)])!
        .draw(fromCenter: p, radius: 0, toCenter: p, radius: radius, options: [])
}
let glowX: [CGFloat] = [0.5, 0.3, 0.7, 0.4, 0.6]
let gx = glowX[variant % glowX.count]
glow(accent, at: NSPoint(x: W * gx, y: H * (isPhone ? 0.42 : 0.55)), radius: max(W, H) * 0.55, alpha: 0.42)
glow(accent2, at: NSPoint(x: W * (1 - gx), y: H * 0.98), radius: max(W, H) * 0.45, alpha: 0.22)

// MARK: Text

func drawCentered(_ text: String, font: NSFont, color: NSColor, top: CGFloat, width: CGFloat,
                  kern: CGFloat = 0, lineHeight: CGFloat = 1.1) -> CGFloat {
    let para = NSMutableParagraphStyle()
    para.alignment = .center
    para.lineHeightMultiple = lineHeight
    let attrs: [NSAttributedString.Key: Any] = [.font: font, .foregroundColor: color, .paragraphStyle: para, .kern: kern]
    let s = NSAttributedString(string: text, attributes: attrs)
    let r = s.boundingRect(with: NSSize(width: width, height: .greatestFiniteMagnitude),
                           options: [.usesLineFragmentOrigin, .usesFontLeading])
    s.draw(with: NSRect(x: (W - width) / 2, y: top, width: width, height: ceil(r.height)),
           options: [.usesLineFragmentOrigin, .usesFontLeading])
    return top + ceil(r.height)
}

let headSize: CGFloat = isPhone ? 112 : 104
let copySize: CGFloat = isPhone ? 52 : 50
var y: CGFloat = isPhone ? 190 : 120
y = drawCentered(headline, font: .systemFont(ofSize: headSize, weight: .bold), color: .white,
                 top: y, width: W - (isPhone ? 140 : 400), kern: -headSize * 0.02, lineHeight: 1.0)
y += isPhone ? 30 : 22
_ = drawCentered(copy, font: .systemFont(ofSize: copySize, weight: .regular),
                 color: NSColor(white: 1, alpha: 0.72), top: y, width: W - (isPhone ? 200 : 700), lineHeight: 1.15)

// MARK: Device

func rounded(_ r: NSRect, _ radius: CGFloat) -> NSBezierPath { NSBezierPath(roundedRect: r, xRadius: radius, yRadius: radius) }

if isPhone {
    // Proportions of a 6.9" iPhone, scaled so the screen is 980px wide.
    let screenW: CGFloat = 980
    let screenH = (screenW * 2868 / 1320).rounded()
    let s = screenW / 1320                       // screenshot px -> image px
    let bezel: CGFloat = 26, edge: CGFloat = 7
    let screenRadius = 186 * s
    let bodyW = screenW + bezel * 2, bodyH = screenH + bezel * 2
    let body = NSRect(x: (W - bodyW) / 2, y: H - bodyH - 112, width: bodyW, height: bodyH)

    // Side buttons sit behind the body and poke out a few pixels.
    let titanium = NSGradient(colors: [
        NSColor(white: 0.62, alpha: 1), NSColor(white: 0.30, alpha: 1),
        NSColor(white: 0.48, alpha: 1), NSColor(white: 0.24, alpha: 1),
    ])!
    func button(left: Bool, at frac: CGFloat, length: CGFloat) {
        let x = left ? body.minX - 6 : body.maxX - 6
        let r = NSRect(x: x, y: body.minY + bodyH * frac, width: 12, height: length)
        titanium.draw(in: rounded(r, 5), angle: 0)
    }
    button(left: true, at: 0.165, length: 62)    // action
    button(left: true, at: 0.235, length: 128)   // volume up
    button(left: true, at: 0.315, length: 128)   // volume down
    button(left: false, at: 0.265, length: 200)  // side
    button(left: false, at: 0.545, length: 112)  // camera control

    // Body with a soft shadow, a titanium rim, then the black bezel.
    NSGraphicsContext.saveGraphicsState()
    let shadow = NSShadow()
    shadow.shadowColor = NSColor(white: 0, alpha: 0.6)
    shadow.shadowBlurRadius = 90
    shadow.shadowOffset = NSSize(width: 0, height: 40)  // flipped: positive is down
    shadow.set()
    NSColor.black.setFill()
    rounded(body, screenRadius + bezel).fill()
    NSGraphicsContext.restoreGraphicsState()
    titanium.draw(in: rounded(body, screenRadius + bezel), angle: -60)
    NSColor(white: 0.02, alpha: 1).setFill()
    rounded(body.insetBy(dx: edge, dy: edge), screenRadius + bezel - edge).fill()

    // Screen.
    let screen = NSRect(x: body.minX + bezel, y: body.minY + bezel, width: screenW, height: screenH)
    NSGraphicsContext.saveGraphicsState()
    rounded(screen, screenRadius).addClip()
    NSGraphicsContext.current?.imageInterpolation = .high
    shot.draw(in: screen, from: .zero, operation: .copy, fraction: 1, respectFlipped: true, hints: nil)
    NSGraphicsContext.restoreGraphicsState()

    // Dynamic Island (the simulator leaves it out of screenshots).
    let island = NSRect(x: screen.midX - 378 * s / 2, y: screen.minY + 33 * s, width: 378 * s, height: 111 * s)
    NSColor.black.setFill()
    rounded(island, island.height / 2).fill()
} else {
    // A Mac window under the copy, as large as the space allows.
    let top: CGFloat = 430, bottom: CGFloat = 90
    let scale = min((W - 360) / shot.size.width, (H - top - bottom) / shot.size.height)
    let w = shot.size.width * scale, h = shot.size.height * scale
    let rect = NSRect(x: (W - w) / 2, y: top, width: w, height: h)
    let path = rounded(rect, 26)
    NSGraphicsContext.saveGraphicsState()
    let shadow = NSShadow()
    shadow.shadowColor = NSColor(white: 0, alpha: 0.6)
    shadow.shadowBlurRadius = 80
    shadow.shadowOffset = NSSize(width: 0, height: 30)
    shadow.set()
    NSColor(white: 0.1, alpha: 1).setFill()
    path.fill()
    NSGraphicsContext.restoreGraphicsState()
    NSGraphicsContext.saveGraphicsState()
    path.addClip()
    NSGraphicsContext.current?.imageInterpolation = .high
    shot.draw(in: rect, from: .zero, operation: .copy, fraction: 1, respectFlipped: true, hints: nil)
    NSGraphicsContext.restoreGraphicsState()
    // A hairline rim, as macOS draws round dark windows.
    NSColor(white: 1, alpha: 0.12).setStroke()
    path.lineWidth = 2
    path.stroke()
}

NSGraphicsContext.current = nil
// App Store Connect rejects images with an alpha channel, so flatten to RGB.
let flat = CGContext(data: nil, width: Int(W), height: Int(H), bitsPerComponent: 8, bytesPerRow: 0,
                     space: CGColorSpace(name: CGColorSpace.sRGB)!,
                     bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
flat.draw(rep.cgImage!, in: CGRect(x: 0, y: 0, width: W, height: H))
let dest = CGImageDestinationCreateWithURL(URL(fileURLWithPath: outPath) as CFURL, "public.png" as CFString, 1, nil)!
CGImageDestinationAddImage(dest, flat.makeImage()!, nil)
guard CGImageDestinationFinalize(dest) else { exit(1) }
