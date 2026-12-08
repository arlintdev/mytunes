package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

type homeAlbum struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	ArtURL string `json:"art_url"`
	Reason string `json:"reason"`
}

type homeArtist struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type homeSuggestion struct {
	Ref     string `json:"ref"`
	Title   string `json:"title"`
	Artist  string `json:"artist"`
	Because string `json:"because"`
}

type homeFeed struct {
	FavoritesCount int          `json:"favorites_count"`
	RecentlyPlayed []homeAlbum  `json:"recently_played"`
	JumpBackIn     []homeAlbum  `json:"jump_back_in"`
	Mixes          []any        `json:"mixes"`
	TopArtists     []homeArtist `json:"top_artists"`
	FansAlsoLike   *struct {
		Artist homeArtist   `json:"artist"`
		Items  []homeArtist `json:"items"`
	} `json:"fans_also_like"`
	Rediscover        []homeAlbum      `json:"rediscover"`
	RecentlyAdded     []homeAlbum      `json:"recently_added"`
	Suggestions       []homeSuggestion `json:"suggestions"`
	SuggestionsStatus string           `json:"suggestions_status"`
	Wanted            []struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
	} `json:"wanted"`
	WantedOpen int `json:"wanted_open"`
}

func (e *env) home(token string) homeFeed {
	e.t.Helper()
	var h homeFeed
	e.do("GET", "/api/v1/home", token, nil).expect(http.StatusOK).JSON(&h)
	return h
}

func (e *env) play(token string, trackID int64, at time.Time) {
	e.t.Helper()
	e.do("POST", "/api/v1/history", token, map[string]any{
		"track_id": trackID, "played_at": at.UTC().Format(time.RFC3339), "ms_played": 200000,
	}).expect(http.StatusAccepted)
}

