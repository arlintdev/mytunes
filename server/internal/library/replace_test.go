package library_test

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/testaudio"
	"github.com/austinarlint/mytunes/server/internal/trash"
)

// The end-to-end replacement flow, through a real music tree.
//
// The ordering is the whole safety property — identify, transplant, then
// delete — so these tests are mostly about what survives when a step cannot be
// taken. The one outcome that must never happen is a library that lost a track
// and gained nothing.

// replaceEnv is a scanner with a trash bin, so deletion is the real thing.
func replaceEnv(t *testing.T) (*library.Scanner, *store.Store, string) {
	t.Helper()
	root := t.TempDir()
	data := t.TempDir()

	st, err := store.Open(context.Background(), filepath.Join(data, "s.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	quiet := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	bin := trash.New(filepath.Join(data, "trash"), root, 0, quiet)
	remover := library.NewRemover(st, bin, root, quiet)
	sc := library.NewScanner(st, root, quiet).WithSweeper(remover).WithTrackDeleter(remover)
	return sc, st, root
}

func writeTrack(t *testing.T, root, rel string, tags testaudio.Tags, seconds int64) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, testaudio.FLAC(44100, 44100*seconds, 2, tags), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
	return path
}

func trackByTitle(t *testing.T, st *store.Store, title string) *store.LoudnessJob {
	t.Helper()
	tracks, _, err := st.ListTracks(context.Background(), 1, store.TrackFilter{Query: title}, store.Page{Limit: 50})
	if err != nil {
		t.Fatalf("ListTracks: %v", err)
	}
	for _, tr := range tracks {
		if tr.Title == title {
			return &store.LoudnessJob{TrackID: tr.ID, Path: tr.Path}
		}
	}
	t.Fatalf("no track titled %q", title)
	return nil
}

// The happy path: a replacement arrives, takes the original's playlist place
// and favourite, and the original's file leaves the library.
func TestReplacementSwapsAndRetiresTheOriginal(t *testing.T) {
	sc, st, root := replaceEnv(t)
	ctx := context.Background()

	writeTrack(t, root, "Radiohead/Old Rip/01 - Nude.flac",
		testaudio.Tags{Artist: "Radiohead", Album: "Old Rip", Title: "Nude", Track: 1}, 100)
	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("initial scan: %v", err)
	}

	u := mkStoreUser(t, st, "austin")
	old := trackByTitle(t, st, "Nude")

	pl, err := st.CreatePlaylist(ctx, u, "Best of")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	if err := st.AddPlaylistTracks(ctx, u, pl.ID, []int64{old.TrackID}, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}
	if err := st.SetFavorite(ctx, u, old.TrackID, true); err != nil {
		t.Fatalf("SetFavorite: %v", err)
	}

	// The request the user made from the alternatives sheet.
	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: u, Ref: "provider:fake:better", Provider: "fake",
		Artist: "Radiohead", Title: "Better Rip", ReplacesTrackID: &old.TrackID,
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	// The provider delivers. Reconcile matches the new album, then the
	// replacement completes on the same tick.
	writeTrack(t, root, "Radiohead/Better Rip/01 - Nude.flac",
		testaudio.Tags{Artist: "Radiohead", Album: "Better Rip", Title: "Nude", Track: 1}, 240)

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("second scan: %v", err)
	}
	if res.Replaced != 1 {
		t.Fatalf("replaced = %d, want 1", res.Replaced)
	}

	// The original's audio is gone from the library tree.
	if _, err := os.Stat(filepath.Join(root, "Radiohead/Old Rip/01 - Nude.flac")); !os.IsNotExist(err) {
		t.Errorf("the original file is still in the library: %v", err)
	}

	// The playlist kept its entry, now pointing at the replacement, and the
	// favourite moved with it. Losing either is the thing a user would notice.
	tracks, err := st.PlaylistTracks(ctx, u, pl.ID)
	if err != nil {
		t.Fatalf("PlaylistTracks: %v", err)
	}
	if len(tracks) != 1 {
		t.Fatalf("playlist has %d tracks, want 1", len(tracks))
	}
	if tracks[0].ID == old.TrackID {
		t.Error("the playlist still points at the deleted original")
	}
	if tracks[0].Album != "Better Rip" {
		t.Errorf("playlist track album = %q, want Better Rip", tracks[0].Album)
	}
	if !tracks[0].Favorite {
		t.Error("the favourite did not move to the replacement")
	}
	// 240 seconds, not 100: it really is the new file.
	if tracks[0].DurationS != 240 {
		t.Errorf("duration = %ds, want the replacement's 240", tracks[0].DurationS)
	}

	// And the request stops being a replacement, so it is not retried.
	got, _ := st.GetRequest(ctx, req.ID)
	if got.ReplacesTrackID != nil {
		t.Error("the replacement marker was not cleared")
	}
}

