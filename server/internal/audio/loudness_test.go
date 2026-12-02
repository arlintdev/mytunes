package audio

import (
	"math"
	"testing"
)

func TestGain(t *testing.T) {
	cases := []struct {
		name       string
		lufs, peak float64
		target     float64
		want       float64
	}{
		{name: "quiet track is raised", lufs: -20, peak: -8, target: -14, want: 6},
		{name: "loud track is lowered", lufs: -8, peak: -1, target: -14, want: -6},
		{name: "already at target", lufs: -14, peak: -2, target: -14, want: 0},

		// The clamp that matters: a quiet master that still peaks near full
		// scale cannot be raised the full way without clipping on decode.
		{name: "peak limits the boost", lufs: -20, peak: -2, target: -14, want: 1},
		{name: "peak at ceiling allows none", lufs: -20, peak: -1, target: -14, want: 0},
		{name: "peak over ceiling forces a cut", lufs: -20, peak: 0, target: -14, want: -1},

		// A cut is never blocked by the peak: lowering cannot clip.
		{name: "cut ignores headroom", lufs: -5, peak: 0, target: -14, want: -9},

		{name: "boost is capped", lufs: -40, peak: -40, target: -14, want: 12},
		{name: "cut is capped", lufs: -1, peak: -30, target: -14, want: -12},

		// Unmeasurable inputs yield no change rather than a huge one.
		{name: "silence", lufs: -70, peak: -70, target: -14, want: 0},
		{name: "positive lufs", lufs: 3, peak: 0, target: -14, want: 0},
		{name: "negative infinity", lufs: math.Inf(-1), peak: -10, target: -14, want: 0},
		{name: "nan", lufs: math.NaN(), peak: -10, target: -14, want: 0},

		{name: "unknown peak still boosts", lufs: -24, peak: 0, target: -14, want: -1},
		{name: "zero target falls back to default", lufs: -20, peak: -20, target: 0, want: 6},

		{name: "rounded to a tenth", lufs: -17.77, peak: -20, target: -14, want: 3.8},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Gain(c.lufs, c.peak, c.target)
			if math.Abs(got-c.want) > 1e-9 {
				t.Errorf("Gain(%v, %v, %v) = %v, want %v", c.lufs, c.peak, c.target, got, c.want)
			}
		})
	}
}

// Whatever the inputs, the result must never let a track clip. This is the one
// property worth asserting over a range rather than at points: the table above
// can only cover the cases I thought of.
func TestGainNeverClips(t *testing.T) {
	for lufs := -59.0; lufs < 0; lufs += 0.5 {
		for peak := -30.0; peak <= 0; peak += 0.5 {
			g := Gain(lufs, peak, DefaultTargetLUFS)
			if resulting := peak + g; resulting > maxTruePeakDBTP+1e-9 {
				t.Fatalf("lufs=%v peak=%v gain=%v leaves peak at %v dBTP", lufs, peak, g, resulting)
			}
		}
	}
}

func TestLinearGain(t *testing.T) {
	if got := LinearGain(0); math.Abs(got-1) > 1e-9 {
		t.Errorf("LinearGain(0) = %v, want 1", got)
	}
	// +6 dB is a shade over double amplitude.
	if got := LinearGain(6); math.Abs(got-1.9953) > 1e-3 {
		t.Errorf("LinearGain(6) = %v, want ~1.995", got)
	}
	if got := LinearGain(-6); math.Abs(got-0.5012) > 1e-3 {
		t.Errorf("LinearGain(-6) = %v, want ~0.501", got)
	}
}
