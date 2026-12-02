package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite" // the same pure-Go driver the store uses

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

func newStore(t *testing.T) *store.Store {
	t.Helper()
	// A file-backed database in a temp dir, so each test is isolated and the
	// real WAL/pragma path is exercised rather than a special in-memory mode.
	path := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func mkUser(t *testing.T, st *store.Store, name string, admin bool) *model.User {
	t.Helper()
	u, err := st.CreateUser(context.Background(), name, "$2a$12$notarealhash", name, admin)
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", name, err)
	}
	return u
}

// mkTracks creates n tracks in one album and returns their ids in order.
func mkTracks(t *testing.T, st *store.Store, artist, album string, n int) []int64 {
	t.Helper()
	ctx := context.Background()
	var ids []int64
	for i := 1; i <= n; i++ {
		_, err := st.UpsertTrack(ctx, store.TrackFile{
			Path:      fmt.Sprintf("/music/%s/%s/%02d.flac", artist, album, i),
			Artist:    artist,
			AlbumArt:  artist,
			Album:     album,
			Title:     fmt.Sprintf("Track %d", i),
			Number:    i,
			Disc:      1,
			DurationS: 60 + i,
			Format:    "flac",
			ModTime:   time.Now(),
			Size:      int64(1000 * i),
		})
		if err != nil {
			t.Fatalf("UpsertTrack: %v", err)
		}
	}

	tracks, _, err := st.ListTracks(ctx, 1, store.TrackFilter{}, store.Page{Limit: 200})
	if err != nil {
		t.Fatalf("ListTracks: %v", err)
	}
	for _, tr := range tracks {
		if tr.Album == album {
			ids = append(ids, tr.ID)
		}
	}
	if len(ids) != n {
		t.Fatalf("created %d tracks but found %d", n, len(ids))
	}
	return ids
}

func TestCreateUserRejectsDuplicateUsernames(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	mkUser(t, st, "austin", true)

	_, err := st.CreateUser(ctx, "austin", "h", "Austin", false)
	if !errors.Is(err, store.ErrConflict) {
		t.Errorf("duplicate username = %v, want ErrConflict", err)
	}
	// Usernames are case-insensitively unique: "Austin" is the same account.
	_, err = st.CreateUser(ctx, "AUSTIN", "h", "Austin", false)
	if !errors.Is(err, store.ErrConflict) {
		t.Errorf("case-variant username = %v, want ErrConflict", err)
	}
}

func TestUserLookupIsCaseInsensitive(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	mkUser(t, st, "austin", true)

	for _, name := range []string{"austin", "Austin", "AUSTIN"} {
		rec, err := st.UserByUsername(ctx, name)
		if err != nil {
			t.Errorf("UserByUsername(%q): %v", name, err)
			continue
		}
		if rec.Username != "austin" {
			t.Errorf("UserByUsername(%q) returned %q", name, rec.Username)
		}
	}

	if _, err := st.UserByUsername(ctx, "nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("UserByUsername(nobody) = %v, want ErrNotFound", err)
	}
}

func TestRefreshTokenRotation(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)

	expires := time.Now().Add(30 * 24 * time.Hour)
	if err := st.StoreRefreshToken(ctx, user.ID, "hash-one", expires); err != nil {
		t.Fatalf("StoreRefreshToken: %v", err)
	}

	// First use succeeds and records the successor.
	rot, err := rotate(t, st, "hash-one", "hash-two", 0)
	if err != nil {
		t.Fatalf("first rotation: %v", err)
	}
	if rot.UserID != user.ID {
		t.Errorf("token belongs to user %d, want %d", rot.UserID, user.ID)
	}
	if rot.Replay {
		t.Error("the first use of a token was reported as a replay")
	}
	if rot.SuccessorID == 0 {
		t.Error("the rotation recorded no successor")
	}

	// The successor is usable in its turn.
	if _, err := rotate(t, st, "hash-two", "hash-three", 0); err != nil {
		t.Fatalf("rotating the successor: %v", err)
	}

	// Second use of the original must fail: that is what rotation means.
	if _, err := rotate(t, st, "hash-one", "nope", 0); !errors.Is(err, store.ErrTokenReuse) {
		t.Errorf("reusing a rotated token = %v, want ErrTokenReuse", err)
	}
}

// rotate exchanges presented for successor with the given grace window.
func rotate(t *testing.T, st *store.Store, presented, successor string, grace time.Duration) (*store.RotateResult, error) {
	t.Helper()
	return st.RotateRefreshToken(context.Background(), store.Rotation{
		PresentedHash: presented,
		SuccessorHash: successor,
		ExpiresAt:     time.Now().Add(30 * 24 * time.Hour),
		Grace:         grace,
	})
}

// The bug: the iOS app fires several requests at once on resume, they all see
// an expired access token, and they all refresh with the same stored token. The
// first rotates it; the rest look exactly like a replay and used to destroy the
// session. Inside the grace window they must instead be told about the
// successor that already exists.
func TestImmediatePredecessorInsideTheGraceWindowIsNotReuse(t *testing.T) {
	st := newStore(t)
	user := mkUser(t, st, "austin", false)

	if err := st.StoreRefreshToken(context.Background(), user.ID, "a",
		time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("StoreRefreshToken: %v", err)
	}

	first, err := rotate(t, st, "a", "b", time.Minute)
	if err != nil {
		t.Fatalf("first rotation: %v", err)
	}

	second, err := rotate(t, st, "a", "c", time.Minute)
	if err != nil {
		t.Fatalf("replay inside the grace window = %v, want it answered", err)
	}
	if !second.Replay {
		t.Error("a replay inside the window was not reported as one")
	}
	if second.SuccessorID != first.SuccessorID {
		t.Errorf("the replay points at successor %d, want the live one %d",
			second.SuccessorID, first.SuccessorID)
	}

	// Nothing was minted for the replay, and nothing was revoked: the live
	// token still works.
	if _, err := rotate(t, st, "c", "nope", time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the replay's own successor hash exists; want nothing minted (%v)", err)
	}
	if _, err := rotate(t, st, "b", "d", time.Minute); err != nil {
		t.Errorf("the live token stopped working after a racing replay: %v", err)
	}
}

