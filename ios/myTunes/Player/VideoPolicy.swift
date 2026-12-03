//
//  VideoPolicy.swift
//  myTunes
//
//  Whether a music video may play right now: the person's setting, and the
//  network the device is on (docs/API.md §18.4).
//

import Foundation
import Network
import Observation

/// Settings › Music Videos, and the network it is judged against.
///
/// A music video is 60 to 120 MB where its song is a few, so the default is
/// the one every big streaming service ships: videos on Wi-Fi, audio on
/// cellular. "Wi-Fi" means what the person would mean by it, not the radio:
/// a phone hotspot is Wi-Fi to the radio and cellular to the bill, so a
/// network the system calls expensive counts as cellular, and so does one in
/// Low Data Mode, which is the person saying out loud that data matters.
@MainActor
@Observable
final class VideoPolicy {
    enum Setting: String, CaseIterable, Identifiable, Sendable {
        case wifiOnly
        case always
        case off

        var id: String { rawValue }

        var label: String {
            switch self {
            case .wifiOnly: "Wi-Fi Only"
            case .always: "Wi-Fi and Cellular"
            case .off: "Off"
            }
        }
    }

    var setting: Setting {
        didSet {
            UserDefaults.standard.set(setting.rawValue, forKey: Self.settingKey)
            recompute()
        }
    }

    /// Whether a video may play on the network the device is on now.
    private(set) var allowed = false

    /// True when the only thing standing between the person and a video is
    /// the network: the setting is Wi-Fi Only and this is not Wi-Fi. Now
    /// Playing says so, rather than leaving a missing video unexplained.
    private(set) var blockedByNetwork = false

    /// Called whenever `allowed` changes.
    var onChange: ((Bool) -> Void)?

    private var path: NetworkFacts?
    private let monitor = NWPathMonitor()

    private static let settingKey = "MusicVideosSetting"

    init() {
        setting = UserDefaults.standard.string(forKey: Self.settingKey)
            .flatMap(Setting.init(rawValue:)) ?? .wifiOnly
        monitor.pathUpdateHandler = { [weak self] path in
            let facts = NetworkFacts(path)
            Task { @MainActor in self?.update(facts) }
        }
        monitor.start(queue: DispatchQueue(label: "dev.notdone.mytunes.video-policy"))
    }

    isolated deinit {
        monitor.cancel()
    }

    private func update(_ facts: NetworkFacts) {
        path = facts
        recompute()
    }

    private func recompute() {
        let was = allowed
        allowed = Self.allows(setting: setting, network: path)
        blockedByNetwork = setting == .wifiOnly && !allowed && path?.connected == true
        if allowed != was { onChange?(allowed) }
    }

    /// The rule itself, separate from the monitor so it can be tested.
    nonisolated static func allows(setting: Setting, network: NetworkFacts?) -> Bool {
        guard let network, network.connected else { return false }
        switch setting {
        case .off:
            return false
        case .always:
            return true
        case .wifiOnly:
            return network.unmetered && !network.expensive && !network.constrained
        }
    }
}

/// The parts of a network path the policy reads, copied out so they can
/// cross from the monitor's queue to the main actor.
struct NetworkFacts: Sendable, Equatable {
    var connected: Bool
    /// Wi-Fi or a cable.
    var unmetered: Bool
    /// The system's own word for cellular and for a phone's hotspot.
    var expensive: Bool
    /// Low Data Mode.
    var constrained: Bool

    init(connected: Bool, unmetered: Bool, expensive: Bool, constrained: Bool) {
        self.connected = connected
        self.unmetered = unmetered
        self.expensive = expensive
        self.constrained = constrained
    }

    init(_ path: NWPath) {
        connected = path.status == .satisfied
        unmetered = path.usesInterfaceType(.wifi) || path.usesInterfaceType(.wiredEthernet)
        expensive = path.isExpensive
        constrained = path.isConstrained
    }
}
