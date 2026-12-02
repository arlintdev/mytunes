package library_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/trash"
)

// Deleting is the first destructive operation in the product, so what is
// tested here is mostly what must *not* happen: music must not be unlinked,
// the library must not be left with phantom albums or dangling playlist
// entries, a path that points outside the music root must not be touched, and
// a rescan must not bring back what was deleted.

const testRetention = 30 * 24 * time.Hour

// removerFor builds a scanner and a remover over the same scanned fixture
// tree, which is the arrangement every test here needs: a delete is only
// interesting against a library the scanner has already indexed.
func removerFor(t *testing.T) (*library.Remover, *library.Scanner, *store.Store, string, string) {
	t.Helper()
	root := fixture(t)
	sc, st := newScanner(t, root)

	trashDir := filepath.Join(t.TempDir(), "trash")
	quiet := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
	bin := trash.New(trashDir, root, testRetention, quiet)
	rm := library.NewRemover(st, bin, root, quiet)
	sc = sc.WithSweeper(rm)

	if _, err := sc.Scan(context.Background()); err != nil {
		t.Fatalf("initial scan: %v", err)
	}
	return rm, sc, st, root, trashDir
}

var testActor = library.Actor{ID: 1, Username: "austin"}

// trackNamed finds a track by title. Tests name what they are deleting rather
// than indexing into an array, so a change to the fixture cannot silently make
// a test delete something else.
func trackNamed(t *testing.T, st *store.Store, title string) model.Track {
	t.Helper()
	tracks, _, err := st.ListTracks(context.Background(), 1, store.TrackFilter{}, store.Page{Limit: 200})
	if err != nil {
		t.Fatalf("ListTracks: %v", err)
	}
	for _, tr := range tracks {
		if tr.Title == title {
			return tr
		}
	}
	t.Fatalf("no track titled %q in the library", title)
	return model.Track{}
}

func albumNamed(t *testing.T, st *store.Store, artist, title string) model.Album {
	t.Helper()
	al, err := st.FindAlbum(context.Background(), artist, title)
	if err != nil {
		t.Fatalf("FindAlbum(%q, %q): %v", artist, title, err)
	}
	return *al
}

func stats(t *testing.T, st *store.Store) model.LibraryStats {
	t.Helper()
	s, err := st.Stats(context.Background())
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	return s
}

// --- the cascade ------------------------------------------------------------

// Deleting the only track of an album must take the album with it, and the
// artist too when that was their only album. Without this the library grows
// entries with no tracks behind them that nothing can ever clear.
func TestDeleteTrackCascadesToAlbumAndArtist(t *testing.T) {
	rm, _, st, _, _ := removerFor(t)
	ctx := context.Background()

	// Boards of Canada has one album with one track in the fixture.
	track := trackNamed(t, st, "01 - Ready Lets Go")
	before := stats(t, st)

	removal, err := rm.DeleteTrack(ctx, track.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}

	if removal.Tracks != 1 {
		t.Errorf("tracks removed = %d, want 1", removal.Tracks)
	}
	if removal.Albums != 1 {
		t.Errorf("albums removed = %d, want 1 (the album was emptied)", removal.Albums)
	}
	if removal.Artists != 1 {
		t.Errorf("artists removed = %d, want 1 (the artist had no other album)", removal.Artists)
	}

	after := stats(t, st)
	if after.Tracks != before.Tracks-1 {
		t.Errorf("tracks = %d, want %d", after.Tracks, before.Tracks-1)
	}
	if after.Albums != before.Albums-1 {
		t.Errorf("albums = %d, want %d", after.Albums, before.Albums-1)
	}
	if after.Artists != before.Artists-1 {
		t.Errorf("artists = %d, want %d", after.Artists, before.Artists-1)
	}

	if _, err := st.FindAlbum(ctx, "Boards of Canada", "Geogaddi"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the emptied album is still there: %v", err)
	}
	if _, err := st.GetTrack(ctx, 1, track.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetTrack after delete = %v, want ErrNotFound", err)
	}
}

