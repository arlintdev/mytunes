package library_test

import (
	"context"
	"errors"
	"image/color"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/testaudio"
)

// fixture builds a small but realistic music tree and returns its root.
//
//	Radiohead/In Rainbows/     two tagged FLACs plus a cover.jpg sidecar
//	Radiohead/Kid A/           one tagged MP3 with embedded-free tags
//	Boards of Canada/Geogaddi/ one tagged Opus
//	Nameless/Mystery Album/    one FLAC with no tags at all
//	Tagged Art/Embedded/       one FLAC carrying embedded cover art
//	.hidden/, @eadir/          must be skipped entirely
//	notes.txt, folder.db       must be ignored
func fixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()

	write := func(rel string, data []byte) string {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", rel, err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
		return path
	}

	// 44100 Hz for exactly 238 and 242 seconds.
	write("Radiohead/In Rainbows/01 - 15 Step.flac", testaudio.FLAC(44100, 44100*238, 2,
		testaudio.Tags{Title: "15 Step", Artist: "Radiohead", AlbumArtist: "Radiohead",
			Album: "In Rainbows", Track: 1, Disc: 1, Year: 2007}))
	write("Radiohead/In Rainbows/02 - Bodysnatchers.flac", testaudio.FLAC(44100, 44100*242, 2,
		testaudio.Tags{Title: "Bodysnatchers", Artist: "Radiohead", AlbumArtist: "Radiohead",
			Album: "In Rainbows", Track: 2, Disc: 1, Year: 2007}))
	write("Radiohead/In Rainbows/cover.jpg", testaudio.JPEG(800, 800, color.RGBA{R: 200, G: 30, B: 30, A: 255}))

	write("Radiohead/Kid A/01 - Everything In Its Right Place.mp3",
		testaudio.MP3(testaudio.MP3Options{
			Frames: 500, BitrateKbps: 192, SampleRate: 44100, Xing: true,
			Tags: testaudio.Tags{Title: "Everything In Its Right Place", Artist: "Radiohead",
				AlbumArtist: "Radiohead", Album: "Kid A", Track: 1, Year: 2000},
		}))

	write("Boards of Canada/Geogaddi/01 - Ready Lets Go.opus",
		testaudio.Opus(48000*61+312, 312, testaudio.Tags{
			Title: "Ready Lets Go", Artist: "Boards of Canada",
			AlbumArtist: "Boards of Canada", Album: "Geogaddi", Track: 1, Year: 2002}))

	// No tags at all: the scanner must fall back to the directory layout.
	write("Nameless/Mystery Album/some file.flac", testaudio.FLAC(44100, 44100*100, 2, testaudio.Tags{}))

	// Embedded artwork, no sidecar.
	write("Tagged Art/Embedded/01 - Song.flac", testaudio.FLACWithPicture(44100, 44100*120, 2,
		testaudio.Tags{Title: "Song", Artist: "Tagged Art", AlbumArtist: "Tagged Art",
			Album: "Embedded", Track: 1},
		testaudio.JPEG(400, 400, color.RGBA{B: 220, A: 255})))

	// None of these may be indexed.
	write(".hidden/secret.flac", testaudio.FLAC(44100, 44100, 2, testaudio.Tags{Title: "Secret"}))
	write("@eaDir/thumb.flac", testaudio.FLAC(44100, 44100, 2, testaudio.Tags{Title: "Thumb"}))
	write("Radiohead/In Rainbows/notes.txt", []byte("not music"))
	write("folder.db", []byte("not music either"))

	return root
}

func newScanner(t *testing.T, root string) (*library.Scanner, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	quiet := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	return library.NewScanner(st, root, quiet), st
}

func TestScanIndexesTheTree(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	// Six audio files: 2 + 1 + 1 + 1 + 1. The hidden and @eaDir trees and the
	// non-audio files must not appear.
	if res.Scanned != 6 {
		t.Errorf("scanned = %d, want 6", res.Scanned)
	}
	if res.Added != 6 {
		t.Errorf("added = %d, want 6", res.Added)
	}
	if res.Errors != 0 {
		t.Errorf("errors = %d, want 0", res.Errors)
	}

	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	// Radiohead, Boards of Canada, Nameless, Tagged Art.
	if stats.Artists != 4 {
		t.Errorf("artists = %d, want 4", stats.Artists)
	}
	// In Rainbows, Kid A, Geogaddi, Mystery Album, Embedded.
	if stats.Albums != 5 {
		t.Errorf("albums = %d, want 5", stats.Albums)
	}
	if stats.Tracks != 6 {
		t.Errorf("tracks = %d, want 6", stats.Tracks)
	}
	if stats.LastScan == nil {
		t.Error("last_scan was not recorded")
	}

	// Nothing from the skipped trees leaked in.
	for _, q := range []string{"Secret", "Thumb"} {
		_, total, err := st.ListTracks(ctx, 1, store.TrackFilter{Query: q}, store.Page{})
		if err != nil {
			t.Fatalf("ListTracks: %v", err)
		}
		if total != 0 {
			t.Errorf("a track matching %q was indexed from a skipped directory", q)
		}
	}
}

