package httpapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

type simMix struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Title      string   `json:"title"`
	Subtitle   string   `json:"subtitle"`
	ArtURLs    []string `json:"art_urls"`
	TrackCount int      `json:"track_count"`
}

type simArtist struct {
	Ref             string     `json:"ref"`
	Name            string     `json:"name"`
	ImageURL        string     `json:"image_url"`
	LibraryArtistID *int64     `json:"library_artist_id"`
	Wanted          *catWanted `json:"wanted"`
}

type simHome struct {
	TopArtists []homeArtist `json:"top_artists"`
	Similar    []struct {
		Because homeArtist  `json:"because"`
		Artists []simArtist `json:"artists"`
		Mix     *simMix     `json:"mix"`
	} `json:"similar"`
	SimilarSongs  []catTrack `json:"similar_songs"`
	SimilarStatus string     `json:"similar_status"`
}

type simMixPage struct {
	Mix     *simMix    `json:"mix"`
	Tracks  []catTrack `json:"tracks"`
	Status  string     `json:"status"`
	CanWant bool       `json:"can_want"`
}

// similarWhenReady asks for the home screen until the background lookups have
// finished, as the apps do.
func (e *env) similarWhenReady(token string) simHome {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var h simHome
		e.do("GET", "/api/v1/home", token, nil).expect(http.StatusOK).JSON(&h)
		if h.SimilarStatus != "pending" {
			return h
		}
		if time.Now().After(deadline) {
			e.t.Fatal("similar music still pending after 5s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// addSimilarArtists gives the test catalog pages for Radiohead's related
// artists, with their popular songs.
func addSimilarArtists(c *testCatalog) {
	page := func(id, name string, titles ...string) catalog.ArtistPage {
		p := catalog.ArtistPage{Artist: catalog.Artist{Ref: ref(catalog.KindArtist, id), Name: name, ImageURL: "https://example.test/" + id + ".jpg"}}
		for _, t := range titles {
			p.TopTracks = append(p.TopTracks, catalog.Track{Title: t, Artist: name, ArtURL: "https://example.test/" + id + "-cover.jpg"})
		}
		return p
	}
	c.artists["at"] = page("at", "Aphex Twin", "Jynweythek", "Windowlicker")
	c.artists["ph"] = page("ph", "Portishead", "Glory Box", "Roads", "Sour Times")
}

func TestSimilarMusicOnHome(t *testing.T) {
	e := newEnv(t, catalogsOn(songProviderName))
	addSimilarArtists(e.testCat)
	e.songs.songs = append(e.songs.songs, song{"v7", "Portishead - Glory Box (Official Video)", "Portishead"})
	tok := e.admin().AccessToken
	f := e.fixture()

	// Radiohead, then Aphex Twin in the same sitting: the household's own
	// "goes together".
	now := time.Now()
	e.play(tok, f.step, now.Add(-20*time.Minute))
	e.play(tok, f.bodysnatchers, now.Add(-15*time.Minute))
	e.play(tok, f.jynweythek, now.Add(-10*time.Minute))

	h := e.similarWhenReady(tok)
	if h.SimilarStatus != "ready" || len(h.Similar) == 0 {
		t.Fatalf("similar = %q %+v", h.SimilarStatus, h.Similar)
	}
	row := h.Similar[0]
	if row.Because.Name != "Radiohead" {
		t.Fatalf("first row is for %q, want the top artist, Radiohead", row.Because.Name)
	}

	// Artists: Aphex Twin is in the catalog and the library, and appears
	// once, as the library's; Portishead is only in the catalog.
	byName := map[string]simArtist{}
	for _, a := range row.Artists {
		if _, dup := byName[a.Name]; dup {
			t.Errorf("%s listed twice", a.Name)
		}
		byName[a.Name] = a
	}
	if a := byName["Aphex Twin"]; a.LibraryArtistID == nil {
		t.Errorf("Aphex Twin = %+v, want library_artist_id set", a)
	}
	if p := byName["Portishead"]; p.LibraryArtistID != nil || p.Ref != ref(catalog.KindArtist, "ph") {
		t.Errorf("Portishead = %+v, want a catalog ref and no library id", p)
	}
	if _, ok := byName["Radiohead"]; ok {
		t.Error("Radiohead is listed as similar to itself")
	}

	// The mix.
	m := row.Mix
	if m == nil {
		t.Fatal("no mix")
	}
	radiohead := row.Because.ID
	if m.ID != fmt.Sprintf("similar-%d", radiohead) || m.Kind != "similar" || m.Title != "Similar to Radiohead" || m.TrackCount < 5 || len(m.ArtURLs) == 0 {
		t.Errorf("mix = %+v", m)
	}

	// Songs you might like: the library's copy plays, the rest can be wanted.
	songs := map[string]catTrack{}
	for _, s := range h.SimilarSongs {
		songs[s.Title] = s
	}
	if s, ok := songs["Jynweythek"]; !ok || s.LibraryTrackID == nil {
		t.Errorf("Jynweythek = %+v, want it marked as in the library", s)
	}
	if s, ok := songs["Glory Box"]; !ok || s.LibraryTrackID != nil || s.Wanted != nil {
		t.Errorf("Glory Box = %+v, want it offered to want", s)
	}

	// The mix page.
	var page simMixPage
	e.do("GET", "/api/v1/discover/mixes/"+m.ID, tok, nil).expect(http.StatusOK).JSON(&page)
	if page.Mix == nil || page.Mix.ID != m.ID || len(page.Tracks) != m.TrackCount || !page.CanWant || page.Status != "ready" {
		t.Fatalf("mix page = %+v", page)
	}
	if page.Tracks[0].Title != "Jynweythek" && page.Tracks[0].Title != "Glory Box" {
		t.Errorf("mix starts with %q, want each similar artist's most popular song first", page.Tracks[0].Title)
	}

	// Want all: only the songs the library doesn't have, and only the ones
	// a provider has.
	res := e.want(tok, map[string]any{"mix": m.ID}, http.StatusCreated)
	if len(res.Added) != 1 || !strings.HasSuffix(res.Added[0].Ref, ":v7") {
		t.Fatalf("want all = %+v", res)
	}
	if res.Message != "Added 1 song from Similar to Radiohead to Wanted." {
		t.Errorf("message = %q", res.Message)
	}
	for _, sk := range res.Skipped {
		if sk.Title == "Jynweythek" {
			t.Error("Want all tried to want a song the library has")
		}
	}
	e.do("GET", "/api/v1/discover/mixes/"+m.ID, tok, nil).expect(http.StatusOK).JSON(&page)
	for _, tr := range page.Tracks {
		if tr.Title == "Glory Box" && tr.Wanted == nil {
			t.Error("Glory Box not shown as wanted after Want all")
		}
	}
	again := e.want(tok, map[string]any{"mix": m.ID}, http.StatusOK)
	if len(again.Added) != 0 {
		t.Errorf("wanting the mix twice added %+v", again.Added)
	}

	e.do("GET", "/api/v1/discover/mixes/similar-999999", tok, nil).expectError(http.StatusNotFound, "not_found")
	e.do("GET", "/api/v1/discover/mixes/daily-1", tok, nil).expectError(http.StatusNotFound, "not_found")
}

func TestSimilarMusicNeedsCatalogsAndIsNotForChildren(t *testing.T) {
	// No catalog on: the rows are there and empty, and say why.
	e := newEnv(t)
	tok := e.admin().AccessToken
	f := e.fixture()
	e.play(tok, f.step, time.Now().Add(-time.Minute))
	var h simHome
	e.do("GET", "/api/v1/home", tok, nil).expect(http.StatusOK).JSON(&h)
	if h.SimilarStatus != "unavailable" || h.Similar == nil || len(h.Similar) != 0 || h.SimilarSongs == nil {
		t.Errorf("without catalogs: %+v", h)
	}

	// A child: nothing, and the mix route is forbidden.
	c := newEnv(t, catalogsOn())
	c.createAccount(c.admin(), map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})
	kid := c.login("kiddo", kidPassword).AccessToken
	c.do("GET", "/api/v1/home", kid, nil).expect(http.StatusOK).JSON(&h)
	if h.SimilarStatus != "unavailable" || len(h.Similar) != 0 {
		t.Errorf("child: %+v", h)
	}
	c.do("GET", "/api/v1/discover/mixes/similar-1", kid, nil).expectError(http.StatusForbidden, "forbidden")
}