// suggestionsWhenReady asks until the background lookups have finished, as
// the apps do. The fake provider answers at once, so this is a few rounds.
func (e *env) suggestionsWhenReady(token string) []homeSuggestion {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var out struct {
			Items  []homeSuggestion `json:"items"`
			Total  int              `json:"total"`
			Status string           `json:"status"`
		}
		e.do("GET", "/api/v1/recommendations/suggestions", token, nil).expect(http.StatusOK).JSON(&out)
		if out.Status == "ready" {
			return out.Items
		}
		if out.Status != "pending" {
			e.t.Fatalf("suggestions status = %q, want pending or ready", out.Status)
		}
		if time.Now().After(deadline) {
			e.t.Fatal("suggestions never became ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A brand-new account has a home screen: every list present, nothing that
// needs history pretending to have some, and the library's newest albums.
func TestHomeWithNoHistory(t *testing.T) {
	e := newEnv(t)
	bob := e.login(otherUser, otherUserPassword)

	resp := e.do("GET", "/api/v1/home", bob.AccessToken, nil).expect(http.StatusOK)
	var raw map[string]any
	resp.JSON(&raw)
	for _, key := range []string{"recently_played", "jump_back_in", "mixes", "top_artists",
		"rediscover", "recently_added", "suggestions", "wanted"} {
		if _, ok := raw[key].([]any); !ok {
			t.Errorf("%s = %v, want a list (never null)", key, raw[key])
		}
	}

	h := e.home(bob.AccessToken)
	if len(h.RecentlyPlayed) != 0 || len(h.TopArtists) != 0 || h.FansAlsoLike != nil {
		t.Errorf("history-based rows without history: %+v", h)
	}
	if len(h.RecentlyAdded) != 3 {
		t.Errorf("recently added = %d albums, want the fixture's 3", len(h.RecentlyAdded))
	}
	for _, al := range h.RecentlyAdded {
		if al.ArtURL != fmt.Sprintf("/api/v1/albums/%d/art", al.ID) {
			t.Errorf("album %d art_url = %q", al.ID, al.ArtURL)
		}
	}
	// Nothing played yet, so everything is "never played" to rediscover.
	if len(h.Rediscover) == 0 {
		t.Error("rediscover is empty for a library nobody has played")
	}
	if h.SuggestionsStatus != "ready" || len(h.Suggestions) != 0 {
		t.Errorf("suggestions with no history = %q %v, want ready and empty", h.SuggestionsStatus, h.Suggestions)
	}
}

func TestHomeFromListening(t *testing.T) {
	e := newEnv(t)
	tok := e.admin().AccessToken
	f := e.fixture()

	// One sitting: Radiohead then Aphex Twin, which is what makes them go
	// together. Then a favourite on an album never played.
	now := time.Now()
	e.play(tok, f.step, now.Add(-20*time.Minute))
	e.play(tok, f.bodysnatchers, now.Add(-15*time.Minute))
	e.play(tok, f.jynweythek, now.Add(-10*time.Minute))
	e.do("PUT", fmt.Sprintf("/api/v1/tracks/%d/favorite", f.everything), tok,
		map[string]any{"favorite": true}).expect(http.StatusNoContent)

	h := e.home(tok)
	if len(h.RecentlyPlayed) != 2 || h.RecentlyPlayed[0].ID != f.drukqs || h.RecentlyPlayed[1].ID != f.inRainbows {
		t.Errorf("recently played = %+v, want Drukqs then In Rainbows", h.RecentlyPlayed)
	}
	if len(h.TopArtists) == 0 || h.TopArtists[0].ID != f.radiohead {
		t.Errorf("top artists = %+v, want Radiohead first", h.TopArtists)
	}
	if h.FavoritesCount != 1 {
		t.Errorf("favorites_count = %d, want 1", h.FavoritesCount)
	}
	var kidA *homeAlbum
	for i, al := range h.Rediscover {
		if al.ID == f.kidA {
			kidA = &h.Rediscover[i]
		}
		if al.ID == f.inRainbows || al.ID == f.drukqs {
			t.Errorf("rediscover offers %q, played minutes ago", al.Title)
		}
	}
	if kidA == nil || kidA.Reason == "" {
		t.Errorf("rediscover = %+v, want Kid A (a favourite, never played) with a reason", h.Rediscover)
	}

	// Fans also like: Aphex Twin was played alongside Radiohead.
	var related struct {
		Items []homeArtist `json:"items"`
		Total int          `json:"total"`
	}
	e.do("GET", fmt.Sprintf("/api/v1/library/artists/%d/related", f.radiohead), tok, nil).
		expect(http.StatusOK).JSON(&related)
	if len(related.Items) != 1 || related.Items[0].ID != f.aphex {
		t.Errorf("related to Radiohead = %+v, want Aphex Twin", related.Items)
	}
	e.do("GET", "/api/v1/library/artists/99999/related", tok, nil).expectError(http.StatusNotFound, "not_found")

	// You might like: Radiohead albums in the catalogue and not in the
	// library. In Rainbows is in the library; Geogaddi's artist is not one
	// this account plays.
	sugg := e.suggestionsWhenReady(tok)
	if len(sugg) != 1 || sugg[0].Title != "Amnesiac" || sugg[0].Because != "Radiohead" {
		t.Fatalf("suggestions = %+v, want only Amnesiac, because of Radiohead", sugg)
	}

	// One tap adds it to Wanted, where the home screen shows it, and it stops
	// being suggested.
	e.do("POST", "/api/v1/wanted", tok, map[string]any{"ref": sugg[0].Ref}).expect(http.StatusCreated)
	h = e.home(tok)
	if h.WantedOpen != 1 || len(h.Wanted) != 1 || h.Wanted[0].Title != "Amnesiac" {
		t.Errorf("wanted on home = %d %+v, want Amnesiac", h.WantedOpen, h.Wanted)
	}
	if got := e.suggestionsWhenReady(tok); len(got) != 0 {
		t.Errorf("suggestions after wanting it = %+v, want none", got)
	}
}

func TestMixesAndRadio(t *testing.T) {
	e := newEnv(t)
	tok := e.admin().AccessToken
	f := e.fixture()
	e.play(tok, f.step, time.Now().Add(-time.Hour))

	type mixResp struct {
		Mix struct {
			ID         string   `json:"id"`
			Kind       string   `json:"kind"`
			Title      string   `json:"title"`
			ArtURLs    []string `json:"art_urls"`
			TrackCount int      `json:"track_count"`
		} `json:"mix"`
		Tracks []struct {
			ID        int64  `json:"id"`
			Artist    string `json:"artist"`
			StreamURL string `json:"stream_url"`
		} `json:"tracks"`
	}

	var radio mixResp
	e.do("GET", fmt.Sprintf("/api/v1/mixes/artist-%d", f.radiohead), tok, nil).expect(http.StatusOK).JSON(&radio)
	if radio.Mix.Kind != "artist_radio" || radio.Mix.Title != "Radiohead Radio" {
		t.Errorf("artist radio = %+v", radio.Mix)
	}
	if len(radio.Tracks) != 3 || radio.Mix.TrackCount != 3 || len(radio.Mix.ArtURLs) == 0 {
		t.Errorf("artist radio has %d tracks (count %d), want Radiohead's 3", len(radio.Tracks), radio.Mix.TrackCount)
	}
	for _, tr := range radio.Tracks {
		if tr.StreamURL == "" {
			t.Errorf("track %d has no stream_url", tr.ID)
		}
	}

	var song mixResp
	e.do("GET", fmt.Sprintf("/api/v1/mixes/track-%d", f.bodysnatchers), tok, nil).expect(http.StatusOK).JSON(&song)
	if song.Mix.Kind != "track_radio" || len(song.Tracks) == 0 || song.Tracks[0].ID != f.bodysnatchers {
		t.Errorf("track radio = %+v, want it to start with the song", song)
	}

	// Four tracks is too few for a daily mix, so there is none to open.
	for _, id := range []string{"daily-1", "nonsense", "artist-x", "artist-99999", "track-99999"} {
		e.do("GET", "/api/v1/mixes/"+id, tok, nil).expectError(http.StatusNotFound, "not_found")
	}
}

func TestRediscoverPages(t *testing.T) {
	e := newEnv(t)
	tok := e.admin().AccessToken

	var all struct {
		Items []homeAlbum `json:"items"`
		Total int         `json:"total"`
	}
	e.do("GET", "/api/v1/recommendations/rediscover", tok, nil).expect(http.StatusOK).JSON(&all)
	if all.Total != 3 || len(all.Items) != 3 {
		t.Fatalf("rediscover = %d of %d, want every album, none played", len(all.Items), all.Total)
	}
	seen := map[int64]bool{}
	for off := 0; off < all.Total; off++ {
		var pg struct {
			Items []homeAlbum `json:"items"`
			Total int         `json:"total"`
		}
		e.do("GET", fmt.Sprintf("/api/v1/recommendations/rediscover?limit=1&offset=%d", off), tok, nil).
			expect(http.StatusOK).JSON(&pg)
		if len(pg.Items) != 1 || pg.Total != all.Total {
			t.Fatalf("page %d = %+v", off, pg)
		}
		if pg.Items[0].ID != all.Items[off].ID {
			t.Errorf("page %d = album %d, want %d: pages disagree with the whole list", off, pg.Items[0].ID, all.Items[off].ID)
		}
		seen[pg.Items[0].ID] = true
	}
	if len(seen) != all.Total {
		t.Errorf("pages repeated albums: %v", seen)
	}
}

// /wanted is /requests under its new name: the same items through either,
// and apps from before the rename keep working.
func TestWantedIsRequests(t *testing.T) {
	e := newEnv(t)
	tok := e.admin().AccessToken

	var created struct {
		ID     int64  `json:"id"`
		ArtURL string `json:"art_url"`
	}
	e.do("POST", "/api/v1/wanted", tok, map[string]any{"ref": "provider:fake:album:a3"}).
		expect(http.StatusCreated).JSON(&created)
	e.do("POST", "/api/v1/requests", tok, map[string]any{"ref": "provider:fake:album:a3"}).
		expectError(http.StatusConflict, "conflict")

	for _, path := range []string{"/api/v1/wanted", "/api/v1/requests"} {
		var list struct {
			Requests []struct {
				ID    int64  `json:"id"`
				Title string `json:"title"`
			} `json:"requests"`
			Total int `json:"total"`
		}
		e.do("GET", path, tok, nil).expect(http.StatusOK).JSON(&list)
		if list.Total != 1 || list.Requests[0].ID != created.ID || list.Requests[0].Title != "Geogaddi" {
			t.Errorf("GET %s = %+v", path, list)
		}
	}

	var sync struct {
		Requests string `json:"requests"`
		Wanted   string `json:"wanted"`
	}
	e.do("GET", "/api/v1/sync", tok, nil).expect(http.StatusOK).JSON(&sync)
	if sync.Wanted == "" || sync.Wanted != sync.Requests {
		t.Errorf("sync wanted = %q, requests = %q, want equal", sync.Wanted, sync.Requests)
	}

	st := e.streamToken(tok)
	e.do("GET", fmt.Sprintf("/api/v1/wanted/%d/art?token=%s", created.ID, st), "", nil).expect(http.StatusNotFound)
	e.do("DELETE", fmt.Sprintf("/api/v1/wanted/%d", created.ID), tok, nil).expect(http.StatusNoContent)
	if h := e.home(tok); h.WantedOpen != 0 {
		t.Errorf("wanted_open after removing = %d", h.WantedOpen)
	}
}

// A child's home screen is made of what was shared with them, and offers
// nothing from outside the library.
func TestHomeForAChild(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	f := e.fixture()
	kid := e.createAccount(admin, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})
	e.share(admin, kid.ID, "album", f.kidA)
	tok := e.login("kiddo", kidPassword).AccessToken
	e.play(tok, f.everything, time.Now().Add(-time.Minute))

	h := e.home(tok)
	if h.SuggestionsStatus != "unavailable" || len(h.Suggestions) != 0 {
		t.Errorf("a child was offered suggestions: %q %+v", h.SuggestionsStatus, h.Suggestions)
	}
	if len(h.Wanted) != 0 {
		t.Errorf("a child has Wanted items: %+v", h.Wanted)
	}
	for _, list := range [][]homeAlbum{h.RecentlyPlayed, h.RecentlyAdded, h.Rediscover} {
		for _, al := range list {
			if al.ID != f.kidA {
				t.Errorf("a child's home shows album %q, which was not shared", al.Title)
			}
		}
	}
	e.do("GET", fmt.Sprintf("/api/v1/mixes/artist-%d", f.aphex), tok, nil).expectError(http.StatusNotFound, "not_found")
	e.do("GET", fmt.Sprintf("/api/v1/library/artists/%d/related", f.aphex), tok, nil).expectError(http.StatusNotFound, "not_found")
}