func TestScanReadsTagsAndDurations(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}

	album, err := st.FindAlbum(ctx, "Radiohead", "In Rainbows")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	if album.Year == nil || *album.Year != 2007 {
		t.Errorf("album year = %v, want 2007", album.Year)
	}
	if album.TrackCount != 2 {
		t.Errorf("track_count = %d, want 2", album.TrackCount)
	}
	if album.DurationS != 238+242 {
		t.Errorf("album duration = %ds, want %ds", album.DurationS, 238+242)
	}

	tracks, err := st.AlbumTracks(ctx, 1, album.ID)
	if err != nil {
		t.Fatalf("AlbumTracks: %v", err)
	}
	if len(tracks) != 2 {
		t.Fatalf("got %d tracks, want 2", len(tracks))
	}

	// Ordered by disc then track number, which is what the app plays.
	wantTitles := []string{"15 Step", "Bodysnatchers"}
	wantDur := []int{238, 242}
	for i, tr := range tracks {
		if tr.Title != wantTitles[i] {
			t.Errorf("track %d title = %q, want %q", i, tr.Title, wantTitles[i])
		}
		if tr.Number != i+1 {
			t.Errorf("track %d number = %d, want %d", i, tr.Number, i+1)
		}
		if tr.Disc != 1 {
			t.Errorf("track %d disc = %d, want 1", i, tr.Disc)
		}
		if tr.DurationS != wantDur[i] {
			t.Errorf("track %d duration = %ds, want %ds", i, tr.DurationS, wantDur[i])
		}
		if tr.Format != "flac" {
			t.Errorf("track %d format = %q, want flac", i, tr.Format)
		}
		if tr.Artist != "Radiohead" {
			t.Errorf("track %d artist = %q", i, tr.Artist)
		}
		if tr.Size <= 0 {
			t.Errorf("track %d size = %d, want a positive value", i, tr.Size)
		}
	}
}

func TestScanHandlesEveryFormat(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}

	tests := []struct {
		artist    string
		album     string
		format    string
		wantDurS  int
		tolerance int
	}{
		{"Radiohead", "In Rainbows", "flac", 238 + 242, 0},
		{"Radiohead", "Kid A", "mp3", 13, 1},
		{"Boards of Canada", "Geogaddi", "opus", 61, 1},
	}
	for _, tc := range tests {
		t.Run(tc.format, func(t *testing.T) {
			album, err := st.FindAlbum(ctx, tc.artist, tc.album)
			if err != nil {
				t.Fatalf("FindAlbum(%s, %s): %v", tc.artist, tc.album, err)
			}
			diff := album.DurationS - tc.wantDurS
			if diff < 0 {
				diff = -diff
			}
			if diff > tc.tolerance {
				t.Errorf("duration = %ds, want %ds (±%d)", album.DurationS, tc.wantDurS, tc.tolerance)
			}
			tracks, err := st.AlbumTracks(ctx, 1, album.ID)
			if err != nil {
				t.Fatalf("AlbumTracks: %v", err)
			}
			if len(tracks) == 0 {
				t.Fatal("no tracks")
			}
			if tracks[0].Format != tc.format {
				t.Errorf("format = %q, want %q", tracks[0].Format, tc.format)
			}
		})
	}
}

func TestScanFallsBackToDirectoryLayoutWithoutTags(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}

	// .../Nameless/Mystery Album/some file.flac has no tags whatsoever, so the
	// scanner reads artist and album from the path and the title from the
	// filename. An untagged rip must still be playable.
	album, err := st.FindAlbum(ctx, "Nameless", "Mystery Album")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	tracks, err := st.AlbumTracks(ctx, 1, album.ID)
	if err != nil {
		t.Fatalf("AlbumTracks: %v", err)
	}
	if len(tracks) != 1 {
		t.Fatalf("got %d tracks, want 1", len(tracks))
	}
	if tracks[0].Title != "some file" {
		t.Errorf("title = %q, want the filename without its extension", tracks[0].Title)
	}
}

