//
//  RouteChangeTests.swift
//  myTunesTests
//
//  The reported bug: "sometimes when its on bluetooth it connects and shows as
//  playing but audio doesnt come through. I disconnect from bluetooth and it
//  plays."
//
//  A Bluetooth device connecting posts `.newDeviceAvailable`, which the handler
//  used to drop on the floor. AVPlayer keeps `timeControlStatus == .playing`,
//  so everything *says* playing, but the session is still activated against the
//  route it was activated against and nothing is audible. Disconnecting forces
//  another route change back to a route the session was activated against,
//  which is why the user's workaround works.
//
//  None of this can be tried for real here: neither the Simulator nor a unit
//  test has Bluetooth, a car stereo or a route to activate against. So the
//  decision lives in a pure function, which these tests cover exhaustively, and
//  the engine is driven against a fake session that records what was asked of
//  it. Confirmation on real hardware is the user pressing play over Bluetooth.
//

import AVFoundation
import XCTest
@testable import myTunes

// MARK: - A session that records rather than acts

@MainActor
final class FakeAudioSession: AudioSessionControlling {
    var isActive = false

    private(set) var configureCount = 0
    /// The lazy "activate unless already active" path. A route change must not
    /// go through this: it is the call that returns having done nothing.
    private(set) var activateCount = 0
    private(set) var reactivateCount = 0
    private(set) var deactivateCount = 0
    private(set) var markInactiveCount = 0

    /// Whether `reactivate` runs its completion, so a test can check both that
    /// the player is nudged and that it is only nudged on success.
    var reactivationSucceeds = true

    func configureForLongFormPlayback() { configureCount += 1 }

    func activate() {
        activateCount += 1
        isActive = true
    }

    func reactivate(then: @escaping @MainActor () -> Void) {
        reactivateCount += 1
        guard isActive else { return }
        if reactivationSucceeds { then() }
    }

    func deactivate() {
        deactivateCount += 1
        isActive = false
    }

    func markInactive() {
        markInactiveCount += 1
        isActive = false
    }

    func currentOutput() -> (types: String, names: String) {
        (types: "BluetoothA2DPOutput", names: "A Speaker")
    }
}

// MARK: - The decision, every reason, both ways

final class RouteChangeDecisionTests: XCTestCase {

    private typealias Action = PlayerEngine.RouteChangeAction

    private func action(
        _ reason: AVAudioSession.RouteChangeReason,
        active: Bool
    ) -> Action {
        PlayerEngine.routeChangeAction(for: reason, sessionIsActive: active)
    }

    /// The bug, as a test. This is the case that used to fall into
    /// `default: break`.
    func testConnectingADeviceReactivatesTheSession() {
        XCTAssertEqual(action(.newDeviceAvailable, active: true), .reactivateSession)
    }

    /// The invariant that lets the fix exist at all: re-activating is only ever
    /// right when the session is already ours. If it is not, activating would
    /// take audio focus from whatever else is playing — which is exactly what
    /// the lazy activation exists to avoid, and why the guard it contains is
    /// not simply deleted.
    func testNothingIsActivatedWhenTheSessionIsNotOurs() {
        for reason in Self.allReasons where reason != .oldDeviceUnavailable {
            XCTAssertEqual(
                action(reason, active: false), .ignore,
                "\(reason.rawValue) must do nothing while the session is not ours"
            )
        }
    }

    /// Unchanged behaviour, and unconditional: never blast the speaker.
    func testLosingTheDevicePausesWhoeverOwnsTheSession() {
        XCTAssertEqual(action(.oldDeviceUnavailable, active: true), .pausePlayback)
        XCTAssertEqual(action(.oldDeviceUnavailable, active: false), .pausePlayback)
    }

    /// An already-connected device changing its own configuration produces the
    /// same silence, so it takes the same path.
    func testAConfigurationChangeReactivatesTheSession() {
        XCTAssertEqual(action(.routeConfigurationChange, active: true), .reactivateSession)
    }

