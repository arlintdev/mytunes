package recommend

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// TestScale builds a large library — 60,000 albums, 600,000 tracks, 50,000
// plays — and checks the home screen stays quick on it, cold and cached. It
// takes a while to set up, so it runs only when asked:
//
//	MYTUNES_SCALE_TEST=1 go test ./internal/recommend -run Scale -v
func TestScale(t *testing.T) {
	if os.Getenv("MYTUNES_SCALE_TEST") == "" {
		t.Skip("set MYTUNES_SCALE_TEST=1 to run")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "scale.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.CreateUser(ctx, "big", "x", "Big", false)
	if err != nil {
		t.Fatal(err)
	}

	const artists, albumsPer, tracksPer, plays, favs = 20000, 3, 10, 50000, 2000
	start := time.Now()
	db := st.DB()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	insArtist, _ := tx.Prepare(`INSERT INTO artists (name, created_at) VALUES (?, ?)`)
	insAlbum, _ := tx.Prepare(`INSERT INTO albums (artist_id, title, year, added_at) VALUES (?, ?, 2000, ?)`)
	insTrack, _ := tx.Prepare(`INSERT INTO tracks (album_id, title, artist, number, duration_s, path, scanned_at) VALUES (?, ?, ?, ?, 200, ?, ?)`)
	var trackID int64
	for a := 1; a <= artists; a++ {
		res, err := insArtist.Exec(fmt.Sprintf("Artist %d", a), ts)
		if err != nil {
			t.Fatal(err)
		}
		artistID, _ := res.LastInsertId()
		for al := 1; al <= albumsPer; al++ {
			added := now.Add(-time.Duration(a*albumsPer+al) * time.Minute).Format(time.RFC3339Nano)
			res, err := insAlbum.Exec(artistID, fmt.Sprintf("Album %d", al), added)
			if err != nil {
				t.Fatal(err)
			}
			albumID, _ := res.LastInsertId()
			for n := 1; n <= tracksPer; n++ {
				trackID++
				if _, err := insTrack.Exec(albumID, fmt.Sprintf("Song %d", n), fmt.Sprintf("Artist %d", a), n,
					fmt.Sprintf("/m/%d", trackID), ts); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	insPlay, _ := tx.Prepare(`INSERT INTO history (user_id, track_id, played_at, ms_played) VALUES (?, ?, ?, 1)`)
	for i := 0; i < plays; i++ {
		// Listening concentrated on a few hundred artists, over a year.
		tr := int64((i*7919)%3000)*int64(tracksPer) + int64(i%tracksPer) + 1
		at := now.Add(-time.Duration(i) * 10 * time.Minute).Format(time.RFC3339Nano)
		if _, err := insPlay.Exec(u.ID, tr, at); err != nil {
			t.Fatal(err)
		}
	}
	insFav, _ := tx.Prepare(`INSERT INTO favorites (user_id, track_id, created_at) VALUES (?, ?, ?)`)
	for i := 0; i < favs; i++ {
		if _, err := insFav.Exec(u.ID, int64(i*97+1), ts); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	t.Logf("built %d tracks in %v", trackID, time.Since(start))

	e := New(st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	user := model.User{ID: u.ID, Role: model.RoleMember}

	t0 := time.Now()
	h, err := e.Home(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	cold := time.Since(t0)
	t0 = time.Now()
	if _, err := e.Home(ctx, user); err != nil {
		t.Fatal(err)
	}
	warm := time.Since(t0)
	t0 = time.Now()
	if _, err := e.Mix(ctx, user, "daily-1"); err != nil {
		t.Fatal(err)
	}
	mix := time.Since(t0)
	t.Logf("home cold %v, cached %v, open a mix %v; %d mixes, %d rediscover, %d top artists",
		cold, warm, mix, len(h.Mixes), len(h.Rediscover), len(h.TopArtists))
	if cold > 5*time.Second || warm > 500*time.Millisecond {
		t.Errorf("too slow: cold %v, cached %v", cold, warm)
	}
}
