package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/config"
)

const testWorkerKey = "a-test-worker-key"

func withWorker(c *config.Config) {
	c.WorkerKey = testWorkerKey
	c.LoudnessTargetLUFS = -14
}

func workerHeader() [2]string { return [2]string{"X-Worker-Key", testWorkerKey} }

// The routes exist only when a worker key is configured. A deployment that does
// not run the analyser should have nothing to probe.
func TestLoudnessRoutesAbsentWithoutAKey(t *testing.T) {
	e := newEnv(t)

	e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusNotFound)
	e.do("POST", "/api/v1/loudness", "", map[string]any{"results": []any{}}, workerHeader()).
		expect(http.StatusNotFound)
}

func TestLoudnessRequiresTheWorkerKey(t *testing.T) {
	e := newEnv(t, withWorker)

	t.Run("no key", func(t *testing.T) {
		e.sub(t).do("GET", "/api/v1/loudness/pending", "", nil).expect(http.StatusUnauthorized)
	})

	t.Run("wrong key", func(t *testing.T) {
		e.sub(t).do("GET", "/api/v1/loudness/pending", "", nil,
			[2]string{"X-Worker-Key", "not-the-key"}).expect(http.StatusUnauthorized)
	})

	// A user's access token is not a worker credential and must not be
	// accepted as one: the analyser's endpoints write data that affects every
	// user's playback.
	t.Run("a user access token is not enough", func(t *testing.T) {
		s := e.sub(t).admin()
		e.sub(t).do("GET", "/api/v1/loudness/pending", s.AccessToken, nil).expect(http.StatusUnauthorized)
	})
}

func TestLoudnessPendingListsTheWholeLibraryAtFirst(t *testing.T) {
	e := newEnv(t, withWorker)

	resp := e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusOK)
	var body struct {
		Pending []struct {
			TrackID int64  `json:"track_id"`
			Path    string `json:"path"`
			MTime   string `json:"mtime"`
		} `json:"pending"`
		Analysed   int     `json:"analysed"`
		Total      int     `json:"total"`
		TargetLUFS float64 `json:"target_lufs"`
	}
	resp.JSON(&body)

	if body.Total == 0 {
		t.Fatal("the fixture library should have tracks")
	}
	if len(body.Pending) != body.Total {
		t.Errorf("pending = %d, want all %d tracks", len(body.Pending), body.Total)
	}
	if body.Analysed != 0 {
		t.Errorf("analysed = %d, want 0 before anything is measured", body.Analysed)
	}
	if body.TargetLUFS != -14 {
		t.Errorf("target_lufs = %v, want -14", body.TargetLUFS)
	}
	for _, j := range body.Pending {
		if j.Path == "" || j.TrackID == 0 {
			t.Errorf("incomplete job: %+v", j)
		}
	}
}

