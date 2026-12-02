//
//  Theme.swift
//  myTunes
//
//  Dark-first palette and the generated-artwork placeholder. Colours are all
//  defined here so the app reads as one thing.
//

import SwiftUI
import CryptoKit

enum Theme {
    static let accent = Color(red: 0.98, green: 0.24, blue: 0.42)
    static let accentSecondary = Color(red: 0.99, green: 0.55, blue: 0.35)

    static let background = Color(red: 0.055, green: 0.055, blue: 0.067)
    static let surface = Color(red: 0.098, green: 0.098, blue: 0.118)
    static let surfaceRaised = Color(red: 0.145, green: 0.145, blue: 0.169)

    static let primaryText = Color.white
    static let secondaryText = Color.white.opacity(0.62)
    static let tertiaryText = Color.white.opacity(0.38)

    static let hairline = Color.white.opacity(0.08)

    static var accentGradient: LinearGradient {
        LinearGradient(
            colors: [accent, accentSecondary],
            startPoint: .topLeading,
            endPoint: .bottomTrailing
        )
    }

    /// Deterministic two-colour gradient for a title, used when artwork is
    /// missing or the server returns 404. Same input always gives the same
    /// cover, so the library looks stable between launches.
    static func placeholderGradient(for seed: String) -> LinearGradient {
        let hash = Array(SHA256.hash(data: Data(seed.utf8)))
        let hue = Double(hash[0]) / 255.0
        let hue2 = (hue + 0.08 + Double(hash[1]) / 255.0 * 0.12).truncatingRemainder(dividingBy: 1)
        let saturation = 0.42 + Double(hash[2]) / 255.0 * 0.3
        return LinearGradient(
            colors: [
                Color(hue: hue, saturation: saturation, brightness: 0.52),
                Color(hue: hue2, saturation: saturation * 0.9, brightness: 0.26),
            ],
            startPoint: .topLeading,
            endPoint: .bottomTrailing
        )
    }
}

extension View {
    /// Standard screen chrome: dark background that extends under the nav bar.
    func myTunesBackground() -> some View {
        background(Theme.background.ignoresSafeArea())
    }
}
