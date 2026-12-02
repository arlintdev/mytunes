package httpapi

import (
	"crypto/subtle"
	"math"
	"net/http"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// The loudness analyser's two endpoints (docs/API.md §11).
//
// These exist because myTunes cannot measure loudness itself. The server image
// is `FROM scratch` — a static Go binary with no ffmpeg, no Python and no
// shell — and EBU R128 integrated loudness means decoding every sample of
// every file. Putting a decoder into the server to compute a number that never
// changes would trade the whole hardening posture for a batch job, so the job
// runs outside and reports back, exactly as providers do.
//
// The analyser is a worker, not a user: it has no account, no library and no
// view of anyone's data. It authenticates with a shared key, which is why
// these are the only two endpoints that accept one, and why both are
// registered only when that key is configured.

// requireWorker gates the analyser endpoints on the shared worker key.
//
// Constant-time comparison, because this runs on an unauthenticated path and a
// byte-by-byte early return would leak the key's prefix to anything that can
// time a request. An empty configured key rejects everything rather than
// accepting everything — the mistake that makes a missing credential into an
// open door is worth closing explicitly even though the routes are not
// registered in that case.
func (s *Server) requireWorker(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := ""
		if s.Config != nil {
			want = s.Config.WorkerKey
		}
		got := r.Header.Get("X-Worker-Key")
		if want == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			apierr.Write(w, r, apierr.Unauthorized("a valid worker key is required"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// handleLoudnessPending lists files the analyser has not measured.
//
// Paths go out as the *server* sees them. The analyser mounts the same library
// and is expected to see it at the same path, which is the same assumption the
// providers' `destination` already makes.
func (s *Server) handleLoudnessPending(w http.ResponseWriter, r *http.Request) error {
	limit, err := queryInt(r, "limit", 100)
	if err != nil {
		return err
	}

	jobs, err := s.Store.PendingLoudness(r.Context(), limit)
	if err != nil {
		return apierr.Internal(err, "listing unanalysed tracks failed")
	}
	analysed, total, err := s.Store.LoudnessCoverage(r.Context())
	if err != nil {
		return apierr.Internal(err, "counting analysed tracks failed")
	}

	return writeJSON(w, http.StatusOK, map[string]any{
		"pending":     jobs,
		"analysed":    analysed,
		"total":       total,
		"target_lufs": s.loudnessTarget(),
	})
}

// handleLoudnessResults records a batch of measurements.
//
// Measurements are validated here rather than trusted, because a wrong one is
// worse than a missing one: a bad figure becomes a gain, and a gain becomes
// someone's headphones at the wrong volume. ffmpeg reports silence as a large
// negative number and reports nothing at all when a decode fails, so both
// shapes have to be rejected at the door.
func (s *Server) handleLoudnessResults(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Results []store.LoudnessResult `json:"results"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if len(body.Results) == 0 {
		return apierr.BadRequest("results must contain at least one measurement")
	}
	if len(body.Results) > 500 {
		return apierr.BadRequest("at most 500 measurements per request")
	}

	kept := make([]store.LoudnessResult, 0, len(body.Results))
	for _, res := range body.Results {
		if res.Path == "" {
			return apierr.BadRequest("every measurement needs a path")
		}
		if !usableLoudness(res.LUFS) || !usablePeak(res.PeakDBTP) {
			// Not an error: the analyser is reporting honestly about a file it
			// could not measure, and failing the whole batch for one bad file
			// would stall the queue behind it. Skipping leaves the file in the
			// pending list, which is where an unmeasured file belongs.
			s.log.InfoContext(r.Context(), "discarding an unusable loudness measurement",
				"path", res.Path, "lufs", res.LUFS, "peak_dbtp", res.PeakDBTP)
			continue
		}
		kept = append(kept, res)
	}

	n, err := s.Store.SetLoudness(r.Context(), kept)
	if err != nil {
		return apierr.Internal(err, "storing loudness measurements failed")
	}
	s.log.InfoContext(r.Context(), "stored loudness measurements",
		"stored", n, "submitted", len(body.Results))

	return writeJSON(w, http.StatusOK, map[string]any{
		"stored":   n,
		"rejected": len(body.Results) - n,
	})
}

// usableLoudness accepts the range a real master can occupy.
//
// Above 0 LUFS is not physically meaningful for a programme measurement, and
// below -60 is either digital silence or a decode that produced nothing.
func usableLoudness(lufs float64) bool {
	if math.IsNaN(lufs) || math.IsInf(lufs, 0) {
		return false
	}
	return lufs > -60 && lufs <= 0
}

// usablePeak accepts a true-peak figure in dBTP.
//
// Slightly above 0 is allowed and real: an intersample peak in a lossy file
// genuinely measures above full scale, and that is exactly the case the gain
// clamp exists to handle.
func usablePeak(peak float64) bool {
	if math.IsNaN(peak) || math.IsInf(peak, 0) {
		return false
	}
	return peak > -120 && peak < 12
}

func (s *Server) loudnessTarget() float64 {
	if s.Config != nil && s.Config.LoudnessTargetLUFS != 0 {
		return s.Config.LoudnessTargetLUFS
	}
	return 0
}
