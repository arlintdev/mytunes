//
//  MacAirPlayButton.swift
//  myTunes
//
//  AirPlay on the Mac — to a HomePod, an Apple TV, any AirPlay 2 speaker.
//
//  The iPhone's AirPlay button wraps `AVRoutePickerView` as a UIKit view and
//  routes the whole audio session; the Mac has neither UIKit nor an audio
//  session, which is why the port left it out. macOS has its own
//  `AVRoutePickerView`, an AppKit view with one property iOS does not: `player`.
//  AirPlay on a Mac is per player, so the picker is handed the engine's actual
//  AVPlayer and moves *that* player's audio — not the whole Mac's — to the
//  speaker chosen.
//

import AVKit
import SwiftUI

struct MacAirPlayButton: NSViewRepresentable {
    let player: AVPlayer

    func makeNSView(context: Context) -> AVRoutePickerView {
        let view = AVRoutePickerView()
        view.player = player
        view.isRoutePickerButtonBordered = false
        view.setRoutePickerButtonColor(.secondaryLabelColor, for: .normal)
        view.setRoutePickerButtonColor(NSColor(Theme.accent), for: .active)
        return view
    }

    func updateNSView(_ view: AVRoutePickerView, context: Context) {
        // The engine keeps one AVPlayer for its whole life, swapping items in
        // it, so this only ever re-asserts the same player.
        if view.player !== player { view.player = player }
    }
}
