package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/store"
)

// Matching is the dangerous half of replacing a track: a wrong match deletes
// the user's song and hands them a different one. These assert that it refuses
// to guess.

func TestFindReplacementTrack(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()

	single := mkTracksNamed(t, st, "Radiohead", "Single Release", []string{"Nude (2007 Mix)"})
	multi := mkTracksNamed(t, st, "Radiohead", "In Rainbows", []string{
		"15 Step", "Bodysnatchers", "Nude", "Weird Fishes / Arpeggi",
	})
	dupes := mkTracksNamed(t, st, "Someone", "Confusing", []string{"Intro", "intro!", "Outro"})

	albumOf := func(id int64) int64 {
		tr, err := st.TrackByID(ctx, id)
		if err != nil {
			t.Fatalf("TrackByID: %v", err)
		}
		return tr.AlbumID
	}

	t.Run("a one-track album is unambiguous whatever it is called", func(t *testing.T) {
		// The common provider result: one song, titled a little differently.
		// Insisting on a title match here would reject correct replacements.
		got, err := st.FindReplacementTrack(ctx, albumOf(single[0]), "Nude", 0)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if got.ID != single[0] {
			t.Errorf("got %d, want %d", got.ID, single[0])
		}
	})

	t.Run("exact normalised title", func(t *testing.T) {
		got, err := st.FindReplacementTrack(ctx, albumOf(multi[0]), "nude!!", 0)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if got.ID != multi[2] {
			t.Errorf("got %q, want Nude", got.Title)
		}
	})

	t.Run("a prefix matches the longer real title", func(t *testing.T) {
		// "Weird Fishes" against "Weird Fishes / Arpeggi" — a provider naming
		// a track a little differently, which is ordinary.
		got, err := st.FindReplacementTrack(ctx, albumOf(multi[0]), "Weird Fishes", 0)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if got.ID != multi[3] {
			t.Errorf("got %q, want Weird Fishes / Arpeggi", got.Title)
		}
	})

	t.Run("no plausible match gives up", func(t *testing.T) {
		_, err := st.FindReplacementTrack(ctx, albumOf(multi[0]), "Paranoid Android", 0)
		if !errors.Is(err, store.ErrNoReplacement) {
			t.Errorf("err = %v, want ErrNoReplacement", err)
		}
	})

	t.Run("two equally good matches give up rather than flip a coin", func(t *testing.T) {
		_, err := st.FindReplacementTrack(ctx, albumOf(dupes[0]), "Intro", 0)
		if !errors.Is(err, store.ErrNoReplacement) {
			t.Errorf("err = %v, want ErrNoReplacement", err)
		}
	})

	t.Run("the excluded track is never its own replacement", func(t *testing.T) {
		_, err := st.FindReplacementTrack(ctx, albumOf(single[0]), "Nude", single[0])
		if !errors.Is(err, store.ErrNoReplacement) {
			t.Errorf("err = %v, want ErrNoReplacement", err)
		}
	})
}

// Playlist places and favourites are what a user would be upset to lose:
// replacing a track with a better copy must not drop it out of the playlists
// it was in.
func TestSwapTrackMovesUserState(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	austin := mkUser(t, st, "austin", true)
	bob := mkUser(t, st, "bob", false)

	old := mkTracksNamed(t, st, "Radiohead", "Old Rip", []string{"Nude"})[0]
	new1 := mkTracksNamed(t, st, "Radiohead", "Better Rip", []string{"Nude"})[0]
	other := mkTracksNamed(t, st, "Radiohead", "Filler", []string{"15 Step"})[0]

	pl, err := st.CreatePlaylist(ctx, austin.ID, "Favourites of 2007")
	if err != nil {
		t.Fatalf("CreatePlaylist: %v", err)
	}
	if err := st.AddPlaylistTracks(ctx, austin.ID, pl.ID, []int64{other, old}, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}
	if err := st.SetFavorite(ctx, austin.ID, old, true); err != nil {
		t.Fatalf("SetFavorite(austin): %v", err)
	}
	// Two users had it favourited; both must keep it.
	if err := st.SetFavorite(ctx, bob.ID, old, true); err != nil {
		t.Fatalf("SetFavorite(bob): %v", err)
	}

	if err := st.SwapTrack(ctx, old, new1); err != nil {
		t.Fatalf("SwapTrack: %v", err)
	}

	tracks, err := st.PlaylistTracks(ctx, austin.ID, pl.ID)
	if err != nil {
		t.Fatalf("PlaylistTracks: %v", err)
	}
	if len(tracks) != 2 {
		t.Fatalf("playlist has %d tracks, want 2", len(tracks))
	}
	// Position is kept: the replacement sits where the original did.
	if tracks[1].ID != new1 {
		t.Errorf("playlist position 2 = %d, want the replacement %d", tracks[1].ID, new1)
	}
	if !tracks[1].Favorite {
		t.Error("austin's favourite did not move to the replacement")
	}

	for _, u := range []int64{austin.ID, bob.ID} {
		favs, _, err := st.ListFavorites(ctx, u, store.Page{Limit: 10})
		if err != nil {
			t.Fatalf("ListFavorites(%d): %v", u, err)
		}
		if len(favs) != 1 || favs[0].ID != new1 {
			t.Errorf("user %d favourites = %+v, want only the replacement", u, favs)
		}
	}
}

