// Turns plain screenshots into App Store and GitHub marketing images: a dark,
// accent-lit background with each screen shown in a drawn iPhone or as a Mac
// window.
//
//   swift release/appstore/frame-screenshots.swift iphone in.png out.png "Headline" "Copy" [variant]
//   swift release/appstore/frame-screenshots.swift mac    in.png out.png "Headline" "Copy" [variant]
//   swift release/appstore/frame-screenshots.swift header out.png left.png centre.png right.png
//   swift release/appstore/frame-screenshots.swift social out.png back.png front.png icon.png "Name" "Tagline" "Footer"
//
// iphone: `in` is a 1320x2868 simulator screenshot; `out` is 1320x2868
//         (the 6.9" display size App Store Connect asks for).
// mac:    `in` is a window capture of any size; `out` is 2880x1800.
// header: the App Store product page header, 5244x2950: three phones fanned.
// social: GitHub's social preview card, 1280x640: icon, name and tagline
//         beside two phones.
// variant (0-4) moves the background glow so a row of images doesn't repeat.
//
// The phone is drawn here rather than taken from Apple's device artwork, so
// there is nothing to download and nothing under someone else's licence.
import AppKit

let args = CommandLine.arguments
let mode = args.count > 1 ? args[1] : ""
func usage() -> Never {
    FileHandle.standardError.write("""
        usage: frame-screenshots iphone|mac in.png out.png headline copy [variant]
               frame-screenshots header out.png left.png centre.png right.png
               frame-screenshots social out.png back.png front.png icon.png name tagline footer

        """.data(using: .utf8)!)
    exit(2)
}
func image(_ path: String) -> NSImage {
    guard let i = NSImage(contentsOfFile: path) else { FileHandle.standardError.write("cannot read \(path)\n".data(using: .utf8)!); exit(2) }
    return i
}

let size: (CGFloat, CGFloat)
switch mode {
case "iphone": size = (1320, 2868)
case "mac": size = (2880, 1800)
case "header": size = (5244, 2950)
case "social": size = (1280, 640)
default: usage()
}
let (W, H) = size

// Theme.accent and Theme.accentSecondary from the app.
let accent = NSColor(srgbRed: 0.98, green: 0.24, blue: 0.42, alpha: 1)
let accent2 = NSColor(srgbRed: 0.99, green: 0.55, blue: 0.35, alpha: 1)

let rep = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: Int(W), pixelsHigh: Int(H),
                           bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
                           colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)!
rep.size = NSSize(width: W, height: H)
let gc = NSGraphicsContext(bitmapImageRep: rep)!
// Draw top-down: y grows downwards, like the layouts below are written.
NSGraphicsContext.current = NSGraphicsContext(cgContext: gc.cgContext, flipped: true)
gc.cgContext.translateBy(x: 0, y: H)
gc.cgContext.scaleBy(x: 1, y: -1)

// MARK: Pieces

func rounded(_ r: NSRect, _ radius: CGFloat) -> NSBezierPath { NSBezierPath(roundedRect: r, xRadius: radius, yRadius: radius) }

func glow(_ color: NSColor, at p: NSPoint, radius: CGFloat, alpha: CGFloat) {
    NSGradient(colors: [color.withAlphaComponent(alpha), color.withAlphaComponent(0)])!
        .draw(fromCenter: p, radius: 0, toCenter: p, radius: radius, options: [])
}

/// The dark gradient with a pink glow at `main` and an orange one at `second`.
func background(main: NSPoint, second: NSPoint, reach: CGFloat) {
    NSGradient(colors: [
        NSColor(srgbRed: 0.13, green: 0.05, blue: 0.10, alpha: 1),
        NSColor(srgbRed: 0.05, green: 0.04, blue: 0.07, alpha: 1),
    ])!.draw(in: NSRect(x: 0, y: 0, width: W, height: H), angle: 90)
    glow(accent, at: main, radius: reach * 0.55, alpha: 0.42)
    glow(accent2, at: second, radius: reach * 0.45, alpha: 0.22)
}

