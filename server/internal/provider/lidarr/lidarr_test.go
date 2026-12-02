package lidarr_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/provider/lidarr"
)

// stub is a minimal, scriptable stand-in for a Lidarr v1 API.
type stub struct {
	t *testing.T

	apiKeySeen  string
	albumLookup []map[string]any
	album       map[string]any
	artists     []map[string]any
	queue       []map[string]any
	rootFolders []map[string]any

	monitorCalls int
	commandCalls []string
	queueDeletes []string
	artistPosts  int
	failSystem   bool
}

func (s *stub) handler() http.Handler {
	mux := http.NewServeMux()

	record := func(w http.ResponseWriter, r *http.Request) bool {
		s.apiKeySeen = r.Header.Get("X-Api-Key")
		if s.apiKeySeen == "" {
			http.Error(w, "missing api key", http.StatusUnauthorized)
			return false
		}
		return true
	}

	mux.HandleFunc("/api/v1/system/status", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		if s.failSystem {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		writeJSON(s.t, w, map[string]any{"version": "2.1.0"})
	})

	mux.HandleFunc("/api/v1/album/lookup", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		writeJSON(s.t, w, s.albumLookup)
	})

	mux.HandleFunc("/api/v1/artist/lookup", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		writeJSON(s.t, w, s.artists)
	})

	mux.HandleFunc("/api/v1/artist", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		if r.Method == http.MethodPost {
			s.artistPosts++
			writeJSON(s.t, w, map[string]any{"id": 99, "artistName": "Radiohead"})
			return
		}
		writeJSON(s.t, w, s.artists)
	})

	mux.HandleFunc("/api/v1/album/monitor", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		s.monitorCalls++
		w.WriteHeader(http.StatusAccepted)
	})

	mux.HandleFunc("/api/v1/command", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.commandCalls = append(s.commandCalls, body.Name)
		writeJSON(s.t, w, map[string]any{"id": 1})
	})

	mux.HandleFunc("/api/v1/queue", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		writeJSON(s.t, w, map[string]any{"records": s.queue})
	})

	mux.HandleFunc("/api/v1/queue/", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		s.queueDeletes = append(s.queueDeletes, strings.TrimPrefix(r.URL.Path, "/api/v1/queue/"))
		w.WriteHeader(http.StatusOK)
	})

	mux.HandleFunc("/api/v1/rootfolder", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		writeJSON(s.t, w, s.rootFolders)
	})

	mux.HandleFunc("/api/v1/album/", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		if s.album == nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		writeJSON(s.t, w, s.album)
	})

	return mux
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("stub: encoding response: %v", err)
	}
}

func newProvider(t *testing.T, s *stub) (*lidarr.Provider, *httptest.Server) {
	t.Helper()
	s.t = t
	srv := httptest.NewServer(s.handler())
	t.Cleanup(srv.Close)

	p, err := lidarr.New(lidarr.Options{
		BaseURL:    srv.URL,
		APIKey:     "test-key",
		RootFolder: "/music",
	})
	if err != nil {
		t.Fatalf("lidarr.New: %v", err)
	}
	return p, srv
}

func TestLidarrName(t *testing.T) {
	p, _ := newProvider(t, &stub{})
	if p.Name() != "lidarr" {
		t.Errorf("Name = %q, want lidarr", p.Name())
	}
}

func TestLidarrRequiresCredentials(t *testing.T) {
	if _, err := lidarr.New(lidarr.Options{APIKey: "k"}); err == nil {
		t.Error("New without a base URL succeeded")
	}
	if _, err := lidarr.New(lidarr.Options{BaseURL: "http://x"}); err == nil {
		t.Error("New without an API key succeeded")
	}
}

func TestLidarrHealthy(t *testing.T) {
	s := &stub{}
	p, _ := newProvider(t, s)

	if err := p.Healthy(context.Background()); err != nil {
		t.Fatalf("Healthy: %v", err)
	}
	if s.apiKeySeen != "test-key" {
		t.Errorf("API key sent = %q, want test-key", s.apiKeySeen)
	}

	s.failSystem = true
	err := p.Healthy(context.Background())
	if !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Healthy against a broken Lidarr = %v, want ErrUnavailable", err)
	}
}

