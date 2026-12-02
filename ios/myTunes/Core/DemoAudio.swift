//
//  DemoAudio.swift
//  myTunes
//
//  Demo mode has no server, so there is nothing to stream. Rather than hand
//  AVPlayer a dead URL (which would make the whole transport, scrubber and Now
//  Playing plumbing untestable), we synthesise a real audio file per track at
//  exactly the duration the mock metadata claims. Everything downstream —
//  seeking, next/previous, lock screen elapsed time — then behaves exactly as
//  it will against the real backend.
//

import Foundation
import OSLog

private let log = Logger(subsystem: "dev.notdone.mytunes", category: "demo-audio")

actor DemoAudioFactory {
    static let shared = DemoAudioFactory()

    private let sampleRate = 22_050
    private var cache: [Int: URL] = [:]
    private var inFlight: [Int: Task<URL, Error>] = [:]

    private lazy var directory: URL = {
        let dir = FileManager.default.temporaryDirectory.appending(path: "mytunes-demo-audio")
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }()

    /// A playable local WAV for `track`, generated once and reused.
    func url(for track: Track) async throws -> URL {
        if let cached = cache[track.id], FileManager.default.fileExists(atPath: cached.path) {
            return cached
        }
        if let task = inFlight[track.id] { return try await task.value }

        let seconds = min(max(track.durationS, 5), 400)
        let destination = directory.appending(path: "track-\(track.id).wav")
        let rate = sampleRate
        let seed = track.id

        let task = Task<URL, Error>.detached(priority: .userInitiated) {
            let data = Self.makeWAV(seconds: seconds, sampleRate: rate, seed: seed)
            try data.write(to: destination, options: .atomic)
            return destination
        }
        inFlight[track.id] = task
        defer { inFlight[track.id] = nil }
        let url = try await task.value
        cache[track.id] = url
        log.debug("Generated \(seconds)s demo audio for track \(seed)")
        return url
    }

    // MARK: - WAV synthesis

    /// 16-bit mono PCM WAV: a slow four-note arpeggio with a soft envelope, so
    /// demo playback is pleasant rather than a test tone.
    private static func makeWAV(seconds: Int, sampleRate: Int, seed: Int) -> Data {
        let frames = seconds * sampleRate
        // A minor pentatonic-ish set, rotated by the track id so consecutive
        // tracks are distinguishable by ear.
        let scale: [Double] = [220.0, 261.63, 293.66, 329.63, 392.0, 440.0]
        let rotation = seed % scale.count
        let notes = (0..<4).map { scale[(rotation + $0 * 2) % scale.count] }
        let noteFrames = sampleRate * 2  // 2 seconds per note

        var samples = Data(capacity: frames * 2 + 44)
        samples.append(header(frames: frames, sampleRate: sampleRate))

        var pcm = [Int16](repeating: 0, count: frames)
        for i in 0..<frames {
            let noteIndex = (i / noteFrames) % notes.count
            let f = notes[noteIndex]
            let positionInNote = Double(i % noteFrames) / Double(noteFrames)
            // Pluck envelope: quick attack, long decay.
            let envelope = positionInNote < 0.02
                ? positionInNote / 0.02
                : exp(-3.0 * (positionInNote - 0.02))
            let t = Double(i) / Double(sampleRate)
            let fundamental = sin(2 * .pi * f * t)
            let fifth = 0.3 * sin(2 * .pi * f * 1.5 * t)
            let octave = 0.15 * sin(2 * .pi * f * 2 * t)
            let value = (fundamental + fifth + octave) * envelope * 0.22
            pcm[i] = Int16(max(-1, min(1, value)) * 32_000)
        }
        pcm.withUnsafeBufferPointer { buffer in
            samples.append(UnsafeRawPointer(buffer.baseAddress!).assumingMemoryBound(to: UInt8.self),
                           count: buffer.count * 2)
        }
        return samples
    }

    private static func header(frames: Int, sampleRate: Int) -> Data {
        let channels = 1
        let bitsPerSample = 16
        let byteRate = sampleRate * channels * bitsPerSample / 8
        let dataSize = frames * channels * bitsPerSample / 8

        var data = Data()
        func ascii(_ s: String) { data.append(contentsOf: Array(s.utf8)) }
        func u32(_ v: Int) { withUnsafeBytes(of: UInt32(v).littleEndian) { data.append(contentsOf: $0) } }
        func u16(_ v: Int) { withUnsafeBytes(of: UInt16(v).littleEndian) { data.append(contentsOf: $0) } }

        ascii("RIFF"); u32(36 + dataSize); ascii("WAVE")
        ascii("fmt "); u32(16); u16(1); u16(channels)
        u32(sampleRate); u32(byteRate); u16(channels * bitsPerSample / 8); u16(bitsPerSample)
        ascii("data"); u32(dataSize)
        return data
    }
}