// The other half of the same rule: an album with tracks left must survive, and
// so must an artist with albums left. A cascade that is too eager is as wrong
// as one that does not happen.
func TestDeleteTrackKeepsAnAlbumThatStillHasTracks(t *testing.T) {
	rm, _, st, _, _ := removerFor(t)
	ctx := context.Background()

	// In Rainbows has two tracks; Radiohead has two albums.
	track := trackNamed(t, st, "15 Step")
	album := albumNamed(t, st, "Radiohead", "In Rainbows")

	removal, err := rm.DeleteTrack(ctx, track.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	if removal.Albums != 0 || removal.Artists != 0 {
		t.Errorf("removed %d album(s) and %d artist(s), want 0 and 0", removal.Albums, removal.Artists)
	}

	if _, _, err := st.GetAlbum(ctx, 1, album.ID); err != nil {
		t.Fatalf("the album was removed although a track remained: %v", err)
	}
	remaining, err := st.AlbumTracks(ctx, 1, album.ID)
	if err != nil {
		t.Fatalf("AlbumTracks: %v", err)
	}
	if len(remaining) != 1 || remaining[0].Title != "Bodysnatchers" {
		t.Errorf("remaining tracks = %+v, want just Bodysnatchers", titles(remaining))
	}
}

// Deleting an album takes every track in it, its cover, and the artist when it
// was their last album.
func TestDeleteAlbumRemovesEveryTrackAndTheCover(t *testing.T) {
	rm, _, st, root, trashDir := removerFor(t)
	ctx := context.Background()

	album := albumNamed(t, st, "Radiohead", "In Rainbows")
	cover := filepath.Join(root, "Radiohead", "In Rainbows", "cover.jpg")
	if _, err := os.Stat(cover); err != nil {
		t.Fatalf("the fixture has no cover to delete: %v", err)
	}

	removal, err := rm.DeleteAlbum(ctx, album.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteAlbum: %v", err)
	}
	if removal.Tracks != 2 {
		t.Errorf("tracks removed = %d, want 2", removal.Tracks)
	}
	if removal.Albums != 1 {
		t.Errorf("albums removed = %d, want 1", removal.Albums)
	}
	// Radiohead still has Kid A.
	if removal.Artists != 0 {
		t.Errorf("artists removed = %d, want 0 (Kid A remains)", removal.Artists)
	}
	// Two tracks and the cover.
	if removal.FilesMoved != 3 {
		t.Errorf("files moved = %d, want 3 (two tracks and cover.jpg)", removal.FilesMoved)
	}

	if _, err := os.Stat(cover); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("cover.jpg is still in the music root: %v", err)
	}
	if got := trashedFiles(t, trashDir); len(got) != 3 {
		t.Errorf("trash holds %d file(s): %v", len(got), got)
	}
}

