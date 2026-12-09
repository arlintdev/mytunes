package httpapi_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/store"
)

type radioStationJSON struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Subtitle     string   `json:"subtitle"`
	ArtURLs      []string `json:"art_urls"`
	SeedTrackID  *int64   `json:"seed_track_id"`
	SeedArtistID int64    `json:"seed_artist_id"`
	Downloads    bool     `json:"downloads"`
	Downloading  int      `json:"downloading"`
}

type radioJSON struct {
	Station radioStationJSON `json:"station"`
	Tracks  []struct {
		ID        int64  `json:"id"`
		Title     string `json:"title"`
		Artist    string `json:"artist"`
		StreamURL string `json:"stream_url"`
	} `json:"tracks"`
}

func (e *env) radioNext(token, id string, ahead int) radioJSON {
	e.t.Helper()
	var out radioJSON
	e.do("POST", "/api/v1/radio/"+id+"/next", token, map[string]any{"ahead": ahead}).expect(http.StatusOK).JSON(&out)
	return out
}

func checkRadioTracks(t *testing.T, r radioJSON, n int) {
	t.Helper()
	if len(r.Tracks) != n {
		t.Fatalf("got %d songs, want %d", len(r.Tracks), n)
	}
	for i, tr := range r.Tracks {
		if tr.StreamURL == "" {
			t.Errorf("%s has no stream url", tr.Title)
		}
		if i > 0 && r.Tracks[i-1].ID == tr.ID {
			t.Errorf("%s twice in a row", tr.Title)
		}
	}
}

func TestRadioStaysTenAheadAndAddsNewSongs(t *testing.T) {
	e := newEnv(t, catalogsOn(songProviderName))
	addSimilarArtists(e.testCat)
	e.songs.songs = append(e.songs.songs, song{"v7", "Portishead - Glory Box (Official Video)", "Portishead"})
	tok := e.admin().AccessToken
	f := e.fixture()
	now := time.Now()
	e.play(tok, f.step, now.Add(-20*time.Minute))
	e.play(tok, f.jynweythek, now.Add(-10*time.Minute))

	// Started on a song: ten more after it, not starting with it.
	var r radioJSON
	e.do("POST", "/api/v1/radio", tok, map[string]any{"track_id": f.step}).expect(http.StatusCreated).JSON(&r)
	st := r.Station
	if st.ID == "" || st.Title != "15 Step Radio" || st.SeedTrackID == nil || *st.SeedTrackID != f.step || !st.Downloads {
		t.Fatalf("station = %+v", st)
	}
	checkRadioTracks(t, r, 10)
	if r.Tracks[0].ID == f.step {
		t.Error("the radio repeats the song it was started on first")
	}

	// The app has played two of them: two more.
	e.api.Wait() // the catalog lookup for Radiohead
	checkRadioTracks(t, e.radioNext(tok, st.ID, 8), 2)

	// That ask also went looking for songs the library lacks: Glory Box is
	// one a provider has.
	e.api.Wait()
	if !slices.ContainsFunc(e.songs.requested(), func(ref string) bool { return ref == "v7" || len(ref) > 3 && ref[len(ref)-3:] == ":v7" }) {
		t.Fatalf("requested %v, want Glory Box (v7)", e.songs.requested())
	}
	reqs, _, err := e.store.ListRequests(e.srvCtx(), store.RequestFilter{}, store.Page{Limit: 10})
	if err != nil || len(reqs) == 0 {
		t.Fatalf("requests = %v, %v", reqs, err)
	}
	r = e.radioNext(tok, st.ID, 10)
	if len(r.Tracks) != 0 || r.Station.Downloading == 0 {
		t.Fatalf("full queue: %d songs, %d downloading; want none and a download going", len(r.Tracks), r.Station.Downloading)
	}

	// It downloads (here: into Kid A, standing in for the new album, whose
	// only song it then is) and is next in the queue, even though the queue
	// is full.
	if err := e.store.MarkRequestAvailable(e.srvCtx(), reqs[0].ID, f.kidA, ""); err != nil {
		t.Fatal(err)
	}
	r = e.radioNext(tok, st.ID, 10)
	if len(r.Tracks) != 1 || r.Tracks[0].ID != f.everything {
		t.Fatalf("after the download: %+v, want the downloaded song alone", r.Tracks)
	}
	e.api.Wait()

	// Someone else can't use it; once stopped, it's gone.
	bob := e.login(otherUser, otherUserPassword).AccessToken
	e.do("POST", "/api/v1/radio/"+st.ID+"/next", bob, map[string]any{"ahead": 0}).expectError(http.StatusNotFound, "not_found")
	e.do("DELETE", "/api/v1/radio/"+st.ID, tok, nil).expect(http.StatusNoContent)
	e.do("POST", "/api/v1/radio/"+st.ID+"/next", tok, map[string]any{"ahead": 0}).expectError(http.StatusNotFound, "not_found")

	// Started on an artist.
	e.do("POST", "/api/v1/radio", tok, map[string]any{"artist_id": e.artistID}).expect(http.StatusCreated).JSON(&r)
	if r.Station.SeedTrackID != nil || r.Station.SeedArtistID != e.artistID {
		t.Errorf("artist station = %+v", r.Station)
	}
	checkRadioTracks(t, r, 10)

	e.do("POST", "/api/v1/radio", tok, map[string]any{}).expectError(http.StatusBadRequest, "bad_request")
	e.do("POST", "/api/v1/radio", tok, map[string]any{"track_id": 999999}).expectError(http.StatusNotFound, "not_found")
}