// The round trip that matters: measure, store, and see a gain on the track.
func TestLoudnessResultsBecomeAGain(t *testing.T) {
	e := newEnv(t, withWorker)
	s := e.admin()

	// Before: no measurement, so no gain at all — not a gain of zero.
	var before struct {
		Tracks []struct {
			ID     int64    `json:"id"`
			GainDB *float64 `json:"gain_db"`
		} `json:"items"`
	}
	e.do("GET", "/api/v1/library/tracks", s.AccessToken, nil).expect(http.StatusOK).JSON(&before)
	if len(before.Tracks) == 0 {
		t.Fatal("no tracks in the fixture library")
	}
	for _, tr := range before.Tracks {
		if tr.GainDB != nil {
			t.Fatalf("track %d has a gain before analysis: %v", tr.ID, *tr.GainDB)
		}
	}

	// Measure everything the analyser is offered.
	var pending struct {
		Pending []struct {
			Path  string `json:"path"`
			MTime string `json:"mtime"`
		} `json:"pending"`
	}
	e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusOK).JSON(&pending)

	results := make([]map[string]any, 0, len(pending.Pending))
	for _, j := range pending.Pending {
		// -20 LUFS against a -14 target is +6 dB, and a -8 dBTP peak leaves
		// room for all of it.
		results = append(results, map[string]any{
			"path": j.Path, "mtime": j.MTime, "lufs": -20.0, "peak_dbtp": -8.0,
		})
	}
	var stored struct {
		Stored   int `json:"stored"`
		Rejected int `json:"rejected"`
	}
	e.do("POST", "/api/v1/loudness", "", map[string]any{"results": results}, workerHeader()).
		expect(http.StatusOK).JSON(&stored)
	if stored.Stored != len(results) {
		t.Fatalf("stored = %d, want %d", stored.Stored, len(results))
	}

	// After: every track carries the derived gain.
	var after struct {
		Tracks []struct {
			ID           int64    `json:"id"`
			GainDB       *float64 `json:"gain_db"`
			LoudnessLUFS *float64 `json:"loudness_lufs"`
		} `json:"items"`
	}
	e.do("GET", "/api/v1/library/tracks", s.AccessToken, nil).expect(http.StatusOK).JSON(&after)
	for _, tr := range after.Tracks {
		if tr.GainDB == nil {
			t.Fatalf("track %d still has no gain after analysis", tr.ID)
		}
		if *tr.GainDB != 6 {
			t.Errorf("track %d gain = %v, want 6", tr.ID, *tr.GainDB)
		}
		if tr.LoudnessLUFS == nil || *tr.LoudnessLUFS != -20 {
			t.Errorf("track %d loudness = %v, want -20", tr.ID, tr.LoudnessLUFS)
		}
	}

	// And the queue is empty, so the analyser stops re-reading the library.
	var again struct {
		Pending  []any `json:"pending"`
		Analysed int   `json:"analysed"`
		Total    int   `json:"total"`
	}
	e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusOK).JSON(&again)
	if len(again.Pending) != 0 {
		t.Errorf("pending = %d after measuring everything, want 0", len(again.Pending))
	}
	if again.Analysed != again.Total {
		t.Errorf("analysed/total = %d/%d, want equal", again.Analysed, again.Total)
	}
}

// The target is applied on read, so changing it must not require re-analysis.
func TestLoudnessTargetAppliesOnRead(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		withWorker(c)
		c.LoudnessTargetLUFS = -20
	})
	s := e.admin()

	var pending struct {
		Pending []struct {
			Path  string `json:"path"`
			MTime string `json:"mtime"`
		} `json:"pending"`
	}
	e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusOK).JSON(&pending)

	results := []map[string]any{{
		"path": pending.Pending[0].Path, "mtime": pending.Pending[0].MTime,
		"lufs": -26.0, "peak_dbtp": -20.0,
	}}
	e.do("POST", "/api/v1/loudness", "", map[string]any{"results": results}, workerHeader()).
		expect(http.StatusOK)

	var body struct {
		Tracks []struct {
			GainDB *float64 `json:"gain_db"`
		} `json:"items"`
	}
	e.do("GET", "/api/v1/library/tracks", s.AccessToken, nil).expect(http.StatusOK).JSON(&body)

	var found *float64
	for _, tr := range body.Tracks {
		if tr.GainDB != nil {
			found = tr.GainDB
			break
		}
	}
	if found == nil {
		t.Fatal("no track carries a gain")
	}
	// -26 LUFS against a -20 target is +6, and -20 dBTP leaves room.
	if *found != 6 {
		t.Errorf("gain = %v, want 6 for a -20 LUFS target", *found)
	}
}