// A track delete that leaves the album standing must not take the cover with
// it: the remaining tracks would lose their artwork.
func TestDeleteTrackLeavesTheCoverWhenTheAlbumSurvives(t *testing.T) {
	rm, _, st, root, _ := removerFor(t)
	ctx := context.Background()

	track := trackNamed(t, st, "15 Step")
	cover := filepath.Join(root, "Radiohead", "In Rainbows", "cover.jpg")

	removal, err := rm.DeleteTrack(ctx, track.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	if removal.FilesMoved != 1 {
		t.Errorf("files moved = %d, want 1 (the track only)", removal.FilesMoved)
	}
	if _, err := os.Stat(cover); err != nil {
		t.Errorf("cover.jpg went with a track that was not the last: %v", err)
	}
}

// Artwork embedded in the audio file itself is not a separate file, and must
// not be counted — or attempted — as one.
func TestDeleteTrackWithEmbeddedArtMovesOneFile(t *testing.T) {
	rm, _, st, _, _ := removerFor(t)
	ctx := context.Background()

	track := trackNamed(t, st, "Song") // Tagged Art/Embedded, art inside the FLAC
	removal, err := rm.DeleteTrack(ctx, track.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	if removal.FilesMoved != 1 {
		t.Errorf("files moved = %d, want 1: the embedded art is that same file", removal.FilesMoved)
	}
	if removal.FilesMissing != 0 {
		t.Errorf("files missing = %d, want 0", removal.FilesMissing)
	}
}

// --- playlists, favourites, requests ----------------------------------------

// A deleted track must leave no trace in anybody's playlist or favourites, and
// the playlist's ordering must close up behind it rather than keeping a hole.
func TestDeleteTrackClearsPlaylistsAndFavourites(t *testing.T) {
	rm, _, st, _, _ := removerFor(t)
	ctx := context.Background()

	userID := newUser(t, st, "austin", true)
	other := newUser(t, st, "bob", false)

	first := trackNamed(t, st, "15 Step")
	second := trackNamed(t, st, "Bodysnatchers")
	third := trackNamed(t, st, "Everything In Its Right Place")

	pl, err := st.CreatePlaylist(ctx, userID, "Late Night Drive")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	if err := st.AddPlaylistTracks(ctx, userID, pl.ID, []int64{first.ID, second.ID, third.ID}, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}
	// A second user's playlist with the same track, so the delete is shown to
	// clear every playlist and not just the deleter's.
	bobs, err := st.CreatePlaylist(ctx, other, "Bob's")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	if err := st.AddPlaylistTracks(ctx, other, bobs.ID, []int64{second.ID}, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}

	// Favourited by both users, so both favourite rows have to go.
	for _, u := range []int64{userID, other} {
		if err := st.SetFavorite(ctx, u, second.ID, true); err != nil {
			t.Fatalf("SetFavorite: %v", err)
		}
	}
	if err := st.AddHistory(ctx, userID, second.ID, time.Now(), 1000); err != nil {
		t.Fatalf("AddHistory: %v", err)
	}

	removal, err := rm.DeleteTrack(ctx, second.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	if removal.PlaylistEntries != 2 {
		t.Errorf("playlist entries removed = %d, want 2", removal.PlaylistEntries)
	}
	if removal.Favorites != 2 {
		t.Errorf("favourites removed = %d, want 2", removal.Favorites)
	}
	if removal.HistoryEntries != 1 {
		t.Errorf("history entries removed = %d, want 1", removal.HistoryEntries)
	}

	kept, err := st.PlaylistTracks(ctx, userID, pl.ID)
	if err != nil {
		t.Fatalf("PlaylistTracks: %v", err)
	}
	if got := trackIDs(kept); len(got) != 2 || got[0] != first.ID || got[1] != third.ID {
		t.Errorf("playlist tracks = %v, want [%d %d]", got, first.ID, third.ID)
	}
	meta, err := st.GetPlaylist(ctx, userID, pl.ID)
	if err != nil {
		t.Fatalf("GetPlaylist: %v", err)
	}
	if meta.TrackCount != 2 {
		t.Errorf("playlist track_count = %d, want 2", meta.TrackCount)
	}

	// The positions must be 0..n-1 with no gap, or a later insert at a
	// position lands in the wrong place.
	positions := playlistPositions(t, st, pl.ID)
	for i, p := range positions {
		if p != i {
			t.Errorf("playlist positions = %v, want 0..%d with no gaps", positions, len(positions)-1)
			break
		}
	}

	for _, u := range []int64{userID, other} {
		favs, _, err := st.ListFavorites(ctx, u, store.Page{Limit: 50})
		if err != nil {
			t.Fatalf("ListFavorites: %v", err)
		}
		for _, f := range favs {
			if f.ID == second.ID {
				t.Errorf("user %d still has the deleted track as a favourite", u)
			}
		}
	}

	bobsTracks, err := st.PlaylistTracks(ctx, other, bobs.ID)
	if err != nil {
		t.Fatalf("PlaylistTracks(bob): %v", err)
	}
	if len(bobsTracks) != 0 {
		t.Errorf("bob's playlist still holds %d track(s)", len(bobsTracks))
	}
}

// A request that was satisfied by an album must not stay `available` pointing
// at an album that no longer exists — in the app that is a Requests row that
// claims the music is there and leads nowhere.
func TestDeleteResolvesTheRequestThatPointedAtIt(t *testing.T) {
	rm, _, st, _, _ := removerFor(t)
	ctx := context.Background()

	userID := newUser(t, st, "austin", true)
	album := albumNamed(t, st, "Boards of Canada", "Geogaddi")

	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: userID, Ref: "provider:fake:album:geo", Provider: "fake",
		Artist: "Boards of Canada", Title: "Geogaddi",
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	if err := st.MarkRequestAvailable(ctx, req.ID, album.ID, "1 track in the library"); err != nil {
		t.Fatalf("MarkRequestAvailable: %v", err)
	}

	removal, err := rm.DeleteAlbum(ctx, album.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteAlbum: %v", err)
	}
	if len(removal.Requests) != 1 || removal.Requests[0] != req.ID {
		t.Fatalf("requests resolved = %v, want [%d]", removal.Requests, req.ID)
	}

	after, err := st.GetRequest(ctx, req.ID)
	if err != nil {
		t.Fatalf("GetRequest: %v", err)
	}
	if after.Status != model.StateCancelled {
		t.Errorf("request status = %q, want %q", after.Status, model.StateCancelled)
	}
	if after.AlbumID != nil {
		t.Errorf("request still points at album %d", *after.AlbumID)
	}
	if after.StatusDetail == "" {
		t.Error("the cancelled request says nothing about why")
	}
}

// Cancelling rather than failing the request is what lets the same thing be
// asked for again — the partial unique index only blocks *open* duplicates —
// which is precisely what someone who deleted by accident will do next.
func TestTheSameThingCanBeRequestedAgainAfterADelete(t *testing.T) {
	rm, _, st, _, _ := removerFor(t)
	ctx := context.Background()

	userID := newUser(t, st, "austin", true)
	album := albumNamed(t, st, "Boards of Canada", "Geogaddi")

	const ref = "provider:fake:album:geo"
	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: userID, Ref: ref, Provider: "fake",
		Artist: "Boards of Canada", Title: "Geogaddi",
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	if err := st.MarkRequestAvailable(ctx, req.ID, album.ID, "done"); err != nil {
		t.Fatalf("MarkRequestAvailable: %v", err)
	}
	if _, err := rm.DeleteAlbum(ctx, album.ID, testActor); err != nil {
		t.Fatalf("DeleteAlbum: %v", err)
	}

	if _, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: userID, Ref: ref, Provider: "fake",
		Artist: "Boards of Canada", Title: "Geogaddi",
	}); err != nil {
		t.Fatalf("re-requesting a deleted album failed: %v", err)
	}
}

// --- path validation --------------------------------------------------------

// A library row whose path leaves the music root must be refused, not
// followed. The row is the only thing standing between the API and an unlink,
// so "inside the root" is checked against the resolved path and not the
// lexical one.
func TestDeleteRefusesAPathOutsideTheMusicRoot(t *testing.T) {
	rm, _, st, root, _ := removerFor(t)
	ctx := context.Background()

	// Something precious, outside the library, that a bad path could reach.
	outside := filepath.Join(filepath.Dir(root), "not-the-library")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	precious := filepath.Join(outside, "precious.flac")
	if err := os.WriteFile(precious, []byte("do not touch"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	track := trackNamed(t, st, "15 Step")

	for _, tc := range []struct {
		name string
		path string
	}{
		{"climbs out with ..", filepath.Join(root, "Radiohead", "..", "..", "not-the-library", "precious.flac")},
		{"plainly elsewhere", precious},
		{"relative", "Radiohead/In Rainbows/01 - 15 Step.flac"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := setTrackPath(st, track.ID, tc.path); err != nil {
				t.Fatalf("setTrackPath: %v", err)
			}
			_, err := rm.DeleteTrack(ctx, track.ID, testActor)
			if !errors.Is(err, trash.ErrOutsideRoot) {
				t.Fatalf("DeleteTrack = %v, want trash.ErrOutsideRoot", err)
			}
			if _, err := os.Stat(precious); err != nil {
				t.Errorf("the file outside the library was touched: %v", err)
			}
			// Refused means refused: the row stays, so the library still
			// describes what is on disk.
			if _, err := st.GetTrack(ctx, 1, track.ID); err != nil {
				t.Errorf("the track row was removed by a refused delete: %v", err)
			}
		})
	}
}

// A symlink is the subtler escape: the path is lexically inside the root, and
// following it would move a file from anywhere on the filesystem — while
// moving the link itself would leave the audio in place for the next scan to
// re-index.
func TestDeleteNeverFollowsASymlinkOutOfTheRoot(t *testing.T) {
	rm, _, st, root, _ := removerFor(t)
	ctx := context.Background()

	outside := t.TempDir()
	target := filepath.Join(outside, "elsewhere.flac")
	if err := os.WriteFile(target, []byte("not in the library"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	t.Run("a symlinked file", func(t *testing.T) {
		link := filepath.Join(root, "Radiohead", "In Rainbows", "linked.flac")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(link) })

		track := trackNamed(t, st, "15 Step")
		if err := setTrackPath(st, track.ID, link); err != nil {
			t.Fatalf("setTrackPath: %v", err)
		}
		if _, err := rm.DeleteTrack(ctx, track.ID, testActor); !errors.Is(err, trash.ErrOutsideRoot) {
			t.Fatalf("DeleteTrack = %v, want trash.ErrOutsideRoot", err)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Errorf("the symlink itself was moved: %v", err)
		}
		if _, err := os.Stat(target); err != nil {
			t.Errorf("the symlink's target was touched: %v", err)
		}
	})

	t.Run("a symlinked directory above it", func(t *testing.T) {
		linkDir := filepath.Join(root, "Escape")
		if err := os.Symlink(outside, linkDir); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(linkDir) })

		track := trackNamed(t, st, "Bodysnatchers")
		if err := setTrackPath(st, track.ID, filepath.Join(linkDir, "elsewhere.flac")); err != nil {
			t.Fatalf("setTrackPath: %v", err)
		}
		if _, err := rm.DeleteTrack(ctx, track.ID, testActor); !errors.Is(err, trash.ErrOutsideRoot) {
			t.Fatalf("DeleteTrack = %v, want trash.ErrOutsideRoot", err)
		}
		if _, err := os.Stat(target); err != nil {
			t.Errorf("a file reached through a symlinked directory was touched: %v", err)
		}
	})
}