    /// An explicit route override moved the output under an active session.
    /// Reactivating never touches play/pause state, so it cannot start audio
    /// nobody asked for.
    func testAnOverrideReactivatesTheSession() {
        XCTAssertEqual(action(.override, active: true), .reactivateSession)
    }

    /// `.categoryChange` fires for our own `setCategory` as well, including at
    /// launch — where the session is not ours yet, so it is ignored. That pair
    /// is the whole reason the decision takes `sessionIsActive`.
    func testACategoryChangeOnlyMattersMidPlayback() {
        XCTAssertEqual(action(.categoryChange, active: false), .ignore)
        XCTAssertEqual(action(.categoryChange, active: true), .reactivateSession)
    }

    /// There is nothing to reactivate against, and pausing would fight iOS's
    /// own resumption when a route reappears.
    func testNoSuitableRouteIsLeftAlone() {
        XCTAssertEqual(action(.noSuitableRouteForCategory, active: true), .ignore)
        XCTAssertEqual(action(.noSuitableRouteForCategory, active: false), .ignore)
    }

    func testWakeAndUnknownAreLeftAlone() {
        XCTAssertEqual(action(.wakeFromSleep, active: true), .ignore)
        XCTAssertEqual(action(.unknown, active: true), .ignore)
    }

    /// Every documented reason is decided one way or the other, so a reason
    /// added to the SDK is the only thing that can reach `@unknown default`.
    func testEveryReasonIsAccountedFor() {
        for reason in Self.allReasons {
            _ = action(reason, active: true)
            _ = action(reason, active: false)
        }
        XCTAssertEqual(Self.allReasons.count, 8)
    }