// A measurement that cannot be right is dropped without failing the batch:
// the analyser reports honestly about files it could not read, and one bad
// file must not stall the queue behind it.
func TestLoudnessRejectsUnusableMeasurements(t *testing.T) {
	e := newEnv(t, withWorker)

	var pending struct {
		Pending []struct {
			Path  string `json:"path"`
			MTime string `json:"mtime"`
		} `json:"pending"`
	}
	e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusOK).JSON(&pending)
	if len(pending.Pending) < 2 {
		t.Skip("needs at least two fixture tracks")
	}
	good, bad := pending.Pending[0], pending.Pending[1]

	body := map[string]any{"results": []map[string]any{
		{"path": good.Path, "mtime": good.MTime, "lufs": -18.0, "peak_dbtp": -4.0},
		// Digital silence: ffmpeg reports this for a file it decoded to
		// nothing, and 40 dB of boost would be dangerous to apply.
		{"path": bad.Path, "mtime": bad.MTime, "lufs": -91.0, "peak_dbtp": -91.0},
	}}
	var out struct {
		Stored   int `json:"stored"`
		Rejected int `json:"rejected"`
	}
	e.do("POST", "/api/v1/loudness", "", body, workerHeader()).expect(http.StatusOK).JSON(&out)
	if out.Stored != 1 || out.Rejected != 1 {
		t.Errorf("stored/rejected = %d/%d, want 1/1", out.Stored, out.Rejected)
	}

	// The rejected file is still pending, which is where an unmeasured file
	// belongs.
	var again struct {
		Pending []struct {
			Path string `json:"path"`
		} `json:"pending"`
	}
	e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusOK).JSON(&again)
	stillThere := false
	for _, j := range again.Pending {
		if j.Path == bad.Path {
			stillThere = true
		}
		if j.Path == good.Path {
			t.Errorf("%s was measured but is still pending", good.Path)
		}
	}
	if !stillThere {
		t.Errorf("%s was rejected but is no longer pending", bad.Path)
	}
}

func TestLoudnessResultsValidation(t *testing.T) {
	e := newEnv(t, withWorker)

	t.Run("empty batch", func(t *testing.T) {
		e.sub(t).do("POST", "/api/v1/loudness", "", map[string]any{"results": []any{}}, workerHeader()).
			expect(http.StatusBadRequest)
	})

	t.Run("missing path", func(t *testing.T) {
		e.sub(t).do("POST", "/api/v1/loudness", "", map[string]any{"results": []map[string]any{
			{"lufs": -14.0, "peak_dbtp": -1.0},
		}}, workerHeader()).expect(http.StatusBadRequest)
	})

	t.Run("not json", func(t *testing.T) {
		e.sub(t).do("POST", "/api/v1/loudness", "", "{nope", workerHeader()).
			expect(http.StatusBadRequest)
	})
}

// A file rewritten in place must be re-analysed: its loudness changed with its
// bytes, and serving the old figure would apply a gain measured from audio
// that no longer exists.
func TestLoudnessInvalidatedWhenTheFileChanges(t *testing.T) {
	e := newEnv(t, withWorker)

	var pending struct {
		Pending []struct {
			Path  string `json:"path"`
			MTime string `json:"mtime"`
		} `json:"pending"`
	}
	e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusOK).JSON(&pending)
	job := pending.Pending[0]

	// Measured against an mtime that is not the file's current one, which is
	// what a stale measurement looks like from the server's side.
	e.do("POST", "/api/v1/loudness", "", map[string]any{"results": []map[string]any{
		{"path": job.Path, "mtime": "1999-01-01T00:00:00Z", "lufs": -18.0, "peak_dbtp": -4.0},
	}}, workerHeader()).expect(http.StatusOK)

	var again struct {
		Pending []struct {
			Path string `json:"path"`
		} `json:"pending"`
	}
	e.do("GET", "/api/v1/loudness/pending", "", nil, workerHeader()).expect(http.StatusOK).JSON(&again)
	for _, j := range again.Pending {
		if j.Path == job.Path {
			return // still pending, which is correct
		}
	}
	t.Errorf("%s was stored against the wrong mtime but is no longer pending", job.Path)
}