// --- the file is already gone -----------------------------------------------

// A row whose file has vanished — someone deleted it on the server, or a scan
// has not caught up — still has to be deletable. The point of the gesture is
// to make the entry go away, and refusing because the audio is already gone
// would leave the user with a row they cannot remove.
func TestDeleteSucceedsWhenTheFileIsAlreadyGone(t *testing.T) {
	rm, _, st, _, trashDir := removerFor(t)
	ctx := context.Background()

	track := trackNamed(t, st, "01 - Ready Lets Go")
	if err := os.Remove(track.Path); err != nil {
		t.Fatalf("removing the file behind the row: %v", err)
	}

	removal, err := rm.DeleteTrack(ctx, track.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	if removal.Tracks != 1 {
		t.Errorf("tracks removed = %d, want 1", removal.Tracks)
	}
	if removal.FilesMoved != 0 {
		t.Errorf("files moved = %d, want 0", removal.FilesMoved)
	}
	if removal.FilesMissing != 1 {
		t.Errorf("files missing = %d, want 1", removal.FilesMissing)
	}
	if _, err := st.GetTrack(ctx, 1, track.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the row survived: %v", err)
	}
	// Nothing to move means no batch is written, and the manifest of a batch
	// that *is* written records the miss.
	if files := trashedFiles(t, trashDir); len(files) != 0 {
		t.Errorf("trash holds %v, want nothing", files)
	}
}

func TestDeleteUnknownIDIsNotFound(t *testing.T) {
	rm, _, _, _, _ := removerFor(t)
	ctx := context.Background()

	if _, err := rm.DeleteTrack(ctx, 99999, testActor); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteTrack(unknown) = %v, want ErrNotFound", err)
	}
	if _, err := rm.DeleteAlbum(ctx, 99999, testActor); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeleteAlbum(unknown) = %v, want ErrNotFound", err)
	}
}

