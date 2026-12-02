package youtube_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/provider/youtube"
	"github.com/austinarlint/mytunes/server/internal/provider/youtube/ytdltest"
)

// Every test here runs against a fake sidecar on localhost. Nothing reaches
// YouTube: a provider test that depends on a video still existing is a test
// that will fail for reasons that have nothing to do with this code.

const (
	nudeID = "dQw4w9WgXcQ"
	jogaID = "XXXXXXXXXXX"
)

func catalogue() []ytdltest.Video {
	return []ytdltest.Video{
		{
			ID:       nudeID,
			Title:    "Radiohead - Nude (Official Music Video) [HD]",
			Channel:  "Radiohead - Topic",
			Uploaded: "20080331",
			URL:      "https://www.youtube.com/watch?v=" + nudeID,
		},
		{
			ID:      jogaID,
			Title:   "Jóga (Official Video)",
			Channel: "BjörkVEVO",
			URL:     "https://www.youtube.com/watch?v=" + jogaID,
		},
	}
}

func newProvider(t *testing.T, s *ytdltest.Server) *youtube.Provider {
	t.Helper()
	p, err := youtube.New(youtube.Options{
		BaseURL:    s.URL,
		Timeout:    5 * time.Second,
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatalf("youtube.New: %v", err)
	}
	return p
}

func newFake(t *testing.T) *ytdltest.Server {
	t.Helper()
	s := ytdltest.New(catalogue()...)
	t.Cleanup(s.Close)
	return s
}

func TestNewRequiresASidecarURL(t *testing.T) {
	if _, err := youtube.New(youtube.Options{}); err == nil {
		t.Fatal("New succeeded with no sidecar URL")
	}
}

func TestSearchMapsVideosOntoTheContract(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	got, err := p.Search(context.Background(), "nude", provider.KindAll, 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Search returned %d results, want 1: %+v", len(got), got)
	}
	r := got[0]

	if want := "provider:youtube:video:" + nudeID; r.Ref != want {
		t.Errorf("Ref = %q, want %q", r.Ref, want)
	}
	if r.Type != provider.KindVideo {
		t.Errorf("Type = %q, want video", r.Type)
	}
	// Channel → artist, with YouTube's "- Topic" suffix gone; title cleaned of
	// decoration and of the artist prefix it repeats.
	if r.Artist != "Radiohead" {
		t.Errorf("Artist = %q, want Radiohead", r.Artist)
	}
	if r.Title != "Nude" {
		t.Errorf("Title = %q, want Nude", r.Title)
	}
	if r.Year == nil || *r.Year != 2008 {
		t.Errorf("Year = %v, want 2008 from the upload date", r.Year)
	}
	if r.ArtURL == "" {
		t.Error("ArtURL is empty; the app has nothing to draw")
	}
	// §9: the API layer owns these, never the provider.
	if r.InLibrary || r.Requested || r.RequestID != nil || r.AlbumID != nil {
		t.Errorf("provider set a client-state field: %+v", r)
	}
	// Nothing YouTube-shaped may leak except inside the opaque ref.
	if r.MBID != "" {
		t.Errorf("MBID = %q, want empty: YouTube has no MusicBrainz ids", r.MBID)
	}
}

func TestSearchCleansEveryResult(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	got, err := p.Search(context.Background(), "", provider.KindVideo, 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("an empty query returned %d results, want none", len(got))
	}

	got, err = p.Search(context.Background(), "o", provider.KindVideo, 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("Search returned %d results, want 2", len(got))
	}
	for _, r := range got {
		if _, err := provider.ParseRef(r.Ref); err != nil {
			t.Errorf("unparseable ref %q: %v", r.Ref, err)
		}
		if r.Title == "" || r.Artist == "" {
			t.Errorf("result has an empty artist or title: %+v", r)
		}
	}
	// "BjörkVEVO" is a label channel, not an artist name.
	for _, r := range got {
		if r.Artist == "BjörkVEVO" {
			t.Errorf("Artist = %q, want the VEVO suffix stripped", r.Artist)
		}
	}
}

func TestSearchRespectsTheLimit(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	got, err := p.Search(context.Background(), "o", provider.KindAll, 1)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 {
		t.Errorf("Search returned %d results for limit=1", len(got))
	}
}

func TestSearchForAnArtistFindsNothingWithoutErroring(t *testing.T) {
	// A YouTube channel is not a requestable artist, but an artist search is
	// not an unsupported operation either — it simply has no hits. Returning
	// ErrUnsupported would make the API tell the user search is down.
	s := newFake(t)
	p := newProvider(t, s)

	got, err := p.Search(context.Background(), "radiohead", provider.KindArtist, 10)
	if err != nil {
		t.Fatalf("Search(artist) = %v, want no error", err)
	}
	if len(got) != 0 {
		t.Errorf("Search(artist) returned %d results, want none", len(got))
	}
	if n := s.Calls["GET /search"]; n != 0 {
		t.Errorf("an artist search hit the sidecar %d times, want 0", n)
	}
}

func TestSearchResolvesAVideoIDDirectly(t *testing.T) {
	// This is the path httpapi.describeRef takes when a request is created: it
	// hands the ref's id back as the query, and a search for an id would not
	// reliably contain the video itself.
	s := newFake(t)
	p := newProvider(t, s)

	got, err := p.Search(context.Background(), nudeID, provider.KindVideo, 10)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 || got[0].Ref != "provider:youtube:video:"+nudeID {
		t.Fatalf("Search by id = %+v, want the one video", got)
	}
	if n := s.Calls["GET /videos/"+nudeID]; n != 1 {
		t.Errorf("resolve called %d times, want 1", n)
	}
	if n := s.Calls["GET /search"]; n != 0 {
		t.Errorf("an id query ran a search %d times, want 0", n)
	}
}

func TestSearchFallsBackWhenAnIDShapedQueryIsJustWords(t *testing.T) {
	// "radioheadx" is 11 characters of YouTube's id alphabet but is not an id.
	s := newFake(t)
	p := newProvider(t, s)

	if _, err := p.Search(context.Background(), "radioheadxx", provider.KindAll, 10); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if n := s.Calls["GET /search"]; n != 1 {
		t.Errorf("search ran %d times, want 1 after the resolve missed", n)
	}
}

func TestSearchReportsASidecarOutageAsUnavailable(t *testing.T) {
	s := newFake(t)
	s.FailEverything(http.StatusBadGateway)
	p := newProvider(t, s)

	_, err := p.Search(context.Background(), "nude", provider.KindAll, 10)
	if !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Search during an outage = %v, want ErrUnavailable", err)
	}
	// Specifically *not* ErrUnsupported: the operation is supported, the
	// sidecar is down, and §7 maps both to provider_unavailable but only one
	// of them is true.
	if errors.Is(err, provider.ErrUnsupported) {
		t.Error("an outage was reported as an unsupported operation")
	}
}

