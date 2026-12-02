//
//  Loudness.swift
//  myTunes
//
//  Volume equalisation on the playback side.
//
//  The server measures each track and hands back `gain_db`, the adjustment
//  that brings it to the loudness target (docs/API.md §11). This is the part
//  that applies it, and the honest version of what it can and cannot do.
//
//  **It attenuates, it does not boost.** `AVPlayer.volume` is a multiplier in
//  0...1, so there is no way to make a track *louder* than the file: a +4 dB
//  gain has nowhere to go. Two options were available and one was taken:
//
//  - Drop everything by a fixed pre-amp — say 6 dB — so boosts have room.
//    That is what ReplayGain pre-amp does and it is strictly more correct. It
//    also means turning the feature on makes the whole app quieter, which is
//    what a user notices first and the reason they turn it off again.
//  - Attenuate only. Loud tracks come down to the target; quiet tracks stay
//    where they are, which is as close to the target as the device allows.
//
//  The second is taken because the complaint this feature exists to fix is
//  "that track came on at twice the volume", and that is entirely a problem of
//  tracks being too loud. A quiet track is a mild annoyance; a loud one at
//  night in headphones is not. Real boost needs AVAudioEngine with an
//  AVAudioUnitEQ for `globalGain`, which would mean rebuilding streaming,
//  range requests and offline playback around a different graph — a large
//  change for the less painful half of the problem.
//
//  So: nothing plays louder than the target, and the jumps go away. The
//  limitation is documented rather than hidden, and `Loudness.gainApplied`
//  reports what was actually done so the UI can say so.
//

import Foundation

enum Loudness {

    /// The volume multiplier for a track, in 0...1.
    ///
    /// `nil` gain — an unanalysed track — plays at full volume, which is what
    /// every track did before this existed. A *positive* gain also plays at
    /// full volume, because there is no headroom above it.
    static func multiplier(forGainDB gainDB: Double?, enabled: Bool) -> Double {
        guard enabled, let gainDB, gainDB.isFinite else { return 1 }
        // Only cuts. See the file comment for why boosts are dropped rather
        // than made room for.
        guard gainDB < 0 else { return 1 }
        // A floor, so a wildly wrong measurement cannot mute a track outright.
        // -24 dB is about a sixteenth of the amplitude: still audible, and
        // obviously wrong rather than silent, which is the failure a user can
        // report instead of one they cannot hear.
        let cut = max(gainDB, -24)
        return pow(10, cut / 20)
    }

    /// What was actually applied, in decibels, for display.
    ///
    /// Differs from the track's `gain_db` whenever the gain was a boost, which
    /// is exactly the case worth being able to explain.
    static func gainApplied(forGainDB gainDB: Double?, enabled: Bool) -> Double? {
        guard enabled, let gainDB, gainDB.isFinite else { return nil }
        guard gainDB < 0 else { return 0 }
        return max(gainDB, -24)
    }

    /// A short description of what equalisation did to this track, for
    /// Settings and the now-playing detail. `nil` when there is nothing to say.
    static func describe(gainDB: Double?, enabled: Bool) -> String? {
        guard enabled else { return nil }
        guard let gainDB else { return "Not analysed yet" }
        if gainDB < 0 {
            return String(format: "Turned down %.1f dB", -max(gainDB, -24))
        }
        if gainDB > 0 {
            // Said plainly rather than implied. A user who can see that a
            // track wanted boosting and did not get it understands why it is
            // still the quiet one.
            return String(format: "Quiet by %.1f dB; cannot be boosted", gainDB)
        }
        return "Already at the target"
    }
}