// The other half of the same rule: the window must not weaken reuse detection.
func TestGenuineReuseStillRevokesTheChain(t *testing.T) {
	ctx := context.Background()

	t.Run("outside the window", func(t *testing.T) {
		st := newStore(t)
		user := mkUser(t, st, "austin", false)
		if err := st.StoreRefreshToken(ctx, user.ID, "a", time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("StoreRefreshToken: %v", err)
		}
		if _, err := rotate(t, st, "a", "b", 20*time.Millisecond); err != nil {
			t.Fatalf("first rotation: %v", err)
		}

		time.Sleep(40 * time.Millisecond)

		if _, err := rotate(t, st, "a", "c", 20*time.Millisecond); !errors.Is(err, store.ErrTokenReuse) {
			t.Errorf("replay after the window = %v, want ErrTokenReuse", err)
		}
		if _, err := rotate(t, st, "b", "d", 20*time.Millisecond); !errors.Is(err, store.ErrTokenReuse) {
			t.Errorf("the live token survived a replay outside the window (%v); the "+
				"whole chain must be revoked", err)
		}
	})

	t.Run("older than the immediate predecessor", func(t *testing.T) {
		// a -> b -> c, then "a" turns up. No single client's concurrent burst
		// can produce that: it is two steps behind the live token, so the
		// window must not cover it however recent it is.
		st := newStore(t)
		user := mkUser(t, st, "austin", false)
		if err := st.StoreRefreshToken(ctx, user.ID, "a", time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("StoreRefreshToken: %v", err)
		}
		if _, err := rotate(t, st, "a", "b", time.Hour); err != nil {
			t.Fatalf("a -> b: %v", err)
		}
		if _, err := rotate(t, st, "b", "c", time.Hour); err != nil {
			t.Fatalf("b -> c: %v", err)
		}

		if _, err := rotate(t, st, "a", "x", time.Hour); !errors.Is(err, store.ErrTokenReuse) {
			t.Errorf("replay of a two-step-old token = %v, want ErrTokenReuse", err)
		}
		if _, err := rotate(t, st, "c", "y", time.Hour); !errors.Is(err, store.ErrTokenReuse) {
			t.Errorf("the live token survived (%v); replaying anything older than "+
				"the immediate predecessor must revoke the chain", err)
		}
	})

	t.Run("a token revoked by logout", func(t *testing.T) {
		// Revoked but never exchanged: it has no successor, so it cannot be a
		// racing refresh.
		st := newStore(t)
		user := mkUser(t, st, "austin", false)
		if err := st.StoreRefreshToken(ctx, user.ID, "a", time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("StoreRefreshToken: %v", err)
		}
		if err := st.RevokeRefreshToken(ctx, "a"); err != nil {
			t.Fatalf("RevokeRefreshToken: %v", err)
		}
		if _, err := rotate(t, st, "a", "b", time.Hour); !errors.Is(err, store.ErrTokenReuse) {
			t.Errorf("rotating a logged-out token = %v, want ErrTokenReuse", err)
		}
	})
}