// --- the thing that makes it stay deleted -----------------------------------

// The scanner indexes whatever audio it finds, so the only thing that keeps a
// deleted track deleted is that its file is no longer in the music root. This
// is the test of that claim: delete, then run the scan that would resurrect it
// and show that it does not.
func TestARescanDoesNotResurrectADeletedTrack(t *testing.T) {
	rm, sc, st, root, _ := removerFor(t)
	ctx := context.Background()

	track := trackNamed(t, st, "15 Step")
	path := track.Path
	before := stats(t, st)

	if _, err := rm.DeleteTrack(ctx, track.ID, testActor); err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the audio is still in the music root: %v", err)
	}

	// A full scan, which is the one that walks the whole tree and adds
	// anything it finds.
	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan after delete: %v", err)
	}
	if res.Added != 0 {
		t.Errorf("the scan added %d track(s) after a delete; it must add none", res.Added)
	}

	after := stats(t, st)
	if after.Tracks != before.Tracks-1 {
		t.Errorf("tracks = %d after delete + rescan, want %d", after.Tracks, before.Tracks-1)
	}
	for _, tr := range allTracks(t, st) {
		if tr.Title == "15 Step" {
			t.Fatalf("the deleted track came back as id %d", tr.ID)
		}
		if tr.Path == path {
			t.Fatalf("a track at the deleted path came back as id %d", tr.ID)
		}
	}

	// And a directory scan of where it used to live, which is the fast path a
	// finished download takes.
	if _, err := sc.ScanPath(ctx, filepath.Dir(path)); err != nil {
		t.Fatalf("ScanPath after delete: %v", err)
	}
	if got := stats(t, st); got.Tracks != before.Tracks-1 {
		t.Errorf("tracks = %d after a directory scan, want %d", got.Tracks, before.Tracks-1)
	}
	_ = root
}