// A playlist that already holds both must end up with one entry, not two.
func TestSwapTrackDoesNotDuplicateInAPlaylist(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)

	old := mkTracksNamed(t, st, "Radiohead", "Old Rip", []string{"Nude"})[0]
	new1 := mkTracksNamed(t, st, "Radiohead", "Better Rip", []string{"Nude"})[0]

	pl, _ := st.CreatePlaylist(ctx, u.ID, "Both")
	if err := st.AddPlaylistTracks(ctx, u.ID, pl.ID, []int64{old, new1}, nil); err != nil {
		t.Fatalf("AddPlaylistTracks: %v", err)
	}
	if err := st.SwapTrack(ctx, old, new1); err != nil {
		t.Fatalf("SwapTrack: %v", err)
	}

	tracks, _ := st.PlaylistTracks(ctx, u.ID, pl.ID)
	if len(tracks) != 1 || tracks[0].ID != new1 {
		t.Errorf("playlist = %+v, want exactly one entry for the replacement", tracks)
	}
}

// A device parked on the replaced track should follow it, or a handoff right
// after a replacement would point at a file that is about to be deleted.
func TestSwapTrackFollowsPlaybackDevices(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)

	old := mkTracksNamed(t, st, "Radiohead", "Old Rip", []string{"Nude"})[0]
	new1 := mkTracksNamed(t, st, "Radiohead", "Better Rip", []string{"Nude"})[0]

	now := nowForTest()
	if err := st.ReportPlayback(ctx, u.ID, report("phone", "Phone", &old, 9_000, false), now); err != nil {
		t.Fatalf("ReportPlayback: %v", err)
	}
	if err := st.SwapTrack(ctx, old, new1); err != nil {
		t.Fatalf("SwapTrack: %v", err)
	}
	devices, _ := st.Devices(ctx, u.ID, "", now)
	if devices[0].TrackID == nil || *devices[0].TrackID != new1 {
		t.Errorf("device track = %v, want the replacement %d", devices[0].TrackID, new1)
	}
}

func TestSwapTrackRefusesItself(t *testing.T) {
	st := newStore(t)
	id := mkTracksNamed(t, st, "A", "B", []string{"C"})[0]
	if err := st.SwapTrack(context.Background(), id, id); err == nil {
		t.Error("swapping a track with itself should be refused")
	}
}

func TestPendingReplacementsAndClear(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)

	old := mkTracksNamed(t, st, "Radiohead", "Old Rip", []string{"Nude"})[0]
	target, err := st.TrackByID(ctx, old)
	if err != nil {
		t.Fatalf("TrackByID: %v", err)
	}

	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: u.ID, Ref: "provider:fake:x", Provider: "fake",
		Artist: "Radiohead", Title: "Better Rip", ReplacesTrackID: &old,
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	if req.ReplacesTrackID == nil || *req.ReplacesTrackID != old {
		t.Fatalf("replaces_track_id = %v, want %d", req.ReplacesTrackID, old)
	}

	// Not pending until it is available with an album to look in.
	pending, err := st.PendingReplacements(ctx)
	if err != nil {
		t.Fatalf("PendingReplacements: %v", err)
	}
	if len(pending) != 0 {
		t.Errorf("pending = %d, want 0 while the request is open", len(pending))
	}

	if err := st.MarkRequestAvailable(ctx, req.ID, target.AlbumID, "1 track"); err != nil {
		t.Fatalf("MarkRequestAvailable: %v", err)
	}
	pending, _ = st.PendingReplacements(ctx)
	if len(pending) != 1 || pending[0].ID != req.ID {
		t.Fatalf("pending = %+v, want the one request", pending)
	}

	// Clearing stops it being retried, and records why.
	if err := st.ClearReplacement(ctx, req.ID, "could not tell which track"); err != nil {
		t.Fatalf("ClearReplacement: %v", err)
	}
	pending, _ = st.PendingReplacements(ctx)
	if len(pending) != 0 {
		t.Errorf("pending = %d after clearing, want 0", len(pending))
	}
	got, _ := st.GetRequest(ctx, req.ID)
	if got.ReplacesTrackID != nil {
		t.Error("replaces_track_id was not cleared")
	}
	if got.StatusDetail != "could not tell which track" {
		t.Errorf("status_detail = %q", got.StatusDetail)
	}
}

// Deleting the original by hand while the replacement is still downloading
// must turn the request into an ordinary request, not a swap with nothing to
// swap.
func TestReplacementSurvivesTheOriginalBeingDeleted(t *testing.T) {
	st := newStore(t)
	ctx := context.Background()
	u := mkUser(t, st, "austin", true)

	old := mkTracksNamed(t, st, "Radiohead", "Old Rip", []string{"Nude"})[0]
	req, err := st.CreateRequest(ctx, store.NewRequest{
		UserID: u.ID, Ref: "provider:fake:y", Provider: "fake",
		Artist: "Radiohead", Title: "Better", ReplacesTrackID: &old,
	})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}

	if _, err := st.DeleteTracks(ctx, []int64{old}); err != nil {
		t.Fatalf("DeleteTracks: %v", err)
	}

	got, err := st.GetRequest(ctx, req.ID)
	if err != nil {
		t.Fatalf("GetRequest: %v", err)
	}
	if got.ReplacesTrackID != nil {
		t.Errorf("replaces_track_id = %v, want nil once the original is gone", *got.ReplacesTrackID)
	}
}