// The important failure: the replacement album arrives but no track in it can
// be identified as the one being replaced. The original must survive.
func TestReplacementKeepsTheOriginalWhenTheMatchIsAmbiguous(t *testing.T) {
	sc, st, root := replaceEnv(t)
	ctx := context.Background()

	writeTrack(t, root, "Radiohead/Old Rip/01 - Nude.flac",
		testaudio.Tags{Artist: "Radiohead", Album: "Old Rip", Title: "Nude", Track: 1}, 100)
	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("initial scan: %v", err)
	}

	u := mkStoreUser(t, st, "austin")
	old := trackByTitle(t, st, "Nude")

	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: u, Ref: "provider:fake:album", Provider: "fake",
		Artist: "Radiohead", Title: "A Whole Album", ReplacesTrackID: &old.TrackID,
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	// What arrives is a multi-track album with nothing called "Nude" in it —
	// the provider gave a release rather than the song.
	for i, title := range []string{"15 Step", "Bodysnatchers", "Reckoner"} {
		writeTrack(t, root, filepath.Join("Radiohead/A Whole Album", title+".flac"),
			testaudio.Tags{Artist: "Radiohead", Album: "A Whole Album", Title: title}, int64(120+i))
	}

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("second scan: %v", err)
	}
	if res.Replaced != 0 {
		t.Errorf("replaced = %d, want 0 when nothing matches", res.Replaced)
	}

	// The original is untouched, on disk and in the database.
	if _, err := os.Stat(filepath.Join(root, "Radiohead/Old Rip/01 - Nude.flac")); err != nil {
		t.Errorf("the original file was removed: %v", err)
	}
	if _, err := st.TrackByID(ctx, old.TrackID); err != nil {
		t.Errorf("the original track row is gone: %v", err)
	}

	// Given up on permanently, with an explanation, rather than re-matched on
	// every tick for the life of the database.
	got, _ := st.GetRequest(ctx, req.ID)
	if got.ReplacesTrackID != nil {
		t.Error("the replacement should have been abandoned, not retried")
	}
	if got.StatusDetail == "" {
		t.Error("no explanation was recorded for the user")
	}

	// A second scan must not reconsider it.
	res2, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("third scan: %v", err)
	}
	if res2.Replaced != 0 {
		t.Errorf("replaced = %d on a later scan, want 0", res2.Replaced)
	}
}

// Without a deleter the replacement still lands and the original is left
// alone, which is the right way for a deployment with no trash bin to behave.
func TestReplacementWithoutADeleterKeepsBothCopies(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(data, "s.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	quiet := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	sc := library.NewScanner(st, root, quiet) // no deleter
	ctx := context.Background()

	writeTrack(t, root, "Radiohead/Old Rip/01 - Nude.flac",
		testaudio.Tags{Artist: "Radiohead", Album: "Old Rip", Title: "Nude"}, 100)
	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("initial scan: %v", err)
	}
	u := mkStoreUser(t, st, "austin")
	old := trackByTitle(t, st, "Nude")

	if _, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: u, Ref: "provider:fake:better", Provider: "fake",
		Artist: "Radiohead", Title: "Better Rip", ReplacesTrackID: &old.TrackID,
	}); err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	writeTrack(t, root, "Radiohead/Better Rip/01 - Nude.flac",
		testaudio.Tags{Artist: "Radiohead", Album: "Better Rip", Title: "Nude"}, 240)

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("second scan: %v", err)
	}
	// Counted as replaced — the user's playlists and favourites did move — but
	// the file stays.
	if res.Replaced != 1 {
		t.Errorf("replaced = %d, want 1", res.Replaced)
	}
	if _, err := os.Stat(filepath.Join(root, "Radiohead/Old Rip/01 - Nude.flac")); err != nil {
		t.Errorf("the original file should still be there without a deleter: %v", err)
	}
}

func mkStoreUser(t *testing.T, st *store.Store, name string) int64 {
	t.Helper()
	u, err := st.CreateUser(context.Background(), name, "$2a$12$notarealhash", name, true)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return u.ID
}