// Deleting an album and then rescanning must leave neither the tracks, the
// album, nor the artist — and the trash must still hold the audio, because the
// recovery story is the entire justification for the design.
func TestADeletedAlbumStaysDeletedAndTheAudioIsRecoverable(t *testing.T) {
	rm, sc, st, _, trashDir := removerFor(t)
	ctx := context.Background()

	album := albumNamed(t, st, "Boards of Canada", "Geogaddi")
	removal, err := rm.DeleteAlbum(ctx, album.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteAlbum: %v", err)
	}

	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if _, err := st.FindAlbum(ctx, "Boards of Canada", "Geogaddi"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the album came back after a rescan: %v", err)
	}

	// The manifest is what a restore works from, so it has to name where every
	// file came from.
	m := readManifest(t, removal.TrashDir)
	if m.Kind != "album" {
		t.Errorf("manifest kind = %q, want \"album\"", m.Kind)
	}
	if len(m.Files) == 0 {
		t.Fatal("the manifest records no files")
	}
	if m.DeletedBy == "" {
		t.Error("the manifest does not say who deleted it")
	}
	for _, f := range m.Files {
		if f.Original == "" || f.Relative == "" {
			t.Errorf("manifest file record is incomplete: %+v", f)
		}
		if _, err := os.Stat(filepath.Join(removal.TrashDir, "files", f.Relative)); err != nil {
			t.Errorf("the trashed copy of %s is not where the manifest says: %v", f.Relative, err)
		}
	}
	if got := trashedFiles(t, trashDir); len(got) != len(m.Files) {
		t.Errorf("trash holds %d file(s), manifest records %d", len(got), len(m.Files))
	}

	// Restoring is a copy back, and the scanner picks it up again — which is
	// the other half of "recoverable" and is worth proving rather than
	// asserting.
	for _, f := range m.Files {
		src := filepath.Join(removal.TrashDir, "files", f.Relative)
		if err := os.MkdirAll(filepath.Dir(f.Original), 0o755); err != nil {
			t.Fatalf("mkdir for restore: %v", err)
		}
		blob, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("reading the trashed file: %v", err)
		}
		if err := os.WriteFile(f.Original, blob, 0o644); err != nil {
			t.Fatalf("restoring %s: %v", f.Original, err)
		}
	}
	if _, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan after restore: %v", err)
	}
	if _, err := st.FindAlbum(ctx, "Boards of Canada", "Geogaddi"); err != nil {
		t.Errorf("a restored album was not re-indexed: %v", err)
	}
}

// --- retention --------------------------------------------------------------