func TestRadioWithoutDownloads(t *testing.T) {
	// No catalog: library songs only.
	e := newEnv(t)
	tok := e.admin().AccessToken
	f := e.fixture()
	var r radioJSON
	e.do("POST", "/api/v1/radio", tok, map[string]any{"track_id": f.step}).expect(http.StatusCreated).JSON(&r)
	if r.Station.Downloads {
		t.Error("downloads on with no catalog")
	}
	checkRadioTracks(t, r, 10)
	checkRadioTracks(t, e.radioNext(tok, r.Station.ID, 3), 7)

	// A child gets radio on what was shared with them, but it never
	// downloads.
	c := newEnv(t, catalogsOn(songProviderName))
	admin := c.admin()
	kidAcct := c.createAccount(admin, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})
	cf := c.fixture()
	c.share(admin, kidAcct.ID, "album", cf.inRainbows)
	kid := c.login("kiddo", kidPassword).AccessToken
	c.do("POST", "/api/v1/radio", kid, map[string]any{"track_id": cf.jynweythek}).expectError(http.StatusNotFound, "not_found")
	c.do("POST", "/api/v1/radio", kid, map[string]any{"track_id": cf.step}).expect(http.StatusCreated).JSON(&r)
	if r.Station.Downloads {
		t.Error("a child's radio downloads")
	}
	for _, tr := range r.Tracks {
		if tr.ID != cf.step && tr.ID != cf.bodysnatchers {
			t.Errorf("a child's radio played %s, which wasn't shared", tr.Title)
		}
	}
	checkRadioTracks(t, r, 10)
	c.radioNext(kid, r.Station.ID, 0)
	c.api.Wait()
	if got := c.songs.requested(); len(got) != 0 {
		t.Errorf("a child's radio wanted %v", got)
	}
}

func TestSignals(t *testing.T) {
	e := newEnv(t)
	me := e.admin()
	tok := me.AccessToken
	f := e.fixture()
	send := func(body map[string]any) *response {
		return e.do("POST", "/api/v1/signals", tok, body)
	}
	send(map[string]any{"track_id": f.step, "kind": "skip", "ms_played": 4000}).expect(http.StatusAccepted)
	send(map[string]any{"track_id": f.step, "kind": "skip", "at": time.Now().UTC().Format(time.RFC3339)}).expect(http.StatusAccepted)
	send(map[string]any{"track_id": f.bodysnatchers, "kind": "pick"}).expect(http.StatusAccepted)
	got, err := e.store.RecentSignals(e.srvCtx(), me.User.ID, time.Now().Add(-time.Hour), 10)
	if err != nil || len(got) != 3 {
		t.Fatalf("signals = %+v, %v", got, err)
	}

	send(map[string]any{"track_id": f.step, "kind": "love"}).expectError(http.StatusBadRequest, "bad_request")
	send(map[string]any{"kind": "skip"}).expectError(http.StatusBadRequest, "bad_request")
	send(map[string]any{"track_id": 999999, "kind": "skip"}).expectError(http.StatusNotFound, "not_found")

	// A child can't signal a song they can't see.
	e.createAccount(me, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})
	kid := e.login("kiddo", kidPassword).AccessToken
	e.do("POST", "/api/v1/signals", kid, map[string]any{"track_id": f.step, "kind": "pick"}).expectError(http.StatusNotFound, "not_found")
}
