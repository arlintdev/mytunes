//
//  RouteChangeTests.swift
//  myTunesTests
//
//  The audio session's relationship with the outside world: unplugging
//  headphones pauses, nothing else about a route change is the app's business,
//  and the session is forgotten when iOS takes it away.
//
//  An earlier version re-activated the session on every kind of route change,
//  to fix Bluetooth playing silently. The silence turned out to be the headset,
//  not the app, and that machinery was removed; these are the behaviours that
//  were correct before it and still are.
//

import AVFoundation
import XCTest
@testable import myTunes

// MARK: - A session that records rather than acts

@MainActor
final class FakeAudioSession: AudioSessionControlling {
    var isActive = false

    private(set) var configureCount = 0
    private(set) var activateCount = 0
    private(set) var deactivateCount = 0
    private(set) var markInactiveCount = 0

    func configureForLongFormPlayback() { configureCount += 1 }

    func activate() {
        activateCount += 1
        isActive = true
    }

    func deactivate() {
        deactivateCount += 1
        isActive = false
    }

    func markInactive() {
        markInactiveCount += 1
        isActive = false
    }
}

// MARK: - The decision, every reason

final class RouteChangeDecisionTests: XCTestCase {

    /// Never carry on into the speaker after the headphones come out.
    func testLosingTheDevicePauses() {
        XCTAssertEqual(PlayerEngine.routeChangeAction(for: .oldDeviceUnavailable), .pausePlayback)
    }

    /// iOS moves the output itself when a device connects; the app does not.
    func testEverythingElseIsLeftToIOS() {
        for reason in Self.allReasons where reason != .oldDeviceUnavailable {
            XCTAssertEqual(PlayerEngine.routeChangeAction(for: reason), .ignore, "\(reason.rawValue)")
        }
    }

    private static let allReasons: [AVAudioSession.RouteChangeReason] = [
        .unknown, .newDeviceAvailable, .oldDeviceUnavailable, .categoryChange,
        .override, .wakeFromSleep, .noSuitableRouteForCategory, .routeConfigurationChange,
    ]
}

// MARK: - The engine, against a fake session

@MainActor
final class RouteChangeEngineTests: XCTestCase {

    private func makeEngine(sessionActive: Bool) -> (PlayerEngine, FakeAudioSession) {
        let session = FakeAudioSession()
        session.isActive = sessionActive
        let engine = PlayerEngine(
            api: MockAPIClient(autoSignIn: false),
            session: session,
            offline: OfflineLibrary(folderName: "RouteChangeTests")
        )
        // Constructing the engine sets the category, which is a configure and
        // not an activate: launching must not duck another app's audio.
        XCTAssertEqual(session.configureCount, 1)
        XCTAssertEqual(session.activateCount, 0)
        return (engine, session)
    }

    func testLosingTheDevicePausesThePlayer() {
        let (engine, _) = makeEngine(sessionActive: true)
        engine.handleRouteChange(reasonRaw: AVAudioSession.RouteChangeReason.oldDeviceUnavailable.rawValue)
        XCTAssertEqual(engine.lastRouteChangeAction, .pausePlayback)
        XCTAssertFalse(engine.isPlaying)
    }

    /// A device connecting touches nothing — in particular it does not grab
    /// the audio session from whatever else is playing.
    func testConnectingADeviceTouchesNothing() {
        let (engine, session) = makeEngine(sessionActive: false)
        engine.handleRouteChange(reasonRaw: AVAudioSession.RouteChangeReason.newDeviceAvailable.rawValue)
        XCTAssertEqual(engine.lastRouteChangeAction, .ignore)
        XCTAssertEqual(session.activateCount, 0)
    }

    func testAMissingOrUnreadableReasonDoesNothing() {
        let (engine, session) = makeEngine(sessionActive: true)
        engine.handleRouteChange(reasonRaw: nil)
        XCTAssertNil(engine.lastRouteChangeAction)
        engine.handleRouteChange(reasonRaw: 9_999)
        XCTAssertEqual(engine.lastRouteChangeAction, .ignore)
        XCTAssertEqual(session.activateCount, 0)
    }

    /// The observer is actually subscribed: a real `routeChangeNotification`
    /// reaches the handler.
    func testTheRouteChangeNotificationIsObserved() async {
        let (engine, _) = makeEngine(sessionActive: true)
        NotificationCenter.default.post(
            name: AVAudioSession.routeChangeNotification,
            object: AVAudioSession.sharedInstance(),
            userInfo: [AVAudioSessionRouteChangeReasonKey:
                AVAudioSession.RouteChangeReason.oldDeviceUnavailable.rawValue]
        )
        await Task.yield()
        XCTAssertEqual(engine.lastRouteChangeAction, .pausePlayback)
    }

    /// An interruption — a phone call — takes the session away. The engine has
    /// to forget it held one, or the guarded activate() would skip re-activating
    /// when the call ends and the music would not come back.
    func testAnInterruptionForgetsTheSession() async {
        let (engine, session) = makeEngine(sessionActive: true)
        NotificationCenter.default.post(
            name: AVAudioSession.interruptionNotification,
            object: AVAudioSession.sharedInstance(),
            userInfo: [AVAudioSessionInterruptionTypeKey: AVAudioSession.InterruptionType.began.rawValue]
        )
        await Task.yield()
        XCTAssertEqual(session.markInactiveCount, 1)
        XCTAssertFalse(session.isActive)
        XCTAssertNotNil(engine)
    }

    /// Media services being reset is the other case where the session is gone
    /// without our asking.
    func testAMediaServicesResetForgetsTheSession() async {
        let (engine, session) = makeEngine(sessionActive: true)
        NotificationCenter.default.post(
            name: AVAudioSession.mediaServicesWereResetNotification,
            object: AVAudioSession.sharedInstance()
        )
        await Task.yield()
        XCTAssertEqual(session.markInactiveCount, 1)
        XCTAssertFalse(session.isActive)
        XCTAssertEqual(session.configureCount, 2, "the category has to be set again")
        XCTAssertNotNil(engine)
    }
}

// MARK: - Category, for Bluetooth

final class AudioCategoryTests: XCTestCase {

    /// `.playback` with no options is what gets music onto A2DP — the
    /// high-quality, output-only Bluetooth profile. Passing `.allowBluetooth`
    /// would opt the session into HFP, the hands-free *call* profile, and
    /// every track would come out of a Bluetooth speaker sounding like a phone
    /// call. This asserts the real session ends up configured the way the app
    /// intends, and that no option was quietly added.
    @MainActor
    func testTheCategoryIsLongFormPlaybackWithNoBluetoothOptions() {
        AudioSession().configureForLongFormPlayback()

        let session = AVAudioSession.sharedInstance()
        XCTAssertEqual(session.category, .playback)
        XCTAssertEqual(session.mode, .default)
        XCTAssertEqual(session.routeSharingPolicy, .longFormAudio)
        XCTAssertFalse(
            session.categoryOptions.contains(.allowBluetoothHFP),
            "the HFP option would force the low-quality call profile"
        )
    }
}
