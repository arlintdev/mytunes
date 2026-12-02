//
//  Handoff.swift
//  myTunes
//
//  Playback handoff: the model types and the device identity.
//
//  See docs/API.md §12 for the contract. The short version is that there is no
//  socket to this device, so everything rides the heartbeat a playing client
//  already sends: the response says whether this device still owns playback,
//  and carries any instruction to take over.
//

import Foundation

#if os(iOS)
import UIKit
#endif

// MARK: - Model

/// One of the user's devices, as the server reports it.
struct PlaybackDevice: Codable, Sendable, Identifiable, Hashable {
    var deviceID: String
    var name: String
    var kind: String

    var trackID: Int?
    /// Already advanced to now by the server when the device was playing, so
    /// taking over lands where the music actually is. See §12.3.
    var positionMS: Int
    var isPlaying: Bool
    var source: String?

    var isActive: Bool
    /// The device has not reported recently enough to be believed. Its
    /// position is the last one it gave, and it is not reported as playing.
    var stale: Bool
    var isThisDevice: Bool
    var lastSeen: Date?

    var id: String { deviceID }

    enum CodingKeys: String, CodingKey {
        case deviceID = "device_id"
        case name = "device_name"
        case kind = "device_kind"
        case trackID = "track_id"
        case positionMS = "position_ms"
        case isPlaying = "is_playing"
        case source
        case isActive = "is_active"
        case stale
        case isThisDevice = "is_this_device"
        case lastSeen = "last_seen"
    }

    init(from decoder: any Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        deviceID = try c.decode(String.self, forKey: .deviceID)
        name = try c.decodeIfPresent(String.self, forKey: .name) ?? "Unknown Device"
        kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? ""
        trackID = try c.decodeIfPresent(Int.self, forKey: .trackID)
        positionMS = try c.decodeIfPresent(Int.self, forKey: .positionMS) ?? 0
        isPlaying = try c.decodeIfPresent(Bool.self, forKey: .isPlaying) ?? false
        source = try c.decodeIfPresent(String.self, forKey: .source)
        isActive = try c.decodeIfPresent(Bool.self, forKey: .isActive) ?? false
        stale = try c.decodeIfPresent(Bool.self, forKey: .stale) ?? false
        isThisDevice = try c.decodeIfPresent(Bool.self, forKey: .isThisDevice) ?? false
        if let raw = try c.decodeIfPresent(String.self, forKey: .lastSeen) {
            // RFC3339 handles both the fractional and plain forms; the server
            // writes fractional seconds here and not everywhere.
            lastSeen = RFC3339.date(from: raw)
        }
    }

    init(
        deviceID: String, name: String, kind: String = "", trackID: Int? = nil,
        positionMS: Int = 0, isPlaying: Bool = false, source: String? = nil,
        isActive: Bool = false, stale: Bool = false, isThisDevice: Bool = false,
        lastSeen: Date? = nil
    ) {
        self.deviceID = deviceID
        self.name = name
        self.kind = kind
        self.trackID = trackID
        self.positionMS = positionMS
        self.isPlaying = isPlaying
        self.source = source
        self.isActive = isActive
        self.stale = stale
        self.isThisDevice = isThisDevice
        self.lastSeen = lastSeen
    }

    /// An SF Symbol for the device.
    ///
    /// The server's `kind` is a free string the client does not interpret
    /// beyond this: an unknown kind gets a generic icon rather than no row, so
    /// a device type invented after this app shipped is still pickable.
    var systemImage: String {
        switch kind.lowercased() {
        case "iphone": "iphone"
        case "ipad": "ipad"
        case "mac", "macos": "laptopcomputer"
        case "watch": "applewatch"
        case "tv", "appletv": "appletv"
        case "speaker", "homepod": "homepod"
        default: "waveform"
        }
    }

    var positionSeconds: Double { Double(positionMS) / 1000 }
}

/// What a device is told to start playing, when playback is sent to it.
struct PlaybackResume: Sendable {
    var track: Track
    var positionMS: Int

    var positionSeconds: Double { Double(positionMS) / 1000 }
}

/// The answer to a heartbeat.
struct PlaybackState: Sendable {
    /// `false` means the user moved the music to another device and this one
    /// should pause. It is the only thing a client must act on to support
    /// handoff at all.
    var isActive: Bool
    var devices: [PlaybackDevice]
    /// The device that owns playback, when it is not this one.
    var activeDevice: PlaybackDevice?
    /// Present once, when this device has just been handed playback.
    var resume: PlaybackResume?
}

/// The result of asking for playback.
struct PlaybackTransfer: Sendable {
    var isActive: Bool
    var track: Track?
    var positionMS: Int

    var positionSeconds: Double { Double(positionMS) / 1000 }
}

// MARK: - This device's identity

enum DeviceIdentity {

    /// A stable id for this installation.
    ///
    /// Generated once and kept in UserDefaults — **not** a hardware
    /// identifier. iOS does not offer one, and it would be the wrong thing
    /// anyway: the contract says a reinstall appearing as a new device is
    /// correct, because its queue and its position really are new.
    static var id: String {
        let key = "PlaybackDeviceID"
        if let existing = UserDefaults.standard.string(forKey: key), !existing.isEmpty {
            return existing
        }
        let fresh = UUID().uuidString
        UserDefaults.standard.set(fresh, forKey: key)
        return fresh
    }

    /// What to call this device in the other devices' lists.
    ///
    /// The user's own device name where the platform gives one, because
    /// "Austin's iPhone" is what they will recognise in a picker. macOS has no
    /// equivalent API that does not require entitlements, so the host name is
    /// used — which is usually what they called the Mac anyway.
    static var name: String {
        #if os(iOS)
        UIDevice.current.name
        #else
        if let host = Host.current().localizedName, !host.isEmpty { return host }
        return ProcessInfo.processInfo.hostName
        #endif
    }

    static var kind: String {
        #if os(macOS)
        "mac"
        #else
        UIDevice.current.userInterfaceIdiom == .pad ? "ipad" : "iphone"
        #endif
    }
}

// MARK: - The heartbeat payload

/// What this device tells the server about itself.
struct PlaybackReport: Encodable, Sendable {
    var deviceID: String = DeviceIdentity.id
    var deviceName: String = DeviceIdentity.name
    var deviceKind: String = DeviceIdentity.kind
    var trackID: Int?
    var positionMS: Int
    var isPlaying: Bool
    var source: String?

    enum CodingKeys: String, CodingKey {
        case deviceID = "device_id"
        case deviceName = "device_name"
        case deviceKind = "device_kind"
        case trackID = "track_id"
        case positionMS = "position_ms"
        case isPlaying = "is_playing"
        case source
    }
}

// MARK: - Alternatives (§13)

/// A provider's other copies of a track the user already has.
struct Alternatives: Sendable {
    /// The track being replaced, echoed back by the server so a sheet can
    /// title itself from the response rather than from what was on screen.
    var track: Track
    /// What was actually searched for. Shown to the user, because a search
    /// that finds nothing useful is much easier to understand when you can
    /// see the words it used.
    var query: String
    var provider: String?
    var results: [SearchResult]
}
