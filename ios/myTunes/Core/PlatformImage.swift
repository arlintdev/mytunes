//
//  PlatformImage.swift
//  myTunes
//
//  One name for the bitmap type the platform's frameworks want.
//
//  `MPNowPlayingInfoCenter` is the only thing in this app that needs a
//  concrete image: `MPMediaItemArtwork` hands back a `UIImage` on iOS and an
//  `NSImage` on macOS, and there is no cross-platform type between them. The
//  alternative to this alias is `#if` at every use, and there is no behaviour
//  to choose between — the same bytes, under two names.
//

import CoreGraphics

#if canImport(UIKit)
import UIKit
typealias PlatformImage = UIImage
#else
import AppKit
typealias PlatformImage = NSImage
#endif

extension PlatformImage {

    /// Wraps a drawn bitmap at its true pixel size.
    ///
    /// `NSImage` needs the size told to it — it is a container of
    /// representations, not a bitmap — where `UIImage` reads it off the
    /// `CGImage`. Both end up one pixel per point, which is what the drawing
    /// code above this assumes.
    static func fromDrawn(_ cgImage: CGImage) -> PlatformImage {
        #if canImport(UIKit)
        return UIImage(cgImage: cgImage)
        #else
        return NSImage(
            cgImage: cgImage,
            size: CGSize(width: cgImage.width, height: cgImage.height)
        )
        #endif
    }
}