func TestScanFindsArtworkFromSidecarAndEmbedded(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}

	// A cover.jpg beside the audio wins.
	sidecarAlbum, err := st.FindAlbum(ctx, "Radiohead", "In Rainbows")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	artPath, err := st.AlbumArtPath(ctx, sidecarAlbum.ID)
	if err != nil {
		t.Fatalf("AlbumArtPath: %v", err)
	}
	if filepath.Base(artPath) != "cover.jpg" {
		t.Errorf("art source = %q, want the cover.jpg sidecar", artPath)
	}

	// With no sidecar, the audio file itself is recorded as the art source.
	embeddedAlbum, err := st.FindAlbum(ctx, "Tagged Art", "Embedded")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	artPath, err = st.AlbumArtPath(ctx, embeddedAlbum.ID)
	if err != nil {
		t.Fatalf("AlbumArtPath: %v", err)
	}
	if filepath.Ext(artPath) != ".flac" {
		t.Errorf("art source = %q, want the FLAC carrying the embedded picture", artPath)
	}

	// An album with neither has no art, which the API turns into a 404.
	noArt, err := st.FindAlbum(ctx, "Radiohead", "Kid A")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	artPath, err = st.AlbumArtPath(ctx, noArt.ID)
	if err != nil {
		t.Fatalf("AlbumArtPath: %v", err)
	}
	if artPath != "" {
		t.Errorf("art source = %q, want empty", artPath)
	}
}

func TestRescanIsIncremental(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	first, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("first Scan: %v", err)
	}
	if first.Added != 6 {
		t.Fatalf("first scan added %d, want 6", first.Added)
	}

	second, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("second Scan: %v", err)
	}
	if second.Added != 0 || second.Updated != 0 {
		t.Errorf("second scan added %d / updated %d, want 0 / 0", second.Added, second.Updated)
	}
	if second.Unchanged != 6 {
		t.Errorf("second scan unchanged = %d, want 6; unchanged files must not be re-parsed",
			second.Unchanged)
	}

	// Touching a file's contents (and therefore its size) makes it dirty again.
	path := filepath.Join(root, "Radiohead", "Kid A", "01 - Everything In Its Right Place.mp3")
	data := testaudio.MP3(testaudio.MP3Options{
		Frames: 900, BitrateKbps: 192, SampleRate: 44100, Xing: true,
		Tags: testaudio.Tags{Title: "Everything In Its Right Place (remaster)",
			Artist: "Radiohead", AlbumArtist: "Radiohead", Album: "Kid A", Track: 1, Year: 2000},
	})
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	// Push the mtime forward so the change is unambiguous at second resolution.
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	third, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("third Scan: %v", err)
	}
	if third.Updated != 1 {
		t.Errorf("third scan updated = %d, want 1", third.Updated)
	}
	if third.Unchanged != 5 {
		t.Errorf("third scan unchanged = %d, want 5", third.Unchanged)
	}

	album, err := st.FindAlbum(ctx, "Radiohead", "Kid A")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	tracks, err := st.AlbumTracks(ctx, 1, album.ID)
	if err != nil {
		t.Fatalf("AlbumTracks: %v", err)
	}
	if len(tracks) != 1 || tracks[0].Title != "Everything In Its Right Place (remaster)" {
		t.Errorf("the re-tagged file was not re-read: %+v", tracks)
	}
}

func TestScanRemovesVanishedFilesAndPrunesEmptyAlbums(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}

	// Delete a whole album's worth of audio.
	if err := os.RemoveAll(filepath.Join(root, "Boards of Canada")); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if res.Removed != 1 {
		t.Errorf("removed = %d, want 1", res.Removed)
	}

	if _, err := st.FindAlbum(ctx, "Boards of Canada", "Geogaddi"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the empty album survived the scan: %v", err)
	}
	stats, _ := st.Stats(ctx)
	if stats.Artists != 3 || stats.Albums != 4 || stats.Tracks != 5 {
		t.Errorf("stats = %+v, want 3 artists, 4 albums, 5 tracks", stats)
	}
}

