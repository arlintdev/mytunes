package reconcile_test

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/provider/fake"
	"github.com/austinarlint/mytunes/server/internal/reconcile"
	"github.com/austinarlint/mytunes/server/internal/store"
)

type harness struct {
	t      *testing.T
	store  *store.Store
	fake   *fake.Provider
	poller *reconcile.Poller
	userID int64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	user, err := st.CreateUser(ctx, "austin", "$2a$12$x", "Austin", true)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	prov := fake.New().Seed(
		fake.Album{ID: "a1", Title: "In Rainbows", Artist: "Radiohead", Year: 2007},
	)
	reg := provider.NewRegistry()
	if err := reg.Register(prov); err != nil {
		t.Fatalf("Register: %v", err)
	}

	quiet := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	return &harness{
		t: t, store: st, fake: prov,
		poller: reconcile.New(st, reg, quiet),
		userID: user.ID,
	}
}

// newRequest creates a request in the given state.
func (h *harness) newRequest(providerName string, state model.RequestState) *model.Request {
	h.t.Helper()
	req, err := h.store.CreateRequest(context.Background(), store.NewRequest{
		UserID:   h.userID,
		Ref:      provider.MakeRef(providerName, provider.KindAlbum, "a1"),
		Provider: providerName,
		Artist:   "Radiohead",
		Title:    "In Rainbows",
		Status:   state,
	})
	if err != nil {
		h.t.Fatalf("CreateRequest: %v", err)
	}
	return req
}

func (h *harness) reload(id int64) *model.Request {
	h.t.Helper()
	req, err := h.store.GetRequest(context.Background(), id)
	if err != nil {
		h.t.Fatalf("GetRequest: %v", err)
	}
	return req
}

// addLibraryAlbum puts matching audio in the library.
func (h *harness) addLibraryAlbum() {
	h.t.Helper()
	_, err := h.store.UpsertTrack(context.Background(), store.TrackFile{
		Path: "/music/Radiohead/In Rainbows/01.flac", Artist: "Radiohead",
		AlbumArt: "Radiohead", Album: "In Rainbows", Title: "15 Step",
		Number: 1, DurationS: 238, Format: "flac", ModTime: time.Now(),
	})
	if err != nil {
		h.t.Fatalf("UpsertTrack: %v", err)
	}
}

func TestPollerSubmitsPendingRequests(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// A request created while the provider was down sits at pending with no
	// handle. The poller must submit it.
	req := h.newRequest(fake.Name, model.StatePending)

	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	if h.fake.RequestCalls != 1 {
		t.Errorf("provider Request calls = %d, want 1", h.fake.RequestCalls)
	}

	got := h.reload(req.ID)
	if got.Status != model.StateSearching {
		t.Errorf("status = %q, want searching", got.Status)
	}
}

func TestPollerAdvancesThroughTheLifecycle(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	req := h.newRequest(fake.Name, model.StatePending)
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	handles := h.fake.Handles()
	if len(handles) != 1 {
		t.Fatalf("the provider issued %d handles, want 1", len(handles))
	}
	handle := handles[0]

	half := 0.4
	tests := []struct {
		name         string
		report       provider.Status
		wantStatus   model.RequestState
		wantProgress *float64
	}{
		{
			name:         "downloading carries progress",
			report:       provider.Status{State: model.StateDownloading, Progress: &half, Detail: "4 of 10 tracks"},
			wantStatus:   model.StateDownloading,
			wantProgress: &half,
		},
		{
			name:       "importing clears progress",
			report:     provider.Status{State: model.StateImporting, Detail: "importing"},
			wantStatus: model.StateImporting,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h.fake.SetStatus(handle, tc.report)
			if err := h.poller.Once(ctx); err != nil {
				t.Fatalf("Once: %v", err)
			}
			got := h.reload(req.ID)
			if got.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", got.Status, tc.wantStatus)
			}
			if tc.wantProgress == nil && got.Progress != nil {
				t.Errorf("progress = %v, want nil in state %q", *got.Progress, got.Status)
			}
			if tc.wantProgress != nil && got.Progress == nil {
				t.Error("progress is nil on a downloading request")
			}
		})
	}
}

func TestPollerWaitsForTheLibraryBeforeReportingAvailable(t *testing.T) {
	// A provider claiming success while the library has not indexed the audio
	// would give the app an `available` request with nothing to play. The
	// poller reports importing until the album actually exists.
	h := newHarness(t)
	ctx := context.Background()

	req := h.newRequest(fake.Name, model.StatePending)
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	handle := h.fake.Handles()[0]

	h.fake.SetStatus(handle, provider.Status{State: model.StateAvailable, Detail: "done"})
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}

	got := h.reload(req.ID)
	if got.Status != model.StateImporting {
		t.Errorf("status = %q, want importing while the library has not caught up", got.Status)
	}
	if got.AlbumID != nil {
		t.Errorf("album_id = %v before the album exists, want nil", *got.AlbumID)
	}

	// Once the audio is in the library, the next pass completes it with a real
	// album id.
	h.addLibraryAlbum()
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	got = h.reload(req.ID)
	if got.Status != model.StateAvailable {
		t.Errorf("status = %q, want available", got.Status)
	}
	if got.AlbumID == nil {
		t.Fatal("album_id is nil on an available request")
	}
}

