package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/config"
)

// fakeVideoSidecar is the mytunes-ytdl API as far as music videos use it: a
// search that answers with one official video per song, and jobs that file
// the video at once.
type fakeVideoSidecar struct {
	t         *testing.T
	musicDir  string
	mu        sync.Mutex
	jobs      map[string]string // job id -> video id
	started   []string
	forgetAll bool
}

// videoBytes is the content every fake video is filed with: big enough that
// a Range request has somewhere to land.
var videoBytes = bytes.Repeat([]byte("mp4!"), 50_000)

func (f *fakeVideoSidecar) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/search":
		if r.URL.Query().Get("kind") != "videos" {
			f.t.Errorf("search kind = %q, want videos", r.URL.Query().Get("kind"))
		}
		q := r.URL.Query().Get("q")
		results := []map[string]any{}
		if strings.Contains(q, "15 Step") {
			results = append(results,
				map[string]any{"id": "lyricLyric1", "title": "Radiohead - 15 Step (Lyrics)", "channel": "Lyric Fan", "duration": 238},
				map[string]any{"id": "fifteenStep", "title": "Radiohead - 15 Step (Official Video)", "channel": "Radiohead", "duration": 240},
			)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	case r.Method == http.MethodPost && r.URL.Path == "/jobs":
		var body struct {
			Kind    string `json:"kind"`
			VideoID string `json:"video_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Kind != "video" {
			f.t.Errorf("job kind = %q, want video", body.Kind)
		}
		dir := filepath.Join(f.musicDir, ".mytunes-video")
		_ = os.MkdirAll(dir, 0o755)
		if err := os.WriteFile(filepath.Join(dir, body.VideoID+".mp4"), videoBytes, 0o644); err != nil {
			f.t.Errorf("writing the fake video: %v", err)
		}
		id := fmt.Sprintf("job-%d", len(f.jobs)+1)
		f.jobs[id] = body.VideoID
		f.started = append(f.started, body.VideoID)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "state": "queued"})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/jobs/"):
		vid, ok := f.jobs[strings.TrimPrefix(r.URL.Path, "/jobs/")]
		if !ok || f.forgetAll {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "no such job"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": "done", "path": ".mytunes-video/" + vid + ".mp4",
			"video": map[string]any{"width": 1920, "height": 1080, "duration": 240},
		})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newVideoEnv(t *testing.T) (*env, *fakeVideoSidecar) {
	fake := &fakeVideoSidecar{t: t, jobs: map[string]string{}}
	side := httptest.NewServer(fake)
	t.Cleanup(side.Close)
	e := newEnv(t, func(c *config.Config) {
		c.YTDLURL = side.URL
		c.Videos = true
		c.VideoMaxHeight = 1080
	})
	fake.musicDir = e.musicDir
	return e, fake
}

type trackWithVideo struct {
	ID    int64 `json:"id"`
	Title string
	Video *struct {
		Status    string   `json:"status"`
		Progress  *float64 `json:"progress"`
		StreamURL string   `json:"stream_url"`
		Width     int      `json:"width"`
		Height    int      `json:"height"`
		Error     string   `json:"error"`
	} `json:"video"`
}

func (e *env) albumTracksWithVideo(token string) map[string]trackWithVideo {
	e.t.Helper()
	var body struct {
		Tracks []trackWithVideo `json:"tracks"`
	}
	e.do("GET", fmt.Sprintf("/api/v1/library/albums/%d", e.albumID), token, nil).expect(http.StatusOK).JSON(&body)
	out := map[string]trackWithVideo{}
	for _, tr := range body.Tracks {
		out[tr.Title] = tr
	}
	return out
}

func TestMusicVideos(t *testing.T) {
	e, fake := newVideoEnv(t)
	admin := e.admin()
	tok := admin.AccessToken
	ctx := context.Background()

	var prov struct {
		Videos bool `json:"videos"`
	}
	e.do("GET", "/api/v1/providers", tok, nil).expect(http.StatusOK).JSON(&prov)
	if !prov.Videos {
		t.Fatal("providers says videos are off with the sidecar configured")
	}

	// Nothing asked for yet: no video object at all.
	if v := e.albumTracksWithVideo(tok)["15 Step"].Video; v != nil {
		t.Fatalf("video before anyone asked = %+v, want none", v)
	}

	step := e.trackIDs[0]
	var resp struct {
		Video struct {
			Status string `json:"status"`
		} `json:"video"`
	}
	e.do("POST", fmt.Sprintf("/api/v1/library/tracks/%d/video", step), tok, nil).
		expect(http.StatusAccepted).JSON(&resp)
	if resp.Video.Status != "searching" {
		t.Fatalf("status after asking = %q, want searching", resp.Video.Status)
	}
	// Asking again while it is under way changes nothing.
	e.do("POST", fmt.Sprintf("/api/v1/library/tracks/%d/video", step), tok, nil).expect(http.StatusOK)

	// One pass searches and starts the job; the next finds it done.
	e.videos.Step(ctx)
	e.videos.Step(ctx)

	got := e.albumTracksWithVideo(tok)["15 Step"]
	if got.Video == nil || got.Video.Status != "available" {
		t.Fatalf("video = %+v, want available", got.Video)
	}
	if want := fmt.Sprintf("/api/v1/tracks/%d/video", step); got.Video.StreamURL != want {
		t.Errorf("stream_url = %q, want %q", got.Video.StreamURL, want)
	}
	if got.Video.Width != 1920 || got.Video.Height != 1080 {
		t.Errorf("size = %dx%d, want 1920x1080", got.Video.Width, got.Video.Height)
	}
	if len(fake.started) != 1 || fake.started[0] != "fifteenStep" {
		t.Errorf("fetched %v, want the official video and not the lyric video", fake.started)
	}

	t.Run("streams with ranges, on a stream token", func(t *testing.T) {
		s := e.sub(t)
		st := s.streamToken(tok)
		r := s.do("GET", fmt.Sprintf("/api/v1/tracks/%d/video?token=%s", step, st), "", nil,
			[2]string{"Range", "bytes=100-199"}).expect(http.StatusPartialContent)
		if ct := r.Header.Get("Content-Type"); ct != "video/mp4" {
			t.Errorf("Content-Type = %q, want video/mp4", ct)
		}
		if !bytes.Equal(r.Body, videoBytes[100:200]) {
			t.Errorf("range body is not bytes 100-199 of the video")
		}
		s.do("HEAD", fmt.Sprintf("/api/v1/tracks/%d/video?token=%s", step, st), "", nil).expect(http.StatusOK)
		// A song with no video is a 404, not an empty 200.
		s.do("GET", fmt.Sprintf("/api/v1/tracks/%d/video?token=%s", e.trackIDs[1], st), "", nil).
			expect(http.StatusNotFound)
	})

	t.Run("a song with no official video says so", func(t *testing.T) {
		s := e.sub(t)
		s.do("POST", fmt.Sprintf("/api/v1/library/albums/%d/videos", e.albumID), tok, nil).expect(http.StatusAccepted)
		s.videos.Step(ctx)
		v := s.albumTracksWithVideo(tok)["Bodysnatchers"].Video
		if v == nil || v.Status != "not_found" || v.Error == "" {
			t.Fatalf("Bodysnatchers video = %+v, want not_found with a reason", v)
		}
		// The album request left the available one alone.
		if v := s.albumTracksWithVideo(tok)["15 Step"].Video; v == nil || v.Status != "available" {
			t.Fatalf("15 Step video after the album request = %+v, want still available", v)
		}
	})

	t.Run("a child can watch but not ask", func(t *testing.T) {
		s := e.sub(t)
		kid := s.createAccount(admin, map[string]any{
			"username": "kiddo", "display_name": "Kiddo", "password": "a-kids-test-password", "role": "child",
		})
		s.share(admin, kid.ID, "album", e.albumID)
		k := s.login("kiddo", "a-kids-test-password")
		var kp struct {
			Videos bool `json:"videos"`
		}
		s.do("GET", "/api/v1/providers", k.AccessToken, nil).expect(http.StatusOK).JSON(&kp)
		if kp.Videos {
			t.Error("providers offers videos to a child")
		}
		s.do("POST", fmt.Sprintf("/api/v1/library/tracks/%d/video", e.trackIDs[1]), k.AccessToken, nil).
			expectError(http.StatusForbidden, "forbidden")
		if v := s.albumTracksWithVideo(k.AccessToken)["15 Step"].Video; v == nil || v.StreamURL == "" {
			t.Errorf("child's view of the video = %+v, want it playable", v)
		}
	})

	t.Run("removing the video keeps the song and trashes the file", func(t *testing.T) {
		s := e.sub(t)
		file := filepath.Join(s.musicDir, ".mytunes-video", "fifteenStep.mp4")
		s.do("DELETE", fmt.Sprintf("/api/v1/library/tracks/%d/video", step), tok, nil).expect(http.StatusNoContent)
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("video file still in the library after removal (err %v)", err)
		}
		if v := s.albumTracksWithVideo(tok)["15 Step"].Video; v != nil {
			t.Errorf("video after removal = %+v, want none", v)
		}
		s.do("DELETE", fmt.Sprintf("/api/v1/library/tracks/%d/video", step), tok, nil).expect(http.StatusNotFound)
	})
}

func TestMusicVideoGoesWithItsSong(t *testing.T) {
	e, _ := newVideoEnv(t)
	tok := e.admin().AccessToken
	ctx := context.Background()
	step := e.trackIDs[0]

	e.do("POST", fmt.Sprintf("/api/v1/library/tracks/%d/video", step), tok, nil).expect(http.StatusAccepted)
	e.videos.Step(ctx)
	e.videos.Step(ctx)
	file := filepath.Join(e.musicDir, ".mytunes-video", "fifteenStep.mp4")
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("video not filed: %v", err)
	}

	e.do("DELETE", fmt.Sprintf("/api/v1/library/tracks/%d", step), tok, nil).expect(http.StatusNoContent)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("deleting the song left its video in the library (err %v)", err)
	}

	// A rescan must not index the video folder as music.
	if _, err := e.scanner.Scan(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestMusicVideoSurvivesALostJob(t *testing.T) {
	e, fake := newVideoEnv(t)
	tok := e.admin().AccessToken
	ctx := context.Background()
	step := e.trackIDs[0]

	e.do("POST", fmt.Sprintf("/api/v1/library/tracks/%d/video", step), tok, nil).expect(http.StatusAccepted)
	e.videos.Step(ctx)
	// The sidecar restarts and forgets its jobs — but the file reached disk.
	fake.mu.Lock()
	fake.forgetAll = true
	fake.mu.Unlock()
	e.videos.Step(ctx)

	if v := e.albumTracksWithVideo(tok)["15 Step"].Video; v == nil || v.Status != "available" {
		t.Fatalf("video after a lost job = %+v, want available from the file on disk", v)
	}
	if len(fake.started) != 1 {
		t.Errorf("started %d jobs, want 1: the file on disk should not be fetched again", len(fake.started))
	}
}

func TestMusicVideosOffWithoutTheSidecar(t *testing.T) {
	e := newEnv(t)
	tok := e.admin().AccessToken
	var prov struct {
		Videos bool `json:"videos"`
	}
	e.do("GET", "/api/v1/providers", tok, nil).expect(http.StatusOK).JSON(&prov)
	if prov.Videos {
		t.Error("providers says videos are on with no sidecar")
	}
	e.do("POST", fmt.Sprintf("/api/v1/library/tracks/%d/video", e.trackIDs[0]), tok, nil).expect(http.StatusNotFound)
}
