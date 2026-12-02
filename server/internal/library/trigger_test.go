package library_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/testaudio"
)

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}

// A batch of downloads finishing together must cost one scan, not one each.
// Without this, ten completions in the same poll pass make ten scan attempts,
// nine of which collide with the first on the scanner's single-flight lock and
// are simply lost.
func TestScanTriggerCoalescesABatch(t *testing.T) {
	var (
		mu    sync.Mutex
		calls [][]string
	)
	done := make(chan struct{}, 4)

	tr := library.NewScanTrigger(40*time.Millisecond, quietLog(), func(dirs []string) {
		mu.Lock()
		calls = append(calls, dirs)
		mu.Unlock()
		done <- struct{}{}
	})

	// Ten finished downloads across three albums, all inside one window.
	for range 4 {
		tr.RequestScan("Radiohead/Nude")
	}
	for range 4 {
		tr.RequestScan("Boards of Canada/Dayvan Cowboy")
	}
	for range 2 {
		tr.RequestScan("Aphex Twin/Avril 14th")
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the trigger never scanned")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("%d scans for ten completions in one window, want 1", len(calls))
	}
	if len(calls[0]) != 3 {
		t.Errorf("the scan was given %d paths, want the 3 distinct ones: %v",
			len(calls[0]), calls[0])
	}
	if got := tr.Flushes(); got != 1 {
		t.Errorf("Flushes() = %d, want 1", got)
	}
}

// A completion arriving after the window has closed gets its own scan: the
// debounce must not swallow later work.
func TestScanTriggerScansAgainAfterTheWindow(t *testing.T) {
	var mu sync.Mutex
	var batches int
	done := make(chan struct{}, 4)

	tr := library.NewScanTrigger(20*time.Millisecond, quietLog(), func([]string) {
		mu.Lock()
		batches++
		mu.Unlock()
		done <- struct{}{}
	})

	tr.RequestScan("a")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the first scan never ran")
	}

	tr.RequestScan("b")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the second scan never ran")
	}

	mu.Lock()
	defer mu.Unlock()
	if batches != 2 {
		t.Errorf("%d scans, want 2", batches)
	}
}

// ScanPath is the point of the whole exercise: a download lands in one
// directory, and that one directory is scanned and the request completed,
// without walking the library and without waiting for the interval.
func TestScanPathIndexesOneDirectoryAndCompletesTheRequest(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	// The library as it stands, so the targeted scan's effect is visible.
	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("initial Scan: %v", err)
	}
	before, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	user, err := st.CreateUser(ctx, "austin", "$2a$12$x", "Austin", true)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID:   user.ID,
		Ref:      "provider:youtube:video:dQw4w9WgXcQ",
		Provider: "youtube",
		Artist:   "Nick Drake",
		Title:    "Pink Moon",
		Status:   model.StateImporting,
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	// The sidecar writes the audio, exactly as the YouTube provider files it:
	// one video, one single-track album.
	rel := filepath.Join("Nick Drake", "Pink Moon")
	if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, rel, "Pink Moon.flac"),
		testaudio.FLAC(44100, 44100*120, 2, testaudio.Tags{
			Title: "Pink Moon", Artist: "Nick Drake",
			AlbumArtist: "Nick Drake", Album: "Pink Moon", Track: 1,
		}), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	// Scanning the file's own path, which is what a provider reports.
	res, err := sc.ScanPath(ctx, filepath.Join(rel, "Pink Moon.flac"))
	if err != nil {
		t.Fatalf("ScanPath: %v", err)
	}
	if res.Added != 1 {
		t.Errorf("added = %d, want 1", res.Added)
	}
	if res.Scanned != 1 {
		t.Errorf("scanned = %d, want 1 — a targeted scan must not walk the library",
			res.Scanned)
	}
	if res.Completed != 1 {
		t.Errorf("requests completed = %d, want 1", res.Completed)
	}

	// The request is playable now, with a real album behind it.
	got, err := st.GetRequest(ctx, req.ID)
	if err != nil {
		t.Fatalf("GetRequest: %v", err)
	}
	if got.Status != model.StateAvailable {
		t.Errorf("status = %q, want available", got.Status)
	}
	if got.AlbumID == nil {
		t.Error("album_id is nil on an available request")
	}

	// And the rest of the library is untouched: a directory scan has not
	// looked at it, so it must not conclude anything about it.
	after, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if after.Tracks != before.Tracks+1 {
		t.Errorf("tracks = %d, want %d", after.Tracks, before.Tracks+1)
	}
}

// A targeted scan must never prune the library it did not look at — the
// failure mode that would make this optimisation unshippable.
func TestScanPathDoesNotPruneOtherDirectories(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("initial Scan: %v", err)
	}

	// Delete a track from one album, then scan a different album.
	if err := os.Remove(filepath.Join(root, "Radiohead", "Kid A",
		"01 - Everything In Its Right Place.mp3")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := sc.ScanPath(ctx, "Radiohead/In Rainbows"); err != nil {
		t.Fatalf("ScanPath: %v", err)
	}

	if _, err := st.FindAlbum(ctx, "Radiohead", "Kid A"); err != nil {
		t.Errorf("a directory scan removed an album it never looked at: %v", err)
	}

	// Scanning the directory that actually lost the file does prune it.
	res, err := sc.ScanPath(ctx, "Radiohead/Kid A")
	if err != nil {
		t.Fatalf("ScanPath: %v", err)
	}
	if res.Removed != 1 {
		t.Errorf("removed = %d, want 1", res.Removed)
	}
}

// A path outside the music root is refused rather than followed. The path comes
// from a provider, and in the YouTube provider's case from the sidecar — the one
// component that can write to the user's music.
func TestScanPathRefusesPathsOutsideTheRoot(t *testing.T) {
	root := fixture(t)
	sc, _ := newScanner(t, root)

	for _, p := range []string{"../etc", "../../../../etc/passwd", ""} {
		if _, err := sc.ScanPath(context.Background(), p); err == nil {
			t.Errorf("ScanPath(%q) was accepted", p)
		}
	}
}