func TestHealthy(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	if err := p.Healthy(context.Background()); err != nil {
		t.Fatalf("Healthy = %v, want nil", err)
	}

	// A sidecar that is up but has no yt-dlp is not usable.
	s.SetDown(true)
	if err := p.Healthy(context.Background()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Healthy on a degraded sidecar = %v, want ErrUnavailable", err)
	}

	// An unreachable sidecar.
	s.Close()
	if err := p.Healthy(context.Background()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Healthy with the sidecar down = %v, want ErrUnavailable", err)
	}
}

func TestSidecarTokenIsSent(t *testing.T) {
	s := ytdltest.New(catalogue()...)
	defer s.Close()
	s.RequireToken("s3cret")

	withToken, err := youtube.New(youtube.Options{BaseURL: s.URL, Token: "s3cret"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := withToken.Healthy(context.Background()); err != nil {
		t.Errorf("Healthy with the right token = %v", err)
	}

	withoutToken, err := youtube.New(youtube.Options{BaseURL: s.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := withoutToken.Healthy(context.Background()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Healthy with no token = %v, want ErrUnavailable", err)
	}
}

func TestRequestSubmitsAJobWithSanitisedPathsAndTags(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	handle, err := p.Request(context.Background(), provider.MakeRef(youtube.Name, provider.KindVideo, nudeID))
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if handle == "" {
		t.Fatal("Request returned an empty handle; there would be nothing to poll")
	}

	spec, ok := s.Spec(handle)
	if !ok {
		t.Fatalf("no job was submitted for handle %q", handle)
	}
	if spec.VideoID != nudeID {
		t.Errorf("job video_id = %q, want %q", spec.VideoID, nudeID)
	}
	if spec.Dir != "Radiohead/Nude" {
		t.Errorf("job dir = %q, want Radiohead/Nude", spec.Dir)
	}
	if spec.Filename != "Nude" {
		t.Errorf("job filename = %q, want Nude", spec.Filename)
	}
	// The tags have to match what the request record will carry, or the
	// library scanner cannot reconcile the request.
	if spec.Tags.Artist != "Radiohead" || spec.Tags.Title != "Nude" || spec.Tags.Album != "Nude" {
		t.Errorf("job tags = %+v, want artist/album/title Radiohead/Nude/Nude", spec.Tags)
	}
}

func TestRequestRejectsRefsItDoesNotOwn(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)
	ctx := context.Background()

	tests := []struct {
		name    string
		ref     string
		wantErr error
	}{
		{name: "another provider", ref: "provider:lidarr:album:3f9c", wantErr: provider.ErrNotFound},
		{name: "malformed", ref: "not-a-ref", wantErr: nil},
		{name: "empty", ref: "", wantErr: nil},
		{
			name:    "album kind",
			ref:     provider.MakeRef(youtube.Name, provider.KindAlbum, nudeID),
			wantErr: provider.ErrUnsupported,
		},
		{
			name:    "artist kind",
			ref:     provider.MakeRef(youtube.Name, provider.KindArtist, nudeID),
			wantErr: provider.ErrUnsupported,
		},
		{
			name:    "not a video id",
			ref:     provider.MakeRef(youtube.Name, provider.KindVideo, "../../etc/passwd"),
			wantErr: provider.ErrNotFound,
		},
		{
			name:    "unknown video",
			ref:     provider.MakeRef(youtube.Name, provider.KindVideo, "0000000000a"),
			wantErr: provider.ErrNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := p.Request(ctx, tc.ref)
			if err == nil {
				t.Fatalf("Request(%q) succeeded", tc.ref)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("Request(%q) = %v, want %v", tc.ref, err, tc.wantErr)
			}
		})
	}
	// Nothing was submitted for any of them.
	if n := s.Calls["POST /jobs"]; n != 0 {
		t.Errorf("a rejected ref still submitted %d jobs", n)
	}
}

func TestStatusMapsSidecarStatesOntoTheContract(t *testing.T) {
	half := 0.5
	over := 1.4
	under := -0.2

	tests := []struct {
		name         string
		job          ytdltest.Job
		wantState    model.RequestState
		wantProgress *float64
		wantErrText  string
		wantPath     string
	}{
		{
			name:      "queued",
			job:       ytdltest.Job{State: "queued"},
			wantState: model.StateSearching,
		},
		{
			name:         "downloading",
			job:          ytdltest.Job{State: "downloading", Progress: &half, Detail: "50% of 4.2 MiB"},
			wantState:    model.StateDownloading,
			wantProgress: &half,
		},
		{
			name:      "downloading with no progress yet",
			job:       ytdltest.Job{State: "downloading"},
			wantState: model.StateDownloading,
			// Zero, not nil: the contract promises a number while downloading.
			wantProgress: new(float64),
		},
		{
			name:      "importing",
			job:       ytdltest.Job{State: "importing"},
			wantState: model.StateImporting,
		},
		{
			// The file is on disk, but only the library scanner decides what is
			// playable, so the provider must not claim available. It does pass
			// on where the audio landed, which is what lets the server scan
			// that directory now instead of in an hour.
			name:      "done waits for the scanner",
			job:       ytdltest.Job{State: "done", Path: "Radiohead/Nude/Nude.opus"},
			wantState: model.StateImporting,
			wantPath:  "Radiohead/Nude/Nude.opus",
		},
		{
			name:        "failed carries yt-dlp's own message",
			job:         ytdltest.Job{State: "failed", Error: "Video unavailable"},
			wantState:   model.StateFailed,
			wantErrText: "Video unavailable",
		},
		{
			name:        "failed with no message still explains itself",
			job:         ytdltest.Job{State: "failed"},
			wantState:   model.StateFailed,
			wantErrText: "the download failed",
		},
		{
			name:      "cancelled",
			job:       ytdltest.Job{State: "cancelled"},
			wantState: model.StateCancelled,
		},
		{
			// §4: an unrecognised state must never reach a client. A sidecar
			// that learns a new one degrades to pending instead.
			name:      "unknown state degrades to pending",
			job:       ytdltest.Job{State: "transmogrifying"},
			wantState: model.StatePending,
		},
		{
			name:      "empty state degrades to pending",
			job:       ytdltest.Job{State: ""},
			wantState: model.StatePending,
		},
		{
			name:         "progress above one is clamped",
			job:          ytdltest.Job{State: "downloading", Progress: &over},
			wantState:    model.StateDownloading,
			wantProgress: func() *float64 { one := 1.0; return &one }(),
		},
		{
			name:         "negative progress is clamped",
			job:          ytdltest.Job{State: "downloading", Progress: &under},
			wantState:    model.StateDownloading,
			wantProgress: new(float64),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newFake(t)
			p := newProvider(t, s)
			s.SetJob("j1", tc.job)

			st, err := p.Status(context.Background(), "j1")
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			if !st.State.Valid() {
				t.Fatalf("Status reported %q, which is not a documented state", st.State)
			}
			if st.State != tc.wantState {
				t.Errorf("state = %q, want %q", st.State, tc.wantState)
			}
			// The contract's hard rule: progress exists only while downloading.
			if st.State != model.StateDownloading && st.Progress != nil {
				t.Errorf("progress %v reported in state %q", *st.Progress, st.State)
			}
			switch {
			case tc.wantProgress == nil && st.Progress != nil:
				t.Errorf("progress = %v, want nil", *st.Progress)
			case tc.wantProgress != nil && st.Progress == nil:
				t.Errorf("progress = nil, want %v", *tc.wantProgress)
			case tc.wantProgress != nil && *st.Progress != *tc.wantProgress:
				t.Errorf("progress = %v, want %v", *st.Progress, *tc.wantProgress)
			}
			if tc.wantErrText != "" && st.Err != tc.wantErrText {
				t.Errorf("Err = %q, want %q", st.Err, tc.wantErrText)
			}
			if tc.wantErrText == "" && st.Err != "" {
				t.Errorf("Err = %q, want empty for a non-failed state", st.Err)
			}
			if st.Path != tc.wantPath {
				t.Errorf("Path = %q, want %q; a finished job reports where it "+
					"wrote so the library can scan just that directory",
					st.Path, tc.wantPath)
			}
			if st.State != model.StateFailed && st.Detail == "" {
				t.Error("Detail is empty; the app would show a blank progress line")
			}
		})
	}
}

func TestStatusOfAnUnknownHandle(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	// The sidecar keeps jobs in memory, so a restart forgets them. §9 says
	// that is ErrNotFound, which the poller treats as "leave it to the
	// scanner" rather than failing a legitimate request.
	if _, err := p.Status(context.Background(), "nope"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("Status(unknown) = %v, want ErrNotFound", err)
	}

	// An empty handle is a request that never reached the sidecar.
	st, err := p.Status(context.Background(), "")
	if err != nil {
		t.Fatalf("Status(\"\") = %v", err)
	}
	if st.State != model.StatePending {
		t.Errorf("Status(\"\") state = %q, want pending", st.State)
	}
}

func TestCancelStopsTheJob(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	handle, err := p.Request(context.Background(), provider.MakeRef(youtube.Name, provider.KindVideo, nudeID))
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if err := p.Cancel(context.Background(), handle); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	job, ok := s.Job(handle)
	if !ok {
		t.Fatal("the job vanished rather than being cancelled")
	}
	if job.State != "cancelled" {
		t.Errorf("sidecar job state = %q, want cancelled", job.State)
	}

	st, err := p.Status(context.Background(), handle)
	if err != nil {
		t.Fatalf("Status after cancel: %v", err)
	}
	if st.State != model.StateCancelled {
		t.Errorf("state after cancel = %q, want cancelled", st.State)
	}
}

func TestCancelIsForgiving(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	// §9: cancelling something unknown or already finished is not an error —
	// the user's intent is recorded either way.
	if err := p.Cancel(context.Background(), "never-existed"); err != nil {
		t.Errorf("Cancel(unknown) = %v, want nil", err)
	}
	if err := p.Cancel(context.Background(), ""); err != nil {
		t.Errorf("Cancel(\"\") = %v, want nil", err)
	}
	if n := s.Calls["DELETE /jobs/"]; n != 0 {
		t.Error("an empty handle still reached the sidecar")
	}

	// A sidecar outage, though, is worth reporting: the job may still be
	// running and the caller should know the kill was not confirmed.
	s.FailEverything(http.StatusBadGateway)
	if err := p.Cancel(context.Background(), "j1"); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Cancel during an outage = %v, want ErrUnavailable", err)
	}
}

