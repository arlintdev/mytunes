// Package ytdltest is an in-memory stand-in for the mytunes-ytdl sidecar.
//
// It exists so the YouTube provider can be tested without yt-dlp, without
// ffmpeg and — above all — without the network. Tests that reach YouTube are
// not tests: they fail when a laptop is offline, when a video is taken down,
// and when YouTube changes its player. Everything this package serves is the
// sidecar's documented API and nothing else, so a test passing against it is
// evidence about the provider, not about YouTube.
package ytdltest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
)

// Video is a seeded catalogue entry.
type Video struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Channel  string `json:"channel"`
	Duration *int   `json:"duration"`
	URL      string `json:"url"`
	Uploaded string `json:"upload_date"`
	Track    string `json:"track"`
	Artist   string `json:"artist"`
	Album    string `json:"album"`
}

// Job is one download as the fake sidecar reports it.
type Job struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Progress *float64 `json:"progress"`
	Detail   string   `json:"detail"`
	Error    string   `json:"error"`
	Path     string   `json:"path"`
}

// Spec is a job request the provider sent, kept so a test can assert on where
// the audio would have been written and how it would have been tagged.
type Spec struct {
	VideoID  string `json:"video_id"`
	Dir      string `json:"dir"`
	Filename string `json:"filename"`
	Tags     struct {
		Artist string `json:"artist"`
		Album  string `json:"album"`
		Title  string `json:"title"`
	} `json:"tags"`
}

// Server is a fake sidecar listening on a local address.
type Server struct {
	*httptest.Server

	mu      sync.Mutex
	videos  []Video
	jobs    map[string]*Job
	specs   map[string]Spec
	nextID  int
	token   string
	down    bool
	failAll int // when non-zero, every endpoint answers with this status

	// Calls counts requests by method and path prefix, so a test can check the
	// provider is not chattier than it claims to be.
	Calls map[string]int
}

// New starts a fake sidecar seeded with videos. Close it with Close.
func New(videos ...Video) *Server {
	s := &Server{
		videos: videos,
		jobs:   make(map[string]*Job),
		specs:  make(map[string]Spec),
		Calls:  make(map[string]int),
	}
	s.Server = httptest.NewServer(http.HandlerFunc(s.route))
	return s
}

// RequireToken makes the fake reject requests without this bearer token.
func (s *Server) RequireToken(tok string) { s.mu.Lock(); s.token = tok; s.mu.Unlock() }

// SetDown makes /healthz report trouble, as a sidecar missing yt-dlp would.
func (s *Server) SetDown(down bool) { s.mu.Lock(); s.down = down; s.mu.Unlock() }

// FailEverything makes every endpoint answer with status, for outage tests.
// Pass 0 to stop.
func (s *Server) FailEverything(status int) { s.mu.Lock(); s.failAll = status; s.mu.Unlock() }

// SetJob overwrites a job's reported state, which is how a test walks a
// download through the lifecycle.
func (s *Server) SetJob(id string, job Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job.ID = id
	s.jobs[id] = &job
}

// Job returns the current state of a job.
func (s *Server) Job(id string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

// Spec returns the job request the provider sent for a job id.
func (s *Server) Spec(id string) (Spec, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp, ok := s.specs[id]
	return sp, ok
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.Calls[r.Method+" "+r.URL.Path]++
	token, fail := s.token, s.failAll
	s.mu.Unlock()

	if fail != 0 {
		writeErr(w, fail, "injected failure")
		return
	}
	if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
		writeErr(w, http.StatusUnauthorized, "bad token")
		return
	}

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/healthz":
		s.handleHealth(w)
	case r.Method == http.MethodGet && r.URL.Path == "/search":
		s.handleSearch(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/videos/"):
		s.handleVideo(w, strings.TrimPrefix(r.URL.Path, "/videos/"))
	case r.Method == http.MethodPost && r.URL.Path == "/jobs":
		s.handleCreateJob(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/jobs/"):
		s.handleJob(w, strings.TrimPrefix(r.URL.Path, "/jobs/"))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/jobs/"):
		s.handleCancel(w, strings.TrimPrefix(r.URL.Path, "/jobs/"))
	default:
		writeErr(w, http.StatusNotFound, "no such endpoint")
	}
}

func (s *Server) handleHealth(w http.ResponseWriter) {
	s.mu.Lock()
	down := s.down
	s.mu.Unlock()
	if down {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "degraded", "yt_dlp": "", "ffmpeg": "", "node": "v22.0.0",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "yt_dlp": "2026.11.01", "ffmpeg": "7.1", "node": "v22.0.0",
	})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 25
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Video, 0, len(s.videos))
	for _, v := range s.videos {
		hay := strings.ToLower(v.Title + " " + v.Channel)
		if q != "" && !strings.Contains(hay, q) {
			continue
		}
		out = append(out, v)
		if len(out) >= limit {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

func (s *Server) handleVideo(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.videos {
		if v.ID == id {
			writeJSON(w, http.StatusOK, v)
			return
		}
	}
	writeErr(w, http.StatusNotFound, "Video unavailable")
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	var spec Spec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeErr(w, http.StatusBadRequest, "bad job body")
		return
	}
	if spec.VideoID == "" || spec.Dir == "" || spec.Filename == "" {
		writeErr(w, http.StatusBadRequest, "video_id, dir and filename are required")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	id := "job-" + strconv.Itoa(s.nextID)
	s.jobs[id] = &Job{ID: id, State: "queued", Detail: "queued"}
	s.specs[id] = spec
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "state": "queued"})
}

func (s *Server) handleJob(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, ok := s.jobs[id]
	if !ok {
		writeErr(w, http.StatusNotFound, "no such job")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleCancel(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, ok := s.jobs[id]
	if !ok {
		writeErr(w, http.StatusNotFound, "no such job")
		return
	}
	job.State = "cancelled"
	job.Progress = nil
	job.Detail = "cancelled"
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
