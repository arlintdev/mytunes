//
//  myTunesApp.swift
//  myTunes
//

import OSLog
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
        // iOS relaunches the app in the background when the offline download
        // session finishes while it is not running. By the time this body
        // runs, `OfflineDownloader` has already been handed its delegate
        // callbacks and moved the finished files into place — being awake for
        // it is the whole job, and returning is what tells iOS we are done.
        .backgroundTask(.urlSession(OfflineDownloader.sessionIdentifier)) {
            await MainActor.run {
                Logger(subsystem: "dev.notdone.mytunes", category: "offline")
                    .notice("Woken to finish offline downloads")
            }
        }
    }
}
