//
//  myTunesApp.swift
//  myTunes
//

import SwiftUI

@main
struct myTunesApp: App {
    @State private var app = AppModel()

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(app)
                .tint(Theme.accent)
                // Dark-first: this is a late-night listening app, and the
                // artwork is the only thing that should be bright.
                .preferredColorScheme(.dark)
        }
    }
}