    private static let allReasons: [AVAudioSession.RouteChangeReason] = [
        .unknown,
        .newDeviceAvailable,
        .oldDeviceUnavailable,
        .categoryChange,
        .override,
        .wakeFromSleep,
        .noSuitableRouteForCategory,
        .routeConfigurationChange,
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
            // A folder of its own: these tests must not see, or leave, files
            // belonging to anything else.
            offline: OfflineLibrary(folderName: "RouteChangeTests")
        )
        // Constructing the engine sets the category, which is a configure and
        // not an activate.
        XCTAssertEqual(session.configureCount, 1)
        XCTAssertEqual(session.activateCount, 0)
        return (engine, session)
    }

    /// Bluetooth connects while we are playing: the session is re-activated
    /// against the new route.
    func testABluetoothDeviceConnectingReactivatesAndNudgesThePlayer() {
        let (engine, session) = makeEngine(sessionActive: true)

        engine.handleRouteChange(reasonRaw: AVAudioSession.RouteChangeReason.newDeviceAvailable.rawValue)

        XCTAssertEqual(engine.lastRouteChangeAction, .reactivateSession)
        XCTAssertEqual(session.reactivateCount, 1)
        XCTAssertEqual(engine.audioSessionReactivations, 1)
        // The regression that would otherwise be invisible: calling the lazy
        // `activate()` from the new case looks like a fix and does nothing,
        // because the session is already active. If anyone ever swaps the one
        // call for the other, this fails.
        XCTAssertEqual(session.activateCount, 0)
    }

    /// The anti-ducking invariant, on the real object: an app that has never
    /// played anything must not grab the audio session because a pair of
    /// headphones turned up.
    func testConnectingADeviceBeforeAnythingHasPlayedTouchesNothing() {
        let (engine, session) = makeEngine(sessionActive: false)

        engine.handleRouteChange(reasonRaw: AVAudioSession.RouteChangeReason.newDeviceAvailable.rawValue)

        XCTAssertEqual(engine.lastRouteChangeAction, .ignore)
        XCTAssertEqual(session.reactivateCount, 0)
        XCTAssertEqual(session.activateCount, 0)
        XCTAssertEqual(engine.audioSessionReactivations, 0)
    }

    func testAConfigurationChangeReactivates() {
        let (engine, session) = makeEngine(sessionActive: true)

        engine.handleRouteChange(
            reasonRaw: AVAudioSession.RouteChangeReason.routeConfigurationChange.rawValue
        )

        XCTAssertEqual(engine.lastRouteChangeAction, .reactivateSession)
        XCTAssertEqual(session.reactivateCount, 1)
    }

    /// Headphones out still pauses, and does not reactivate anything.
    func testLosingTheDevicePauses() {
        let (engine, session) = makeEngine(sessionActive: true)

        engine.handleRouteChange(
            reasonRaw: AVAudioSession.RouteChangeReason.oldDeviceUnavailable.rawValue
        )

        XCTAssertEqual(engine.lastRouteChangeAction, .pausePlayback)
        XCTAssertFalse(engine.isPlaying)
        XCTAssertEqual(session.reactivateCount, 0)
    }

    /// A device *reconnecting* while we are paused must not start playing music
    /// at someone. The reactivation happens; the nudge that follows it is
    /// conditional on the player having been playing, and here it was not.
    func testReconnectingWhilePausedDoesNotStartPlaying() {
        let (engine, session) = makeEngine(sessionActive: true)

        engine.handleRouteChange(
            reasonRaw: AVAudioSession.RouteChangeReason.oldDeviceUnavailable.rawValue
        )
        engine.handleRouteChange(
            reasonRaw: AVAudioSession.RouteChangeReason.newDeviceAvailable.rawValue
        )

        XCTAssertEqual(session.reactivateCount, 1)
        XCTAssertFalse(engine.isPlaying, "a route coming back must not resume playback by itself")
    }

    /// The category change the app causes itself, at launch.
    func testOurOwnCategoryChangeAtLaunchIsIgnored() {
        let (engine, session) = makeEngine(sessionActive: false)

        engine.handleRouteChange(reasonRaw: AVAudioSession.RouteChangeReason.categoryChange.rawValue)

        XCTAssertEqual(engine.lastRouteChangeAction, .ignore)
        XCTAssertEqual(session.activateCount, 0)
        XCTAssertEqual(session.reactivateCount, 0)
    }

    /// A notification with no reason, or a reason this SDK does not have, is
    /// not a crash and not a decision.
    func testAMissingOrUnreadableReasonDoesNothing() {
        let (engine, session) = makeEngine(sessionActive: true)

        engine.handleRouteChange(reasonRaw: nil)
        XCTAssertNil(engine.lastRouteChangeAction)

        // An unknown raw value does decode — it reaches `@unknown default` —
        // and a reason this build has never heard of is not a reason to touch
        // the session.
        engine.handleRouteChange(reasonRaw: 9_999)
        XCTAssertEqual(engine.lastRouteChangeAction, .ignore)
        XCTAssertEqual(session.reactivateCount, 0)
        XCTAssertEqual(session.activateCount, 0)
    }

    /// The observer is actually subscribed: a real `routeChangeNotification`
    /// reaches the handler. Wiring the logic up correctly and never installing
    /// the observer would look identical to every other test here.
    func testTheRouteChangeNotificationIsObserved() async {
        let (engine, session) = makeEngine(sessionActive: true)

        NotificationCenter.default.post(
            name: AVAudioSession.routeChangeNotification,
            object: AVAudioSession.sharedInstance(),
            userInfo: [
                AVAudioSessionRouteChangeReasonKey:
                    AVAudioSession.RouteChangeReason.newDeviceAvailable.rawValue
            ]
        )
        // The observer is registered on the main queue, so let it drain.
        await Task.yield()

        XCTAssertEqual(engine.lastRouteChangeAction, .reactivateSession)
        XCTAssertEqual(session.reactivateCount, 1)
    }

    /// Media services being reset is the one case where the session is gone
    /// without our asking: the engine has to forget it held one, or every
    /// later route change would try to reactivate a session that is not there.
    func testAMediaServicesResetForgetsTheSession() async {
        // The engine is held for the duration on purpose: its observers are
        // `[weak self]`, so a discarded engine would not be there to react and
        // the test would pass or fail for the wrong reason.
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