@discardableResult
func drawText(_ text: String, font: NSFont, color: NSColor, x: CGFloat, top: CGFloat, width: CGFloat,
              align: NSTextAlignment = .center, kern: CGFloat = 0, lineHeight: CGFloat = 1.1) -> CGFloat {
    let para = NSMutableParagraphStyle()
    para.alignment = align
    para.lineHeightMultiple = lineHeight
    let attrs: [NSAttributedString.Key: Any] = [.font: font, .foregroundColor: color, .paragraphStyle: para, .kern: kern]
    let s = NSAttributedString(string: text, attributes: attrs)
    let r = s.boundingRect(with: NSSize(width: width, height: .greatestFiniteMagnitude),
                           options: [.usesLineFragmentOrigin, .usesFontLeading])
    s.draw(with: NSRect(x: x, y: top, width: width, height: ceil(r.height)),
           options: [.usesLineFragmentOrigin, .usesFontLeading])
    return top + ceil(r.height)
}

/// Draws a 6.9" iPhone showing `shot` (a 1320x2868 screenshot), centred on
/// `center`, with a screen `screenW` wide, turned `degrees` clockwise.
func drawPhone(_ shot: NSImage, center: NSPoint, screenW: CGFloat, degrees: CGFloat = 0) {
    let k = screenW / 980                        // everything below was tuned at 980
    let screenH = (screenW * 2868 / 1320).rounded()
    let s = screenW / 1320                       // screenshot px -> image px
    let bezel = 26 * k, edge = 7 * k
    let screenRadius = 186 * s
    let bodyW = screenW + bezel * 2, bodyH = screenH + bezel * 2
    let body = NSRect(x: -bodyW / 2, y: -bodyH / 2, width: bodyW, height: bodyH)

    NSGraphicsContext.saveGraphicsState()
    let t = NSAffineTransform()
    t.translateX(by: center.x, yBy: center.y)
    t.rotate(byDegrees: degrees)
    t.concat()

    // Side buttons sit behind the body and poke out a few pixels.
    let titanium = NSGradient(colors: [
        NSColor(white: 0.62, alpha: 1), NSColor(white: 0.30, alpha: 1),
        NSColor(white: 0.48, alpha: 1), NSColor(white: 0.24, alpha: 1),
    ])!
    func button(left: Bool, at frac: CGFloat, length: CGFloat) {
        let x = left ? body.minX - 6 * k : body.maxX - 6 * k
        let r = NSRect(x: x, y: body.minY + bodyH * frac, width: 12 * k, height: length * k)
        titanium.draw(in: rounded(r, 5 * k), angle: 0)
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
    shadow.shadowBlurRadius = 90 * k
    shadow.shadowOffset = NSSize(width: 0, height: 40 * k)
    shadow.set()
    NSColor.black.setFill()
    rounded(body, screenRadius + bezel).fill()
    NSGraphicsContext.restoreGraphicsState()
    titanium.draw(in: rounded(body, screenRadius + bezel), angle: -60)
    NSColor(white: 0.02, alpha: 1).setFill()
    rounded(body.insetBy(dx: edge, dy: edge), screenRadius + bezel - edge).fill()

    // Screen.
    let screen = NSRect(x: -screenW / 2, y: -screenH / 2, width: screenW, height: screenH)
    NSGraphicsContext.saveGraphicsState()
    rounded(screen, screenRadius).addClip()
    NSGraphicsContext.current?.imageInterpolation = .high
    shot.draw(in: screen, from: .zero, operation: .copy, fraction: 1, respectFlipped: true, hints: nil)
    NSGraphicsContext.restoreGraphicsState()

    // Dynamic Island (the simulator leaves it out of screenshots).
    let island = NSRect(x: -378 * s / 2, y: screen.minY + 33 * s, width: 378 * s, height: 111 * s)
    NSColor.black.setFill()
    rounded(island, island.height / 2).fill()
    NSGraphicsContext.restoreGraphicsState()
}

func drawWindow(_ shot: NSImage, in area: NSRect) {
    let scale = min(area.width / shot.size.width, area.height / shot.size.height)
    let w = shot.size.width * scale, h = shot.size.height * scale
    let rect = NSRect(x: area.midX - w / 2, y: area.minY, width: w, height: h)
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

// MARK: Layouts

let outPath: String
switch mode {
case "iphone", "mac":
    guard args.count >= 6 else { usage() }
    let shot = image(args[2])
    outPath = args[3]
    let isPhone = mode == "iphone"
    let variant = args.count > 6 ? Int(args[6]) ?? 0 : 0
    let gx = [0.5, 0.3, 0.7, 0.4, 0.6][variant % 5]
    background(main: NSPoint(x: W * gx, y: H * (isPhone ? 0.42 : 0.55)),
               second: NSPoint(x: W * (1 - gx), y: H * 0.98), reach: max(W, H))

    let headSize: CGFloat = isPhone ? 112 : 104
    let copySize: CGFloat = isPhone ? 52 : 50
    let headW = W - (isPhone ? 140 : 400), copyW = W - (isPhone ? 200 : 700)
    var y: CGFloat = isPhone ? 190 : 120
    y = drawText(args[4], font: .systemFont(ofSize: headSize, weight: .bold), color: .white,
                 x: (W - headW) / 2, top: y, width: headW, kern: -headSize * 0.02, lineHeight: 1.0)
    y += isPhone ? 30 : 22
    drawText(args[5], font: .systemFont(ofSize: copySize, weight: .regular), color: NSColor(white: 1, alpha: 0.72),
             x: (W - copyW) / 2, top: y, width: copyW, lineHeight: 1.15)

    if isPhone {
        let screenW: CGFloat = 980
        let bodyH = (screenW * 2868 / 1320).rounded() + 52
        drawPhone(shot, center: NSPoint(x: W / 2, y: H - 112 - bodyH / 2), screenW: screenW)
    } else {
        drawWindow(shot, in: NSRect(x: 180, y: 430, width: W - 360, height: H - 430 - 90))
    }

case "header":
    // Apple crops this differently by device and orientation, so the phones
    // sit in the middle third and nothing else carries meaning.
    guard args.count >= 6 else { usage() }
    outPath = args[2]
    let left = image(args[3]), centre = image(args[4]), right = image(args[5])
    background(main: NSPoint(x: W / 2, y: H * 0.45), second: NSPoint(x: W * 0.5, y: H * 1.05), reach: W * 0.9)
    let sideW: CGFloat = 860, mainW: CGFloat = 980
    drawPhone(left, center: NSPoint(x: W / 2 - 1080, y: H * 0.56), screenW: sideW, degrees: -9)
    drawPhone(right, center: NSPoint(x: W / 2 + 1080, y: H * 0.56), screenW: sideW, degrees: 9)
    drawPhone(centre, center: NSPoint(x: W / 2, y: H * 0.52), screenW: mainW)

case "social":
    guard args.count >= 9 else { usage() }
    outPath = args[2]
    let back = image(args[3]), front = image(args[4]), icon = image(args[5])
    background(main: NSPoint(x: W * 0.78, y: H * 0.45), second: NSPoint(x: W * 0.1, y: H * 1.1), reach: W)

    // Two phones on the right, the back one turned away, both running off
    // the bottom edge.
    drawPhone(back, center: NSPoint(x: 1080, y: 400), screenW: 262, degrees: 10)
    drawPhone(front, center: NSPoint(x: 880, y: 430), screenW: 282, degrees: -4)

    // Icon, name, tagline, footer on the left.
    let x: CGFloat = 84
    let iconRect = NSRect(x: x, y: 112, width: 132, height: 132)
    NSGraphicsContext.saveGraphicsState()
    let shadow = NSShadow()
    shadow.shadowColor = NSColor(white: 0, alpha: 0.5)
    shadow.shadowBlurRadius = 24
    shadow.shadowOffset = NSSize(width: 0, height: 10)
    shadow.set()
    NSColor.black.setFill()
    rounded(iconRect, 30).fill()
    NSGraphicsContext.restoreGraphicsState()
    NSGraphicsContext.saveGraphicsState()
    rounded(iconRect, 30).addClip()
    icon.draw(in: iconRect, from: .zero, operation: .copy, fraction: 1, respectFlipped: true, hints: nil)
    NSGraphicsContext.restoreGraphicsState()

    var y = drawText(args[6], font: .systemFont(ofSize: 88, weight: .bold), color: .white,
                     x: x - 4, top: 272, width: 620, align: .left, kern: -1.8, lineHeight: 1.0)
    y += 14
    y = drawText(args[7], font: .systemFont(ofSize: 32, weight: .regular), color: NSColor(white: 1, alpha: 0.78),
                 x: x, top: y, width: 560, align: .left, lineHeight: 1.18)
    drawText(args[8], font: .systemFont(ofSize: 22, weight: .semibold), color: accent,
             x: x, top: 540, width: 600, align: .left)

default:
    usage()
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