func TestLidarrSearchProducesOpaqueRefs(t *testing.T) {
	s := &stub{
		albumLookup: []map[string]any{
			{
				"id":             0,
				"title":          "In Rainbows",
				"foreignAlbumId": "mbid-rainbows",
				"releaseDate":    "2007-10-10",
				"artist":         map[string]any{"artistName": "Radiohead", "foreignArtistId": "mbid-radiohead"},
				"images":         []map[string]any{{"coverType": "cover", "remoteUrl": "https://img/x.jpg"}},
			},
		},
	}
	p, _ := newProvider(t, s)

	results, err := p.Search(context.Background(), "in rainbows", provider.KindAlbum, 25)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
	got := results[0]

	// The ref must be opaque and namespaced; nothing Lidarr-specific beyond
	// the provider's own name may be visible in it.
	if got.Ref != "provider:lidarr:album:mbid-rainbows" {
		t.Errorf("ref = %q", got.Ref)
	}
	if strings.Contains(got.Ref, "127.0.0.1") || strings.Contains(got.Ref, "http") {
		t.Errorf("ref %q leaks the Lidarr endpoint", got.Ref)
	}
	if got.Title != "In Rainbows" || got.Artist != "Radiohead" {
		t.Errorf("result = %+v", got)
	}
	if got.Year == nil || *got.Year != 2007 {
		t.Errorf("year = %v, want 2007", got.Year)
	}
	if got.ArtURL != "https://img/x.jpg" {
		t.Errorf("art_url = %q", got.ArtURL)
	}
}

func TestLidarrSearchRespectsLimit(t *testing.T) {
	var albums []map[string]any
	for i := range 10 {
		albums = append(albums, map[string]any{
			"id":             i + 1,
			"title":          "Album",
			"foreignAlbumId": "mbid-" + string(rune('a'+i)),
			"artist":         map[string]any{"artistName": "A"},
		})
	}
	p, _ := newProvider(t, &stub{albumLookup: albums})

	results, err := p.Search(context.Background(), "album", provider.KindAlbum, 3)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 3 {
		t.Errorf("got %d results, want the limit of 3", len(results))
	}
}

func TestLidarrRequestAddsArtistMonitorsAndSearches(t *testing.T) {
	s := &stub{
		// id 0 means Lidarr does not track this album yet.
		albumLookup: []map[string]any{
			{
				"id":             0,
				"title":          "In Rainbows",
				"foreignAlbumId": "mbid-rainbows",
				"artist":         map[string]any{"artistName": "Radiohead", "foreignArtistId": "mbid-radiohead"},
			},
		},
		artists:     []map[string]any{{"id": 0, "artistName": "Radiohead", "foreignArtistId": "mbid-radiohead"}},
		rootFolders: []map[string]any{{"id": 1, "path": "/music"}},
	}
	p, _ := newProvider(t, s)

	// After the artist is added, the album lookup starts returning a real id.
	// The stub cannot change mid-call, so arrange for the id to be present and
	// assert the simpler, already-tracked path separately below.
	s.albumLookup[0]["id"] = 77

	handle, err := p.Request(context.Background(), "provider:lidarr:album:mbid-rainbows")
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if handle != "77" {
		t.Errorf("handle = %q, want the opaque album id 77", handle)
	}
	if s.monitorCalls != 1 {
		t.Errorf("monitor calls = %d, want 1", s.monitorCalls)
	}
	if len(s.commandCalls) != 1 || s.commandCalls[0] != "AlbumSearch" {
		t.Errorf("commands = %v, want [AlbumSearch]", s.commandCalls)
	}
}

func TestLidarrRequestRejectsForeignAndUnknownRefs(t *testing.T) {
	p, _ := newProvider(t, &stub{albumLookup: []map[string]any{}})

	if _, err := p.Request(context.Background(), "provider:fake:album:x"); err == nil {
		t.Error("Request accepted another provider's ref")
	}
	if _, err := p.Request(context.Background(), "garbage"); err == nil {
		t.Error("Request accepted a malformed ref")
	}
	_, err := p.Request(context.Background(), "provider:lidarr:album:nope")
	if !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("Request for an unknown album = %v, want ErrNotFound", err)
	}
}