func TestScanCompletesRequestsIndependentlyOfAnyProvider(t *testing.T) {
	// This is the architectural promise in §9: the scanner marks a request
	// available once matching audio appears, so a request completes even if the
	// provider loses track of it. No provider is involved in this test at all.
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	user, err := st.CreateUser(ctx, "austin", "$2a$12$x", "Austin", true)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID:   user.ID,
		Ref:      "provider:a-provider-that-no-longer-exists:album:gone",
		Provider: "a-provider-that-no-longer-exists",
		Artist:   "Radiohead",
		Title:    "In Rainbows",
		Status:   model.StateDownloading,
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.Completed != 1 {
		t.Errorf("requests completed = %d, want 1", res.Completed)
	}

	got, err := st.GetRequest(ctx, req.ID)
	if err != nil {
		t.Fatalf("GetRequest: %v", err)
	}
	if got.Status != model.StateAvailable {
		t.Errorf("status = %q, want available", got.Status)
	}
	if got.AlbumID == nil {
		t.Fatal("album_id is nil; §4 requires it to be set once available")
	}
	album, _, err := st.GetAlbum(ctx, 1, *got.AlbumID)
	if err != nil {
		t.Fatalf("GetAlbum: %v", err)
	}
	if album.Title != "In Rainbows" || album.Artist != "Radiohead" {
		t.Errorf("the request was completed against the wrong album: %+v", album)
	}
	// progress must be cleared now that it is no longer downloading.
	if got.Progress != nil {
		t.Errorf("progress = %v on an available request, want nil", *got.Progress)
	}
}

func TestReconcileLeavesUnmatchedRequestsAlone(t *testing.T) {
	root := fixture(t)
	sc, st := newScanner(t, root)
	ctx := context.Background()

	user, err := st.CreateUser(ctx, "austin", "$2a$12$x", "Austin", true)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: user.ID, Ref: "provider:fake:album:nothing",
		Provider: "fake", Artist: "Not In The Library", Title: "Nope",
		Status: model.StateSearching,
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}

	got, err := st.GetRequest(ctx, req.ID)
	if err != nil {
		t.Fatalf("GetRequest: %v", err)
	}
	if got.Status != model.StateSearching {
		t.Errorf("status = %q, want it left at searching", got.Status)
	}
}

func TestScanIsSingleFlight(t *testing.T) {
	root := fixture(t)
	sc, _ := newScanner(t, root)

	// Fire several scans at once. Which one wins the lock is a genuine race, so
	// the assertion is deliberately order-independent: at least one scan must
	// succeed, and every scan that does not must be refused with ErrBusy
	// rather than running concurrently or failing some other way.
	const n = 4
	errs := make(chan error, n)
	start := make(chan struct{})
	for range n {
		go func() {
			<-start
			_, err := sc.Scan(context.Background())
			errs <- err
		}()
	}
	close(start)

	var succeeded, busy int
	for range n {
		switch err := <-errs; {
		case err == nil:
			succeeded++
		case errors.Is(err, library.ErrBusy):
			busy++
		default:
			t.Errorf("concurrent Scan = %v, want nil or ErrBusy", err)
		}
	}

	if succeeded == 0 {
		t.Error("every concurrent scan was refused; at least one must run")
	}
	if succeeded+busy != n {
		t.Errorf("%d scans succeeded and %d were refused, out of %d", succeeded, busy, n)
	}
	if sc.Scanning() {
		t.Error("Scanning() is still true after every scan returned")
	}
}

func TestScanRespectsContextCancellation(t *testing.T) {
	root := fixture(t)
	sc, _ := newScanner(t, root)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := sc.Scan(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Scan with a cancelled context = %v, want context.Canceled", err)
	}
}

func TestScanOnAnEmptyRootIsNotAnError(t *testing.T) {
	sc, st := newScanner(t, t.TempDir())
	ctx := context.Background()

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan on an empty root: %v", err)
	}
	if res.Scanned != 0 || res.Added != 0 {
		t.Errorf("result = %+v, want all zeroes", res)
	}
	stats, _ := st.Stats(ctx)
	if stats.Tracks != 0 {
		t.Errorf("tracks = %d, want 0", stats.Tracks)
	}
	if stats.LastScan == nil {
		t.Error("an empty scan should still record last_scan")
	}
}

func TestScanSurvivesACorruptFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Artist", "Album")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	// One good file and one that only pretends to be FLAC.
	if err := os.WriteFile(filepath.Join(dir, "good.flac"),
		testaudio.FLAC(44100, 44100*10, 2, testaudio.Tags{Title: "Good", Artist: "Artist", Album: "Album"}),
		0o644); err != nil {
		t.Fatalf("write good: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "corrupt.flac"),
		[]byte("not a flac file, just some bytes"), 0o644); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}

	sc, st := newScanner(t, root)
	ctx := context.Background()

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.Scanned != 2 {
		t.Errorf("scanned = %d, want 2", res.Scanned)
	}
	// The corrupt file has unreadable tags and an unreadable duration, but it
	// is still a file on disk, so it is indexed from its path rather than
	// dropped. One bad file must never cost the user the rest of the album.
	stats, _ := st.Stats(ctx)
	if stats.Tracks != 2 {
		t.Errorf("tracks = %d, want 2: a corrupt file should still be indexed from its path", stats.Tracks)
	}
}