func TestContextCancellationIsRespected(t *testing.T) {
	s := newFake(t)
	p := newProvider(t, s)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := p.Search(ctx, "nude", provider.KindAll, 5); err == nil {
		t.Error("Search with a cancelled context succeeded")
	}
	if _, err := p.Status(ctx, "j1"); err == nil {
		t.Error("Status with a cancelled context succeeded")
	}
}

func TestRequestUsesMusicMetadataWhenTheVideoHasIt(t *testing.T) {
	// A YouTube Music upload: the channel is a VEVO label channel and the
	// title is decorated, but the upload carries the real track and artist.
	s := ytdltest.New(ytdltest.Video{
		ID:      nudeID,
		Title:   "Radiohead - Nude (Official Music Video) [HD]",
		Channel: "RadioheadVEVO",
		Track:   "Nude",
		Artist:  "Radiohead",
		Album:   "In Rainbows",
	})
	defer s.Close()
	p := newProvider(t, s)

	handle, err := p.Request(context.Background(), provider.MakeRef(youtube.Name, provider.KindVideo, nudeID))
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	spec, ok := s.Spec(handle)
	if !ok {
		t.Fatal("no job was submitted")
	}
	if spec.Tags.Artist != "Radiohead" || spec.Tags.Title != "Nude" {
		t.Errorf("tags = %+v, want the track and artist from the music metadata", spec.Tags)
	}
	// The real album name is deliberately not used: the library is keyed on
	// (artist, album) while the request records (artist, title), so an album
	// of "In Rainbows" would stop the scanner ever reconciling the request.
	if spec.Tags.Album != "Nude" {
		t.Errorf("tags.album = %q, want the track title so the request can reconcile", spec.Tags.Album)
	}
	if spec.Dir != "Radiohead/Nude" {
		t.Errorf("dir = %q, want Radiohead/Nude", spec.Dir)
	}
}