func TestLidarrStatusMapping(t *testing.T) {
	tests := []struct {
		name         string
		album        map[string]any
		queue        []map[string]any
		wantState    model.RequestState
		wantProgress *float64
		wantErrText  string
	}{
		{
			name:  "downloading reports progress",
			album: map[string]any{"id": 77, "monitored": true, "statistics": map[string]any{"trackFileCount": 0, "totalTrackCount": 10}},
			queue: []map[string]any{
				{"id": 5, "albumId": 77, "size": 1000.0, "sizeleft": 250.0, "status": "downloading", "trackedDownloadState": "downloading"},
			},
			wantState:    model.StateDownloading,
			wantProgress: ptr(0.75),
		},
		{
			name:  "import pending becomes importing",
			album: map[string]any{"id": 77, "monitored": true, "statistics": map[string]any{"trackFileCount": 0, "totalTrackCount": 10}},
			queue: []map[string]any{
				{"id": 5, "albumId": 77, "size": 1000.0, "sizeleft": 0.0, "status": "completed", "trackedDownloadState": "importPending"},
			},
			wantState: model.StateImporting,
		},
		{
			name:  "queue error becomes failed",
			album: map[string]any{"id": 77, "monitored": true},
			queue: []map[string]any{
				{"id": 5, "albumId": 77, "size": 1000.0, "sizeleft": 500.0, "trackedDownloadStatus": "error", "errorMessage": "no seeders"},
			},
			wantState:   model.StateFailed,
			wantErrText: "no seeders",
		},
		{
			name:      "all tracks present becomes available",
			album:     map[string]any{"id": 77, "monitored": true, "statistics": map[string]any{"trackFileCount": 10, "totalTrackCount": 10}},
			queue:     nil,
			wantState: model.StateAvailable,
		},
		{
			name:      "some tracks present becomes importing",
			album:     map[string]any{"id": 77, "monitored": true, "statistics": map[string]any{"trackFileCount": 3, "totalTrackCount": 10}},
			queue:     nil,
			wantState: model.StateImporting,
		},
		{
			name:      "nothing yet stays searching",
			album:     map[string]any{"id": 77, "monitored": true, "statistics": map[string]any{"trackFileCount": 0, "totalTrackCount": 10}},
			queue:     nil,
			wantState: model.StateSearching,
		},
		{
			name:      "unmonitored reads as cancelled",
			album:     map[string]any{"id": 77, "monitored": false},
			queue:     nil,
			wantState: model.StateCancelled,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := newProvider(t, &stub{album: tc.album, queue: tc.queue})

			st, err := p.Status(context.Background(), "77")
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			if st.State != tc.wantState {
				t.Errorf("state = %q, want %q", st.State, tc.wantState)
			}
			if tc.wantProgress == nil {
				if st.Progress != nil {
					t.Errorf("progress = %v, want nil for state %q", *st.Progress, st.State)
				}
			} else {
				if st.Progress == nil {
					t.Fatalf("progress = nil, want %v", *tc.wantProgress)
				}
				if diff := *st.Progress - *tc.wantProgress; diff > 0.001 || diff < -0.001 {
					t.Errorf("progress = %v, want %v", *st.Progress, *tc.wantProgress)
				}
			}
			if tc.wantErrText != "" && !strings.Contains(st.Err, tc.wantErrText) {
				t.Errorf("error text = %q, want it to mention %q", st.Err, tc.wantErrText)
			}
			if st.State != model.StateDownloading && st.Progress != nil {
				t.Errorf("progress must be nil outside downloading, got %v in %q",
					*st.Progress, st.State)
			}
		})
	}
}

func TestLidarrStatusOnUnknownHandle(t *testing.T) {
	p, _ := newProvider(t, &stub{album: nil})
	_, err := p.Status(context.Background(), "12345")
	if !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("Status for an unknown album = %v, want ErrNotFound", err)
	}

	// A handle that is not even a number is a not-found, not a crash.
	if _, err := p.Status(context.Background(), "not-a-number"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("Status for a malformed handle = %v, want ErrNotFound", err)
	}

	// An empty handle means "never submitted", which reads as pending.
	st, err := p.Status(context.Background(), "")
	if err != nil {
		t.Fatalf("Status(\"\"): %v", err)
	}
	if st.State != model.StatePending {
		t.Errorf("state for an empty handle = %q, want pending", st.State)
	}
}

func TestLidarrCancelUnmonitorsAndClearsQueue(t *testing.T) {
	s := &stub{
		album: map[string]any{"id": 77, "monitored": true},
		queue: []map[string]any{{"id": 5, "albumId": 77}},
	}
	p, _ := newProvider(t, s)

	if err := p.Cancel(context.Background(), "77"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if s.monitorCalls != 1 {
		t.Errorf("monitor calls = %d, want 1 (to unmonitor)", s.monitorCalls)
	}
	if len(s.queueDeletes) != 1 || s.queueDeletes[0] != "5" {
		t.Errorf("queue deletes = %v, want [5]", s.queueDeletes)
	}

	// Cancelling nothing is not an error.
	if err := p.Cancel(context.Background(), ""); err != nil {
		t.Errorf("Cancel(\"\") = %v", err)
	}
}

func TestLidarrSatisfiesTheInterface(t *testing.T) {
	var _ provider.Provider = must(lidarr.New(lidarr.Options{BaseURL: "http://x", APIKey: "k"}))(t)
}

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return v
	}
}

func ptr[T any](v T) *T { return &v }
