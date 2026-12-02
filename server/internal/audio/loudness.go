package audio

import "math"

// DefaultTargetLUFS is the loudness every track is normalised towards.
//
// -14 LUFS, which is what streaming services converged on (Spotify, YouTube
// and Tidal all sit at -14; Apple Music is a shade quieter at -16). The number
// matters less than having one: the point of normalisation is that two tracks
// in a row are the same loudness, not that they hit some absolute figure.
//
// It is deliberately not -23 LUFS (EBU R128 broadcast). Broadcast has headroom
// to spare and an audience that will not reach for the volume knob; a phone on
// a noisy bus has neither, and -23 would leave most of the library sounding
// too quiet to use.
const DefaultTargetLUFS = -14.0

// maxTruePeakDBTP is the ceiling a normalised track may reach.
//
// -1 dBTP rather than 0: lossy codecs reconstruct a waveform that can overshoot
// the samples they were encoded from, so a file that peaks at exactly 0 dBFS on
// disk will clip on decode. One decibel of headroom is the usual allowance and
// costs a decibel of loudness on the handful of tracks that need it.
const maxTruePeakDBTP = -1.0

// gainLimitDB bounds how far a track may be moved in either direction.
//
// Without a limit, a measurement taken from a nearly silent file — a long
// ambient intro, a mis-tagged fragment, a failed download that produced two
// seconds of nothing — asks for 40 dB of boost, and applying it would be
// genuinely dangerous to someone wearing headphones. The clamp makes a bad
// measurement sound wrong rather than harmful.
const gainLimitDB = 12.0

// Gain returns the adjustment in decibels that brings a track measured at
// `lufs` to `targetLUFS`, clamped so that applying it cannot clip and cannot
// exceed ±gainLimitDB.
//
// `peakDBTP` is the measured true peak in dBTP. Pass 0 when it is unknown,
// which costs the loudest tracks a little gain and is the safe direction to be
// wrong in.
//
// A track already at the target gets 0, so storing the result is harmless even
// when nothing needs to change.
func Gain(lufs, peakDBTP, targetLUFS float64) float64 {
	if targetLUFS == 0 {
		targetLUFS = DefaultTargetLUFS
	}
	// A measurement of -inf (true digital silence) or a NaN from a failed
	// analysis must not become a gain. ffmpeg reports silence as -70 or -91
	// LUFS depending on the filter, and either one is well past anything a
	// real master reaches, so treat the whole region as unmeasurable.
	if math.IsNaN(lufs) || math.IsInf(lufs, 0) || lufs <= -60 || lufs > 0 {
		return 0
	}

	gain := targetLUFS - lufs

	// Clipping check first, because it is a hard constraint: whatever the
	// target asks for, the result may not go past the ceiling.
	if !math.IsNaN(peakDBTP) && !math.IsInf(peakDBTP, 0) {
		if headroom := maxTruePeakDBTP - peakDBTP; gain > headroom {
			gain = headroom
		}
	}

	gain = math.Max(-gainLimitDB, math.Min(gainLimitDB, gain))

	// Round to a tenth of a decibel. Finer than that is below the threshold of
	// audibility and only makes the JSON noisier.
	return math.Round(gain*10) / 10
}

// LinearGain converts a decibel adjustment to the multiplier an audio engine
// wants, for callers that set a volume rather than a gain.
func LinearGain(gainDB float64) float64 {
	return math.Pow(10, gainDB/20)
}