// Concurrent refreshes with the same token must leave exactly one live chain:
// one of them rotates, every other is told to use that same successor, and no
// extra token is minted.
func TestConcurrentRotationsYieldOneChain(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)

	if err := st.StoreRefreshToken(ctx, user.ID, "a", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("StoreRefreshToken: %v", err)
	}

	const racers = 8
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		results []*store.RotateResult
		errs    []error
	)
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			res, err := st.RotateRefreshToken(ctx, store.Rotation{
				PresentedHash: "a",
				SuccessorHash: fmt.Sprintf("successor-%d", i),
				ExpiresAt:     time.Now().Add(time.Hour),
				Grace:         time.Minute,
			})
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			results = append(results, res)
		}(i)
	}
	close(start)
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("%d of %d concurrent refreshes failed: %v", len(errs), racers, errs)
	}
	rotations, replays, successor := 0, 0, int64(0)
	for _, res := range results {
		if res.Replay {
			replays++
		} else {
			rotations++
			successor = res.SuccessorID
		}
	}
	if rotations != 1 {
		t.Errorf("%d of %d concurrent refreshes rotated the token, want exactly 1",
			rotations, racers)
	}
	if replays != racers-1 {
		t.Errorf("%d replays, want %d", replays, racers-1)
	}
	for _, res := range results {
		if res.SuccessorID != successor {
			t.Errorf("a racing refresh was pointed at successor %d, want the one "+
				"live chain %d", res.SuccessorID, successor)
		}
	}

	// Exactly one unrevoked token remains for the user.
	var live int
	if err := st.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM refresh_tokens WHERE user_id = ? AND revoked_at IS NULL`,
		user.ID).Scan(&live); err != nil {
		t.Fatalf("counting live tokens: %v", err)
	}
	if live != 1 {
		t.Errorf("%d live refresh tokens after a concurrent burst, want 1", live)
	}
}

func TestReusingARotatedTokenRevokesTheFamily(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)

	// Three independent sessions — three logins, not a chain.
	expires := time.Now().Add(time.Hour)
	for _, h := range []string{"a", "b", "c"} {
		if err := st.StoreRefreshToken(ctx, user.ID, h, expires); err != nil {
			t.Fatalf("StoreRefreshToken: %v", err)
		}
	}

	// Rotate "a", then replay it with the window off. Replay means either a bug
	// or a stolen token, so every live token for that user is revoked.
	if _, err := rotate(t, st, "a", "a2", 0); err != nil {
		t.Fatalf("rotating a: %v", err)
	}
	if _, err := rotate(t, st, "a", "a3", 0); !errors.Is(err, store.ErrTokenReuse) {
		t.Fatalf("replay of a = %v, want ErrTokenReuse", err)
	}

	for _, h := range []string{"a2", "b", "c"} {
		if _, err := rotate(t, st, h, h+"-next", 0); !errors.Is(err, store.ErrTokenReuse) {
			t.Errorf("token %q still works after a replay was detected; want the "+
				"whole family revoked", h)
		}
	}
}

func TestExpiredRefreshTokenIsRejected(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)

	if err := st.StoreRefreshToken(ctx, user.ID, "old", time.Now().Add(-time.Minute)); err != nil {
		t.Fatalf("StoreRefreshToken: %v", err)
	}
	if _, err := rotate(t, st, "old", "new", time.Hour); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("expired token = %v, want ErrNotFound", err)
	}
}

func TestRevokeRefreshTokenIsIdempotentAndSilent(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)

	if err := st.StoreRefreshToken(ctx, user.ID, "tok", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("StoreRefreshToken: %v", err)
	}
	for range 3 {
		if err := st.RevokeRefreshToken(ctx, "tok"); err != nil {
			t.Fatalf("RevokeRefreshToken: %v", err)
		}
	}
	// Revoking a token that never existed must not report an error, or logout
	// becomes an oracle for valid tokens.
	if err := st.RevokeRefreshToken(ctx, "never-existed"); err != nil {
		t.Errorf("RevokeRefreshToken(unknown) = %v, want nil", err)
	}
	if _, err := rotate(t, st, "tok", "tok2", 0); !errors.Is(err, store.ErrTokenReuse) {
		t.Errorf("revoked token = %v, want ErrTokenReuse", err)
	}
}

// --- playlists --------------------------------------------------------------

func playlistOrder(t *testing.T, st *store.Store, userID, plID int64) []int64 {
	t.Helper()
	tracks, err := st.PlaylistTracks(context.Background(), userID, plID)
	if err != nil {
		t.Fatalf("PlaylistTracks: %v", err)
	}
	out := make([]int64, len(tracks))
	for i, tr := range tracks {
		out[i] = tr.ID
	}
	return out
}

func equalIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPlaylistAppendAndInsertOrdering(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	ids := mkTracks(t, st, "Radiohead", "In Rainbows", 5)

	pl, err := st.CreatePlaylist(ctx, user.ID, "Favourites")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}

	tests := []struct {
		name     string
		add      []int64
		position *int
		want     []int64
	}{
		{
			name: "append to an empty playlist",
			add:  []int64{ids[0], ids[1]},
			want: []int64{ids[0], ids[1]},
		},
		{
			name: "nil position appends",
			add:  []int64{ids[2]},
			want: []int64{ids[0], ids[1], ids[2]},
		},
		{
			name:     "position 0 inserts at the front",
			add:      []int64{ids[3]},
			position: intp(0),
			want:     []int64{ids[3], ids[0], ids[1], ids[2]},
		},
		{
			name:     "position in the middle shifts the rest right",
			add:      []int64{ids[4]},
			position: intp(2),
			want:     []int64{ids[3], ids[0], ids[4], ids[1], ids[2]},
		},
		{
			name:     "a position past the end appends rather than failing",
			add:      []int64{ids[0]},
			position: intp(999),
			want:     []int64{ids[3], ids[0], ids[4], ids[1], ids[2], ids[0]},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, tc.add, tc.position); err != nil {
				t.Fatalf("AddPlaylistTracks: %v", err)
			}
			if got := playlistOrder(t, st, user.ID, pl.ID); !equalIDs(got, tc.want) {
				t.Errorf("order = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlaylistMultipleTracksInsertedKeepTheirRelativeOrder(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	ids := mkTracks(t, st, "Radiohead", "Kid A", 4)

	pl, _ := st.CreatePlaylist(ctx, user.ID, "P")
	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, []int64{ids[0], ids[1]}, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}
	// Insert two at once at position 1; they must land adjacent and in order.
	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, []int64{ids[2], ids[3]}, intp(1)); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}

	want := []int64{ids[0], ids[2], ids[3], ids[1]}
	if got := playlistOrder(t, st, user.ID, pl.ID); !equalIDs(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestPlaylistRemoveClosesTheGap(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	ids := mkTracks(t, st, "Radiohead", "Amnesiac", 4)

	pl, _ := st.CreatePlaylist(ctx, user.ID, "P")
	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, ids, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}

	if err := st.RemovePlaylistTrack(ctx, user.ID, pl.ID, ids[1]); err != nil {
		t.Fatalf("RemovePlaylistTrack: %v", err)
	}
	want := []int64{ids[0], ids[2], ids[3]}
	if got := playlistOrder(t, st, user.ID, pl.ID); !equalIDs(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}

	// Positions must now be dense, which an insert at the end proves.
	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, []int64{ids[1]}, intp(1)); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}
	want = []int64{ids[0], ids[1], ids[2], ids[3]}
	if got := playlistOrder(t, st, user.ID, pl.ID); !equalIDs(got, want) {
		t.Errorf("after reinsert, order = %v, want %v", got, want)
	}

	if err := st.RemovePlaylistTrack(ctx, user.ID, pl.ID, 99999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("removing a track that is not in the playlist = %v, want ErrNotFound", err)
	}
}

func TestPlaylistReorder(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	ids := mkTracks(t, st, "Radiohead", "OK Computer", 3)

	pl, _ := st.CreatePlaylist(ctx, user.ID, "P")
	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, ids, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}

	reversed := []int64{ids[2], ids[1], ids[0]}
	if err := st.ReorderPlaylist(ctx, user.ID, pl.ID, reversed); err != nil {
		t.Fatalf("ReorderPlaylist: %v", err)
	}
	if got := playlistOrder(t, st, user.ID, pl.ID); !equalIDs(got, reversed) {
		t.Errorf("order = %v, want %v", got, reversed)
	}

	// A reorder must be a permutation of the current membership. Anything else
	// would silently add or drop tracks, so it is rejected.
	bad := []struct {
		name  string
		order []int64
	}{
		{"too short", []int64{ids[0], ids[1]}},
		{"too long", []int64{ids[0], ids[1], ids[2], ids[0]}},
		{"contains a track that is not a member", []int64{ids[0], ids[1], 99999}},
		{"duplicates a member", []int64{ids[0], ids[0], ids[1]}},
		{"empty", []int64{}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			err := st.ReorderPlaylist(ctx, user.ID, pl.ID, tc.order)
			if !errors.Is(err, store.ErrBadInput) {
				t.Errorf("ReorderPlaylist(%v) = %v, want ErrBadInput", tc.order, err)
			}
			// And the existing order must be untouched.
			if got := playlistOrder(t, st, user.ID, pl.ID); !equalIDs(got, reversed) {
				t.Errorf("a rejected reorder changed the playlist to %v", got)
			}
		})
	}
}

func TestPlaylistReorderHandlesDuplicateMembers(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	ids := mkTracks(t, st, "Radiohead", "Hail to the Thief", 2)

	pl, _ := st.CreatePlaylist(ctx, user.ID, "P")
	// The same track twice is legal in a playlist.
	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, []int64{ids[0], ids[1], ids[0]}, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}

	want := []int64{ids[0], ids[0], ids[1]}
	if err := st.ReorderPlaylist(ctx, user.ID, pl.ID, want); err != nil {
		t.Fatalf("ReorderPlaylist with a duplicate: %v", err)
	}
	if got := playlistOrder(t, st, user.ID, pl.ID); !equalIDs(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestPlaylistsAreScopedToTheirOwner(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	austin := mkUser(t, st, "austin", false)
	bob := mkUser(t, st, "bob", false)
	ids := mkTracks(t, st, "Radiohead", "The Bends", 2)

	pl, _ := st.CreatePlaylist(ctx, austin.ID, "Austin's")

	// Another user's playlist reads as absent, not forbidden, so ids are not
	// enumerable.
	if _, err := st.GetPlaylist(ctx, bob.ID, pl.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("GetPlaylist as another user = %v, want ErrNotFound", err)
	}
	if err := st.AddPlaylistTracks(ctx, bob.ID, pl.ID, ids, nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("AddPlaylistTracks as another user = %v, want ErrNotFound", err)
	}
	if err := st.ReorderPlaylist(ctx, bob.ID, pl.ID, ids); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ReorderPlaylist as another user = %v, want ErrNotFound", err)
	}
	if err := st.RenamePlaylist(ctx, bob.ID, pl.ID, "Bob's now"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RenamePlaylist as another user = %v, want ErrNotFound", err)
	}
	if err := st.DeletePlaylist(ctx, bob.ID, pl.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("DeletePlaylist as another user = %v, want ErrNotFound", err)
	}

	// Bob's listing must not show it.
	lists, total, err := st.ListPlaylists(ctx, bob.ID, store.Page{})
	if err != nil {
		t.Fatalf("ListPlaylists: %v", err)
	}
	if total != 0 || len(lists) != 0 {
		t.Errorf("bob sees %d playlists, want 0", total)
	}
}

func TestPlaylistRejectsUnknownTracks(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	pl, _ := st.CreatePlaylist(ctx, user.ID, "P")

	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, []int64{4242}, nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("adding an unknown track = %v, want ErrNotFound", err)
	}
	if got := playlistOrder(t, st, user.ID, pl.ID); len(got) != 0 {
		t.Errorf("the failed add left %v behind", got)
	}
}

func TestPlaylistCountsAndDuration(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	ids := mkTracks(t, st, "Radiohead", "A Moon Shaped Pool", 3) // 61 + 62 + 63 s

	pl, _ := st.CreatePlaylist(ctx, user.ID, "P")
	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, ids, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}

	got, err := st.GetPlaylist(ctx, user.ID, pl.ID)
	if err != nil {
		t.Fatalf("GetPlaylist: %v", err)
	}
	if got.TrackCount != 3 {
		t.Errorf("track_count = %d, want 3", got.TrackCount)
	}
	if got.DurationS != 61+62+63 {
		t.Errorf("duration_s = %d, want %d", got.DurationS, 61+62+63)
	}
	// §6: the Playlist object carries its owner.
	if got.OwnerID != user.ID {
		t.Errorf("owner_id = %d, want %d", got.OwnerID, user.ID)
	}
}

func TestDeletingATrackRemovesItFromPlaylists(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	ids := mkTracks(t, st, "Radiohead", "Pablo Honey", 3)

	pl, _ := st.CreatePlaylist(ctx, user.ID, "P")
	if err := st.AddPlaylistTracks(ctx, user.ID, pl.ID, ids, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}

	// A file vanishing from disk must not leave a dangling playlist entry.
	if _, err := st.DeleteTracks(ctx, []int64{ids[1]}); err != nil {
		t.Fatalf("DeleteTracks: %v", err)
	}
	want := []int64{ids[0], ids[2]}
	if got := playlistOrder(t, st, user.ID, pl.ID); !equalIDs(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// --- favourites and history -------------------------------------------------

func TestFavouritesArePerUser(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	austin := mkUser(t, st, "austin", false)
	bob := mkUser(t, st, "bob", false)
	ids := mkTracks(t, st, "Radiohead", "In Rainbows", 2)

	if err := st.SetFavorite(ctx, austin.ID, ids[0], true); err != nil {
		t.Fatalf("SetFavorite: %v", err)
	}
	// Setting it twice is idempotent.
	if err := st.SetFavorite(ctx, austin.ID, ids[0], true); err != nil {
		t.Fatalf("SetFavorite twice: %v", err)
	}

	favs, total, err := st.ListFavorites(ctx, austin.ID, store.Page{})
	if err != nil {
		t.Fatalf("ListFavorites: %v", err)
	}
	if total != 1 || len(favs) != 1 || favs[0].ID != ids[0] {
		t.Errorf("austin's favourites = %+v (total %d), want just track %d", favs, total, ids[0])
	}

	_, bobTotal, err := st.ListFavorites(ctx, bob.ID, store.Page{})
	if err != nil {
		t.Fatalf("ListFavorites(bob): %v", err)
	}
	if bobTotal != 0 {
		t.Errorf("bob has %d favourites, want 0", bobTotal)
	}

	// The per-user flag must show up on the track listing too.
	tracks, _, err := st.ListTracks(ctx, austin.ID, store.TrackFilter{}, store.Page{})
	if err != nil {
		t.Fatalf("ListTracks: %v", err)
	}
	for _, tr := range tracks {
		want := tr.ID == ids[0]
		if tr.Favorite != want {
			t.Errorf("track %d favorite = %v, want %v", tr.ID, tr.Favorite, want)
		}
	}

	if err := st.SetFavorite(ctx, austin.ID, ids[0], false); err != nil {
		t.Fatalf("un-favourite: %v", err)
	}
	if _, total, _ := st.ListFavorites(ctx, austin.ID, store.Page{}); total != 0 {
		t.Errorf("after removal austin has %d favourites, want 0", total)
	}
}

// --- requests ---------------------------------------------------------------

func TestRequestConflictOnlyAppliesToOpenRequests(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	ref := "provider:fake:album:a1"

	nr := store.NewRequest{
		UserID: user.ID, Ref: ref, Provider: "fake",
		Artist: "Radiohead", Title: "In Rainbows", Status: model.StatePending,
	}
	first, err := st.CreateRequest(ctx, nr)
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	// §4: 409 if this user already has an *open* request for the same ref.
	if _, err := st.CreateRequest(ctx, nr); !errors.Is(err, store.ErrConflict) {
		t.Errorf("duplicate open request = %v, want ErrConflict", err)
	}

	// Another user may request the same thing.
	bob := mkUser(t, st, "bob", false)
	bobReq := nr
	bobReq.UserID = bob.ID
	if _, err := st.CreateRequest(ctx, bobReq); err != nil {
		t.Errorf("another user requesting the same ref: %v", err)
	}

	// Once the first request has failed, a retry must be allowed.
	msg := "no seeders"
	if err := st.UpdateRequestStatus(ctx, first.ID, store.StatusUpdate{
		Status: model.StateFailed, Error: &msg,
	}); err != nil {
		t.Fatalf("UpdateRequestStatus: %v", err)
	}
	if _, err := st.CreateRequest(ctx, nr); err != nil {
		t.Errorf("retrying after a failure: %v, want success", err)
	}
}

func TestProgressIsNilOutsideDownloading(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)

	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: user.ID, Ref: "provider:fake:album:a1", Provider: "fake",
		Artist: "A", Title: "T", Status: model.StatePending,
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	half := 0.5
	tests := []struct {
		state        model.RequestState
		wantProgress bool
	}{
		{model.StatePending, false},
		{model.StateSearching, false},
		{model.StateDownloading, true},
		{model.StateImporting, false},
		{model.StateAvailable, false},
		{model.StateFailed, false},
		{model.StateCancelled, false},
	}

	for _, tc := range tests {
		t.Run(string(tc.state), func(t *testing.T) {
			// Always *offer* a progress value; the store must drop it for
			// every state but downloading, as §4 promises clients.
			if err := st.UpdateRequestStatus(ctx, req.ID, store.StatusUpdate{
				Status:   tc.state,
				Progress: &half,
			}); err != nil {
				t.Fatalf("UpdateRequestStatus: %v", err)
			}
			got, err := st.GetRequest(ctx, req.ID)
			if err != nil {
				t.Fatalf("GetRequest: %v", err)
			}
			if tc.wantProgress && got.Progress == nil {
				t.Errorf("state %q: progress = nil, want 0.5", tc.state)
			}
			if !tc.wantProgress && got.Progress != nil {
				t.Errorf("state %q: progress = %v, want nil", tc.state, *got.Progress)
			}
		})
	}
}

func TestErrorIsOnlyKeptForFailedRequests(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)

	req, _ := st.CreateRequest(ctx, store.NewRequest{
		UserID: user.ID, Ref: "provider:fake:album:a1", Provider: "fake",
		Artist: "A", Title: "T", Status: model.StatePending,
	})

	msg := "no seeders"
	if err := st.UpdateRequestStatus(ctx, req.ID, store.StatusUpdate{
		Status: model.StateFailed, Error: &msg,
	}); err != nil {
		t.Fatalf("UpdateRequestStatus: %v", err)
	}
	got, _ := st.GetRequest(ctx, req.ID)
	if got.Error == nil || *got.Error != msg {
		t.Errorf("error = %v, want %q", got.Error, msg)
	}

	// A later success must clear it.
	if err := st.UpdateRequestStatus(ctx, req.ID, store.StatusUpdate{
		Status: model.StateDownloading, Error: &msg,
	}); err != nil {
		t.Fatalf("UpdateRequestStatus: %v", err)
	}
	got, _ = st.GetRequest(ctx, req.ID)
	if got.Error != nil {
		t.Errorf("error = %q on a downloading request, want nil", *got.Error)
	}
}

func TestOpenRequestsExcludesTerminalStates(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)

	states := []model.RequestState{
		model.StatePending, model.StateSearching, model.StateDownloading,
		model.StateImporting, model.StateAvailable, model.StateFailed,
		model.StateCancelled,
	}
	for i, state := range states {
		req, err := st.CreateRequest(ctx, store.NewRequest{
			UserID: user.ID, Ref: fmt.Sprintf("provider:fake:album:a%d", i),
			Provider: "fake", Artist: "A", Title: fmt.Sprintf("T%d", i),
			Status: model.StatePending,
		})
		if err != nil {
			t.Fatalf("CreateRequest: %v", err)
		}
		if err := st.UpdateRequestStatus(ctx, req.ID, store.StatusUpdate{Status: state}); err != nil {
			t.Fatalf("UpdateRequestStatus: %v", err)
		}
	}

	open, err := st.OpenRequests(ctx)
	if err != nil {
		t.Fatalf("OpenRequests: %v", err)
	}
	if len(open) != 4 {
		t.Fatalf("OpenRequests returned %d, want 4 (pending, searching, downloading, importing)", len(open))
	}
	for _, req := range open {
		if req.Status.Terminal() {
			t.Errorf("OpenRequests included a %q request", req.Status)
		}
	}
}

func TestListRequestsFilters(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	austin := mkUser(t, st, "austin", false)
	bob := mkUser(t, st, "bob", false)

	for i, u := range []int64{austin.ID, austin.ID, bob.ID} {
		req, err := st.CreateRequest(ctx, store.NewRequest{
			UserID: u, Ref: fmt.Sprintf("provider:fake:album:a%d", i),
			Provider: "fake", Artist: "A", Title: fmt.Sprintf("T%d", i),
			Status: model.StatePending,
		})
		if err != nil {
			t.Fatalf("CreateRequest: %v", err)
		}
		if i == 0 {
			if err := st.UpdateRequestStatus(ctx, req.ID, store.StatusUpdate{
				Status: model.StateAvailable,
			}); err != nil {
				t.Fatalf("UpdateRequestStatus: %v", err)
			}
		}
	}

	// One user's own requests.
	_, total, err := st.ListRequests(ctx, store.RequestFilter{UserID: &austin.ID}, store.Page{})
	if err != nil {
		t.Fatalf("ListRequests: %v", err)
	}
	if total != 2 {
		t.Errorf("austin's requests = %d, want 2", total)
	}

	// Every user's requests (the admin `all=true` path).
	_, total, err = st.ListRequests(ctx, store.RequestFilter{}, store.Page{})
	if err != nil {
		t.Fatalf("ListRequests: %v", err)
	}
	if total != 3 {
		t.Errorf("all requests = %d, want 3", total)
	}

	// Filtered by status.
	_, total, err = st.ListRequests(ctx, store.RequestFilter{
		Statuses: []model.RequestState{model.StateAvailable},
	}, store.Page{})
	if err != nil {
		t.Fatalf("ListRequests: %v", err)
	}
	if total != 1 {
		t.Errorf("available requests = %d, want 1", total)
	}
}

func TestMarkRequestAvailableSetsAlbumID(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	user := mkUser(t, st, "austin", false)
	mkTracks(t, st, "Radiohead", "In Rainbows", 2)

	album, err := st.FindAlbum(ctx, "Radiohead", "In Rainbows")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}

	req, _ := st.CreateRequest(ctx, store.NewRequest{
		UserID: user.ID, Ref: "provider:fake:album:a1", Provider: "fake",
		Artist: "Radiohead", Title: "In Rainbows", Status: model.StatePending,
	})

	if err := st.MarkRequestAvailable(ctx, req.ID, album.ID, "2 tracks"); err != nil {
		t.Fatalf("MarkRequestAvailable: %v", err)
	}
	got, _ := st.GetRequest(ctx, req.ID)
	if got.Status != model.StateAvailable {
		t.Errorf("status = %q, want available", got.Status)
	}
	if got.AlbumID == nil || *got.AlbumID != album.ID {
		t.Errorf("album_id = %v, want %d", got.AlbumID, album.ID)
	}
}

// --- library listing --------------------------------------------------------

func TestPaginationCapsAndDefaults(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	mkTracks(t, st, "Radiohead", "Big Album", 60)

	tests := []struct {
		name string
		page store.Page
		want int
	}{
		{"zero limit uses the default of 50", store.Page{}, 50},
		{"an explicit limit is honoured", store.Page{Limit: 10}, 10},
		{"a limit above the cap is clamped to 200", store.Page{Limit: 5000}, 60},
		{"offset skips", store.Page{Limit: 50, Offset: 55}, 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tracks, total, err := st.ListTracks(ctx, 1, store.TrackFilter{}, tc.page)
			if err != nil {
				t.Fatalf("ListTracks: %v", err)
			}
			if total != 60 {
				t.Errorf("total = %d, want 60", total)
			}
			if len(tracks) != tc.want {
				t.Errorf("got %d tracks, want %d", len(tracks), tc.want)
			}
		})
	}
}

func TestTrackSearchMatchesTitleAlbumAndArtist(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	mkTracks(t, st, "Radiohead", "In Rainbows", 2)
	mkTracks(t, st, "Boards of Canada", "Geogaddi", 2)

	tests := []struct {
		q    string
		want int
	}{
		{"radiohead", 2},
		{"RADIOHEAD", 2},
		{"geogaddi", 2},
		{"track 1", 2},
		{"nothing here", 0},
		// LIKE wildcards in user input must be escaped, not interpreted.
		{"%", 0},
		{"_", 0},
	}
	for _, tc := range tests {
		t.Run(tc.q, func(t *testing.T) {
			_, total, err := st.ListTracks(ctx, 1, store.TrackFilter{Query: tc.q}, store.Page{})
			if err != nil {
				t.Fatalf("ListTracks: %v", err)
			}
			if total != tc.want {
				t.Errorf("q=%q matched %d tracks, want %d", tc.q, total, tc.want)
			}
		})
	}
}

func TestAlbumSortOrders(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	add := func(artist, album string, year int) {
		y := year
		_, err := st.UpsertTrack(ctx, store.TrackFile{
			Path:   fmt.Sprintf("/music/%s/%s/01.flac", artist, album),
			Artist: artist, AlbumArt: artist, Album: album, Title: "x",
			Year: &y, Number: 1, Format: "flac", ModTime: time.Now(),
		})
		if err != nil {
			t.Fatalf("UpsertTrack: %v", err)
		}
	}
	add("Zebra", "Alpha", 1999)
	add("Aardvark", "Zulu", 2020)
	add("Mongoose", "Mike", 2005)

	tests := []struct {
		sort store.AlbumSort
		want []string // album titles in order
	}{
		{store.SortTitle, []string{"Alpha", "Mike", "Zulu"}},
		{store.SortYear, []string{"Zulu", "Mike", "Alpha"}},
		{store.SortArtist, []string{"Zulu", "Mike", "Alpha"}},
	}
	for _, tc := range tests {
		t.Run(string(tc.sort), func(t *testing.T) {
			albums, _, err := st.ListAlbums(ctx, 1, nil, tc.sort, store.Page{})
			if err != nil {
				t.Fatalf("ListAlbums: %v", err)
			}
			if len(albums) != len(tc.want) {
				t.Fatalf("got %d albums, want %d", len(albums), len(tc.want))
			}
			for i := range albums {
				if albums[i].Title != tc.want[i] {
					t.Errorf("position %d = %q, want %q (order %v)",
						i, albums[i].Title, tc.want[i], titles(albums))
				}
			}
		})
	}
}

func titles(albums []model.Album) []string {
	out := make([]string, len(albums))
	for i, a := range albums {
		out[i] = a.Title
	}
	return out
}

func TestParseAlbumSortRejectsUnknownValues(t *testing.T) {
	for _, ok := range []string{"", "added", "title", "year", "artist"} {
		if _, err := store.ParseAlbumSort(ok); err != nil {
			t.Errorf("ParseAlbumSort(%q) = %v, want nil", ok, err)
		}
	}
	if _, err := store.ParseAlbumSort("random"); err == nil {
		t.Error("ParseAlbumSort(random) succeeded")
	}
}

func TestStatsAndLastScan(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	stats, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.Artists != 0 || stats.Albums != 0 || stats.Tracks != 0 {
		t.Errorf("empty library stats = %+v", stats)
	}
	if stats.LastScan != nil {
		t.Errorf("last_scan = %v before any scan, want nil", stats.LastScan)
	}

	mkTracks(t, st, "Radiohead", "In Rainbows", 3)
	mkTracks(t, st, "Radiohead", "Kid A", 2)
	mkTracks(t, st, "Aphex Twin", "Drukqs", 1)

	now := time.Now().Truncate(time.Second)
	if err := st.SetLastScan(ctx, now); err != nil {
		t.Fatalf("SetLastScan: %v", err)
	}

	stats, err = st.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.Artists != 2 || stats.Albums != 3 || stats.Tracks != 6 {
		t.Errorf("stats = %+v, want 2 artists, 3 albums, 6 tracks", stats)
	}
	if stats.LastScan == nil || !stats.LastScan.Equal(now.UTC()) {
		t.Errorf("last_scan = %v, want %v", stats.LastScan, now.UTC())
	}
}

func TestPruneEmptyRemovesOrphans(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	ids := mkTracks(t, st, "Radiohead", "In Rainbows", 2)

	if _, err := st.DeleteTracks(ctx, ids); err != nil {
		t.Fatalf("DeleteTracks: %v", err)
	}
	albums, artists, err := st.PruneEmpty(ctx)
	if err != nil {
		t.Fatalf("PruneEmpty: %v", err)
	}
	if albums != 1 || artists != 1 {
		t.Errorf("pruned %d albums and %d artists, want 1 and 1", albums, artists)
	}

	stats, _ := st.Stats(ctx)
	if stats.Albums != 0 || stats.Artists != 0 {
		t.Errorf("after pruning, stats = %+v", stats)
	}
}

func intp(n int) *int { return &n }

// The production database was created before refresh_tokens had a chain
// column, and every CREATE TABLE in the schema is IF NOT EXISTS — so opening
// an existing database has to add the column, or rotation would fail on the
// one deployment that matters.
func TestOpenAddsTheRotationChainColumnToAnOlderDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")

	// The refresh_tokens table exactly as an earlier version created it.
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE users (
		    id            INTEGER PRIMARY KEY AUTOINCREMENT,
		    username      TEXT    NOT NULL,
		    password_hash TEXT    NOT NULL,
		    display_name  TEXT    NOT NULL DEFAULT '',
		    is_admin      INTEGER NOT NULL DEFAULT 0,
		    created_at    TEXT    NOT NULL)`,
		`CREATE TABLE refresh_tokens (
		    id         INTEGER PRIMARY KEY AUTOINCREMENT,
		    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
		    token_hash TEXT    NOT NULL UNIQUE,
		    expires_at TEXT    NOT NULL,
		    created_at TEXT    NOT NULL,
		    revoked_at TEXT)`,
		`INSERT INTO users (username, password_hash, created_at)
		 VALUES ('austin', '$2a$12$x', '2026-01-01T00:00:00Z')`,
		`INSERT INTO refresh_tokens (user_id, token_hash, expires_at, created_at)
		 VALUES (1, 'pre-existing', '2099-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seeding the old database: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("closing the seed handle: %v", err)
	}

	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open on a pre-existing database: %v", err)
	}
	defer func() { _ = st.Close() }()

	// A token that predates the column still rotates, and the grace window
	// works from there on.
	first, err := rotate(t, st, "pre-existing", "successor", time.Minute)
	if err != nil {
		t.Fatalf("rotating a token issued before the migration: %v", err)
	}
	replay, err := rotate(t, st, "pre-existing", "other", time.Minute)
	if err != nil {
		t.Fatalf("racing replay after the migration: %v", err)
	}
	if !replay.Replay || replay.SuccessorID != first.SuccessorID {
		t.Errorf("replay = %+v, want the live successor %d", replay, first.SuccessorID)
	}

	// Opening again must be a no-op rather than a failed ALTER.
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	st2, err := store.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open on an already-migrated database: %v", err)
	}
	_ = st2.Close()
}

// mkTracksNamed creates one album with the given track titles, in order, and
// returns their ids in that order.
//
// Separate from mkTracks because the replacement tests are entirely about
// titles: "Track 1".."Track n" cannot express a prefix match, two tracks that
// normalise to the same thing, or a title a provider spelled differently.
func mkTracksNamed(t *testing.T, st *store.Store, artist, album string, titles []string) []int64 {
	t.Helper()
	ctx := context.Background()

	byTitle := make(map[string]int64, len(titles))
	for i, title := range titles {
		if _, err := st.UpsertTrack(ctx, store.TrackFile{
			// The index is in the path so two tracks may share a title; the
			// path is the unique key, as it is on disk.
			Path:      fmt.Sprintf("/music/%s/%s/%02d-%d.flac", artist, album, i+1, i),
			Artist:    artist,
			AlbumArt:  artist,
			Album:     album,
			Title:     title,
			Number:    i + 1,
			Disc:      1,
			DurationS: 120 + i,
			Format:    "flac",
			ModTime:   time.Now(),
			Size:      int64(2000 + i),
		}); err != nil {
			t.Fatalf("UpsertTrack(%q): %v", title, err)
		}
	}

	tracks, _, err := st.ListTracks(ctx, 1, store.TrackFilter{}, store.Page{Limit: 500})
	if err != nil {
		t.Fatalf("ListTracks: %v", err)
	}
	for _, tr := range tracks {
		if tr.Album == album {
			// First id wins for a duplicated title; callers that care about a
			// specific one of a duplicate pair index by position below.
			if _, seen := byTitle[tr.Title]; !seen {
				byTitle[tr.Title] = tr.ID
			}
		}
	}

	ids := make([]int64, 0, len(titles))
	used := map[int64]bool{}
	for _, title := range titles {
		id := byTitle[title]
		if id == 0 || used[id] {
			// A duplicated title: find the next track with it that is unused,
			// so the returned slice lines up with the titles asked for.
			for _, tr := range tracks {
				if tr.Album == album && tr.Title == title && !used[tr.ID] {
					id = tr.ID
					break
				}
			}
		}
		if id == 0 {
			t.Fatalf("track %q was not created", title)
		}
		used[id] = true
		ids = append(ids, id)
	}
	return ids
}

// nowForTest is a fixed-ish clock for tests that only need "now" to be
// consistent within one test.
func nowForTest() time.Time { return time.Now() }
