package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// The library is everyone's. What makes a song yours is a like, one of your
// playlists or a request of yours that arrived, so a playlist is enough for
// a home screen of your own, and someone else's listening isn't.
func TestYourSongsAreYoursNotTheLibrarys(t *testing.T) {
	e := newEnv(t)
	admin := e.admin().AccessToken
	bob := e.login(otherUser, otherUserPassword).AccessToken
	f := e.fixture()

	// The admin plays Radiohead a lot: that's theirs, not Bob's.
	now := time.Now()
	for i := range 4 {
		e.play(admin, f.step, now.Add(-time.Duration(10+i)*time.Minute))
	}
	if h := e.home(bob); len(h.TopArtists) != 0 {
		t.Errorf("Bob's top artists before he has any songs = %+v, want none", h.TopArtists)
	}

	// Bob puts an Aphex Twin song in a playlist of his.
	var pl struct {
		ID int64 `json:"id"`
	}
	e.do("POST", "/api/v1/playlists", bob, map[string]any{"name": "Mine"}).expect(http.StatusCreated).JSON(&pl)
	e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), bob,
		map[string]any{"track_ids": []int64{f.jynweythek}}).expect(http.StatusOK)

	h := e.home(bob)
	if len(h.TopArtists) != 1 || h.TopArtists[0].ID != f.aphex {
		t.Errorf("Bob's top artists = %+v, want only Aphex Twin, from his playlist", h.TopArtists)
	}
}
