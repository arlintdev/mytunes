package store_test

import (
	"context"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

func TestMySongsAreLikesPlaylistsAndArrivedRequests(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	me := mkUser(t, st, "me", true)
	other := mkUser(t, st, "other", true)

	liked := mkTracks(t, st, "Liked Band", "Liked Album", 3)
	listed := mkTracks(t, st, "Listed Band", "Listed Album", 3)
	songReq := mkTracks(t, st, "Song Band", "Song Album", 4)
	albumReq := mkTracks(t, st, "Album Band", "Wanted Album", 2)
	theirs := mkTracks(t, st, "Their Band", "Their Album", 2)
	mkTracks(t, st, "Nobody", "Untouched", 2)

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SetFavorite(ctx, me.ID, liked[0], true))
	pl, err := st.CreatePlaylist(ctx, me.ID, "Mine")
	must(err)
	must(st.AddPlaylistTracks(ctx, me.ID, pl.ID, []int64{listed[1], liked[0]}, nil))
	// Someone else's like and playlist are theirs, not mine.
	must(st.SetFavorite(ctx, other.ID, theirs[0], true))
	opl, err := st.CreatePlaylist(ctx, other.ID, "Theirs")
	must(err)
	must(st.AddPlaylistTracks(ctx, other.ID, opl.ID, []int64{theirs[1]}, nil))

	arrive := func(user int64, ref, title string, track int64, status model.RequestState) {
		t.Helper()
		r, err := st.CreateRequest(ctx, store.NewRequest{UserID: user, Ref: ref, Provider: "test", Artist: "x", Title: title, Status: model.StatePending})
		must(err)
		tr, err := st.TracksByIDs(ctx, user, []int64{track})
		must(err)
		if status == model.StateAvailable {
			must(st.MarkRequestAvailable(ctx, r.ID, tr[0].AlbumID, ""))
		}
	}
	arrive(me.ID, "song", "Track 3", songReq[0], model.StateAvailable)
	arrive(me.ID, "album", "Wanted Album", albumReq[0], model.StateAvailable)
	arrive(me.ID, "still-coming", "Untouched", theirs[0], model.StatePending)

	got, err := st.MySongs(ctx, me.ID)
	must(err)
	why := map[int64]store.MySong{}
	for _, m := range got {
		if _, dup := why[m.TrackID]; dup {
			t.Errorf("track %d listed twice", m.TrackID)
		}
		why[m.TrackID] = m
	}
	want := map[int64]string{
		liked[0]:    "liked+playlist",
		listed[1]:   "playlist",
		songReq[2]:  "requested",
		albumReq[0]: "requested",
		albumReq[1]: "requested",
	}
	for id, w := range want {
		m, ok := why[id]
		if !ok {
			t.Errorf("track %d (%s) missing from my songs", id, w)
			continue
		}
		g := ""
		for _, p := range []struct {
			on   bool
			name string
		}{{m.Liked, "liked"}, {m.Playlist, "playlist"}, {m.Requested, "requested"}} {
			if p.on {
				if g != "" {
					g += "+"
				}
				g += p.name
			}
		}
		if g != w {
			t.Errorf("track %d: %s, want %s", id, g, w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("my songs has %d songs, want %d: %+v", len(got), len(want), got)
	}

	mark, err := st.MySongsMark(ctx, me.ID)
	must(err)
	must(st.AddPlaylistTracks(ctx, me.ID, pl.ID, []int64{listed[2]}, nil))
	if again, _ := st.MySongsMark(ctx, me.ID); again == mark {
		t.Error("adding to a playlist didn't change the mark")
	}
}