// The retention is enforced on the scan tick. A batch past its expiry goes; a
// fresh one stays, and nothing outside the trash directory is touched.
func TestTheScanTickSweepsExpiredTrashOnly(t *testing.T) {
	rm, sc, st, _, trashDir := removerFor(t)
	ctx := context.Background()

	// Two deletes: one which we then age past its retention, one left fresh.
	old := trackNamed(t, st, "01 - Ready Lets Go")
	oldRemoval, err := rm.DeleteTrack(ctx, old.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	fresh := trackNamed(t, st, "15 Step")
	freshRemoval, err := rm.DeleteTrack(ctx, fresh.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}

	expireBatch(t, oldRemoval.TrashDir, time.Now().Add(-time.Hour))

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.TrashSwept != 1 {
		t.Errorf("trash swept = %d, want 1", res.TrashSwept)
	}
	if _, err := os.Stat(oldRemoval.TrashDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the expired batch is still there: %v", err)
	}
	if _, err := os.Stat(freshRemoval.TrashDir); err != nil {
		t.Errorf("a batch inside its retention was swept: %v", err)
	}
	_ = trashDir
}

// A batch whose manifest is missing or corrupt must still age out, by the
// directory's own mtime, rather than sitting in the bin for ever.
func TestABatchWithNoReadableManifestStillExpires(t *testing.T) {
	rm, sc, st, _, _ := removerFor(t)
	ctx := context.Background()

	track := trackNamed(t, st, "01 - Ready Lets Go")
	removal, err := rm.DeleteTrack(ctx, track.ID, testActor)
	if err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	if err := os.WriteFile(filepath.Join(removal.TrashDir, "manifest.json"),
		[]byte("{ not json"), 0o644); err != nil {
		t.Fatalf("corrupting the manifest: %v", err)
	}
	// Older than the retention by the directory's mtime.
	aged := time.Now().Add(-testRetention - time.Hour)
	if err := os.Chtimes(removal.TrashDir, aged, aged); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	res, err := sc.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.TrashSwept != 1 {
		t.Errorf("trash swept = %d, want 1", res.TrashSwept)
	}
}

// --- concurrency ------------------------------------------------------------

// A scan runs every tick and a provider's finished download triggers more, so
// a delete arriving while one is in flight is routine rather than exotic. The
// two must not corrupt each other: whichever wins, the track ends up gone and
// nothing errors.
func TestDeleteWhileAScanIsRunning(t *testing.T) {
	rm, sc, st, _, _ := removerFor(t)
	ctx := context.Background()

	track := trackNamed(t, st, "15 Step")
	before := stats(t, st)

	var wg sync.WaitGroup
	wg.Add(2)

	var scanErr, delErr error
	go func() {
		defer wg.Done()
		// ErrBusy is a legitimate outcome if the delete's own prune happens to
		// be scanning; it is not a failure.
		if _, err := sc.Scan(ctx); err != nil && !errors.Is(err, library.ErrBusy) {
			scanErr = err
		}
	}()
	go func() {
		defer wg.Done()
		_, delErr = rm.DeleteTrack(ctx, track.ID, testActor)
	}()
	wg.Wait()

	if scanErr != nil {
		t.Errorf("the concurrent scan failed: %v", scanErr)
	}
	if delErr != nil {
		t.Errorf("the concurrent delete failed: %v", delErr)
	}

	// Either order must converge on the same place: the file is out of the
	// music root and the row is gone.
	if _, err := os.Stat(track.Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the audio is still in the music root: %v", err)
	}
	if _, err := st.GetTrack(ctx, 1, track.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the track row survived: %v", err)
	}
	// And a scan afterwards must not add it back.
	if res, err := sc.Scan(ctx); err != nil {
		t.Fatalf("Scan: %v", err)
	} else if res.Added != 0 {
		t.Errorf("a later scan added %d track(s)", res.Added)
	}
	if got := stats(t, st); got.Tracks != before.Tracks-1 {
		t.Errorf("tracks = %d, want %d", got.Tracks, before.Tracks-1)
	}
}

// --- tidiness ---------------------------------------------------------------

// The album and artist directories a delete empties are removed, so the music
// tree does not fill up with skeletons. A directory that still holds anything
// — a stray text file, another album — is left exactly as it was.
func TestEmptyDirectoriesAreRemovedAndOccupiedOnesAreNot(t *testing.T) {
	rm, _, st, root, _ := removerFor(t)
	ctx := context.Background()

	// Boards of Canada/Geogaddi holds only the one track.
	bocAlbum := filepath.Join(root, "Boards of Canada", "Geogaddi")
	bocArtist := filepath.Join(root, "Boards of Canada")
	track := trackNamed(t, st, "01 - Ready Lets Go")
	if _, err := rm.DeleteTrack(ctx, track.ID, testActor); err != nil {
		t.Fatalf("DeleteTrack: %v", err)
	}
	for _, dir := range []string{bocAlbum, bocArtist} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was left behind empty: %v", dir, err)
		}
	}

	// In Rainbows also holds notes.txt, so deleting the album must leave the
	// directory and the file alone.
	album := albumNamed(t, st, "Radiohead", "In Rainbows")
	if _, err := rm.DeleteAlbum(ctx, album.ID, testActor); err != nil {
		t.Fatalf("DeleteAlbum: %v", err)
	}
	notes := filepath.Join(root, "Radiohead", "In Rainbows", "notes.txt")
	if _, err := os.Stat(notes); err != nil {
		t.Errorf("a file this delete had no business touching is gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Radiohead")); err != nil {
		t.Errorf("the artist directory was removed although Kid A remains: %v", err)
	}
	// And the music root itself is never a candidate.
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("the music root was removed: %v", err)
	}
}