func TestPollerReportsFailures(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	req := h.newRequest(fake.Name, model.StatePending)
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	handle := h.fake.Handles()[0]

	h.fake.SetStatus(handle, provider.Status{State: model.StateFailed, Err: "no seeders found"})
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}

	got := h.reload(req.ID)
	if got.Status != model.StateFailed {
		t.Errorf("status = %q, want failed", got.Status)
	}
	if got.Error == nil {
		t.Fatal("error is nil on a failed request; §4 requires a human-readable reason")
	}
	if *got.Error != "no seeders found" {
		t.Errorf("error = %q, want the provider's reason", *got.Error)
	}
}

func TestPollerLeavesForgottenRequestsForTheScanner(t *testing.T) {
	// §9: "a request still completes even if the provider loses track of it".
	// A provider that has forgotten a handle must not cause the request to
	// fail, or the scanner never gets its chance.
	h := newHarness(t)
	ctx := context.Background()

	req := h.newRequest(fake.Name, model.StatePending)
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	handle := h.fake.Handles()[0]

	// The provider forgets it entirely.
	if err := h.fake.Cancel(ctx, handle); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	got := h.reload(req.ID)
	if got.Status == model.StateFailed {
		t.Error("the request was failed because the provider forgot it; it must be " +
			"left open for the library scanner to complete")
	}
}

func TestPollerIgnoresRequestsForUnregisteredProviders(t *testing.T) {
	// Lidarr uninstalled, its requests still in the database. They must be
	// left alone, not failed.
	h := newHarness(t)
	ctx := context.Background()

	req := h.newRequest("a-provider-that-is-gone", model.StateDownloading)

	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	got := h.reload(req.ID)
	if got.Status != model.StateDownloading {
		t.Errorf("status = %q, want it left untouched", got.Status)
	}
}

func TestPollerDoesNotDragAnAvailableRequestBackwards(t *testing.T) {
	// The scanner may complete a request before the provider notices. A later
	// provider report of "still downloading" must not undo that.
	h := newHarness(t)
	ctx := context.Background()

	h.addLibraryAlbum()
	req := h.newRequest(fake.Name, model.StatePending)
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}
	handle := h.fake.Handles()[0]

	album, err := h.store.FindAlbum(ctx, "Radiohead", "In Rainbows")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	if err := h.store.MarkRequestAvailable(ctx, req.ID, album.ID, "done"); err != nil {
		t.Fatalf("MarkRequestAvailable: %v", err)
	}

	half := 0.3
	h.fake.SetStatus(handle, provider.Status{State: model.StateDownloading, Progress: &half})
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}

	got := h.reload(req.ID)
	if got.Status != model.StateAvailable {
		t.Errorf("status = %q, want it to stay available", got.Status)
	}
}

func TestPollerSkipsTerminalRequests(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	for _, state := range []model.RequestState{
		model.StateAvailable, model.StateFailed, model.StateCancelled,
	} {
		h := newHarness(t)
		req := h.newRequest(fake.Name, model.StatePending)
		if err := h.store.UpdateRequestStatus(ctx, req.ID, store.StatusUpdate{Status: state}); err != nil {
			t.Fatalf("UpdateRequestStatus: %v", err)
		}

		if err := h.poller.Once(ctx); err != nil {
			t.Fatalf("Once: %v", err)
		}
		if h.fake.StatusCalls != 0 || h.fake.RequestCalls != 0 {
			t.Errorf("state %q: the poller contacted the provider about a terminal request",
				state)
		}
	}
	_ = h
}

func TestPollerToleratesAProviderOutage(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	req := h.newRequest(fake.Name, model.StatePending)
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once: %v", err)
	}

	h.fake.FailStatus(fake.ErrInjected)
	// An outage must not be an error from Once: the next tick tries again.
	if err := h.poller.Once(ctx); err != nil {
		t.Fatalf("Once during an outage: %v", err)
	}
	got := h.reload(req.ID)
	if got.Status != model.StateSearching {
		t.Errorf("status = %q, want it unchanged during an outage", got.Status)
	}
}

func TestPollerRespectsContextCancellation(t *testing.T) {
	h := newHarness(t)
	h.newRequest(fake.Name, model.StatePending)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := h.poller.Once(ctx); err == nil {
		t.Error("Once with a cancelled context returned nil")
	}
}

func TestPollerRunStopsOnContextCancellation(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		h.poller.Run(ctx, 10*time.Millisecond)
		close(done)
	}()

	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
}