// --- helpers ----------------------------------------------------------------

// newUser makes an account. The hash is a placeholder: nothing here logs in,
// and a real bcrypt hash at cost 12 is slow enough to matter in a suite.
func newUser(t *testing.T, st *store.Store, name string, admin bool) int64 {
	t.Helper()
	u, err := st.CreateUser(context.Background(), name, "not-a-real-hash", name, admin)
	if err != nil {
		t.Fatalf("CreateUser(%q): %v", name, err)
	}
	return u.ID
}

func titles(tracks []model.Track) []string {
	out := make([]string, len(tracks))
	for i, t := range tracks {
		out[i] = t.Title
	}
	return out
}

func trackIDs(tracks []model.Track) []int64 {
	out := make([]int64, len(tracks))
	for i, t := range tracks {
		out[i] = t.ID
	}
	return out
}

func allTracks(t *testing.T, st *store.Store) []model.Track {
	t.Helper()
	tracks, _, err := st.ListTracks(context.Background(), 1, store.TrackFilter{}, store.Page{Limit: 200})
	if err != nil {
		t.Fatalf("ListTracks: %v", err)
	}
	return tracks
}

// setTrackPath rewrites a track's recorded path, which is how a corrupt or
// hostile row is simulated without having to produce one on disk.
func setTrackPath(st *store.Store, id int64, path string) error {
	_, err := st.DB().Exec(`UPDATE tracks SET path = ? WHERE id = ?`, path, id)
	return err
}

func playlistPositions(t *testing.T, st *store.Store, playlistID int64) []int {
	t.Helper()
	rows, err := st.DB().Query(
		`SELECT position FROM playlist_tracks WHERE playlist_id = ? ORDER BY position ASC`, playlistID)
	if err != nil {
		t.Fatalf("reading playlist positions: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []int
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, p)
	}
	return out
}

// trashedFiles lists every file under a trash directory's files/ trees, so a
// test can assert on what was actually moved rather than on a count.
func trashedFiles(t *testing.T, trashDir string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(trashDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.IsDir() || !strings.Contains(path, string(filepath.Separator)+"files"+string(filepath.Separator)) {
			return nil
		}
		out = append(out, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walking the trash: %v", err)
	}
	return out
}

func readManifest(t *testing.T, batchDir string) trash.Manifest {
	t.Helper()
	blob, err := os.ReadFile(filepath.Join(batchDir, "manifest.json"))
	if err != nil {
		t.Fatalf("reading the manifest: %v", err)
	}
	var m trash.Manifest
	if err := json.Unmarshal(blob, &m); err != nil {
		t.Fatalf("decoding the manifest: %v", err)
	}
	return m
}

// expireBatch rewrites a batch's manifest so the sweeper sees it as expired,
// which is how the retention is tested without waiting thirty days.
func expireBatch(t *testing.T, batchDir string, at time.Time) {
	t.Helper()
	m := readManifest(t, batchDir)
	m.ExpiresAt = at
	blob, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("encoding the manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(batchDir, "manifest.json"), blob, 0o644); err != nil {
		t.Fatalf("writing the manifest: %v", err)
	}
}
