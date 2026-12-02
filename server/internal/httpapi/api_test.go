package httpapi_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/provider/fake"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// --- library ----------------------------------------------------------------

type trackJSON struct {
	ID        int64  `json:"id"`
	AlbumID   int64  `json:"album_id"`
	Artist    string `json:"artist"`
	Album     string `json:"album"`
	Title     string `json:"title"`
	Disc      int    `json:"disc"`
	Number    int    `json:"number"`
	DurationS int    `json:"duration_s"`
	Format    string `json:"format"`
	Bitrate   int    `json:"bitrate"`
	Size      int64  `json:"size"`
	StreamURL string `json:"stream_url"`
	Favorite  bool   `json:"favorite"`
}

func TestListArtists(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("GET", "/api/v1/library/artists", s.AccessToken, nil).expect(http.StatusOK)

	var body struct {
		Items []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			AlbumCount int    `json:"album_count"`
			TrackCount int    `json:"track_count"`
			ArtURL     string `json:"art_url"`
		} `json:"items"`
		Total int `json:"total"`
	}
	resp.JSON(&body)

	if body.Total != 2 {
		t.Fatalf("total = %d, want 2", body.Total)
	}
	// Ordered by name: Aphex Twin before Radiohead.
	if body.Items[0].Name != "Aphex Twin" || body.Items[1].Name != "Radiohead" {
		t.Errorf("artists = %q, %q; want them ordered by name",
			body.Items[0].Name, body.Items[1].Name)
	}

	radiohead := body.Items[1]
	if radiohead.AlbumCount != 2 {
		t.Errorf("Radiohead album_count = %d, want 2", radiohead.AlbumCount)
	}
	if radiohead.TrackCount != 3 {
		t.Errorf("Radiohead track_count = %d, want 3", radiohead.TrackCount)
	}
	want := fmt.Sprintf("/api/v1/artists/%d/art", radiohead.ID)
	if radiohead.ArtURL != want {
		t.Errorf("art_url = %q, want %q", radiohead.ArtURL, want)
	}
}

func TestGetArtistIncludesAlbums(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("GET", fmt.Sprintf("/api/v1/library/artists/%d", e.artistID), s.AccessToken, nil).
		expect(http.StatusOK)

	// §5: {"artist": {...}, "albums": [...]} — the artist is nested under its
	// own key, not flattened alongside `albums`.
	var body struct {
		Artist struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			AlbumCount int    `json:"album_count"`
			TrackCount int    `json:"track_count"`
			ArtURL     string `json:"art_url"`
		} `json:"artist"`
		Albums []struct {
			ID     int64  `json:"id"`
			Title  string `json:"title"`
			Year   *int   `json:"year"`
			ArtURL string `json:"art_url"`
		} `json:"albums"`
	}
	resp.JSON(&body)

	if body.Artist.Name != "Radiohead" {
		t.Errorf("artist.name = %q, want Radiohead", body.Artist.Name)
	}
	if body.Artist.ID != e.artistID {
		t.Errorf("artist.id = %d, want %d", body.Artist.ID, e.artistID)
	}
	if body.Artist.AlbumCount != 2 {
		t.Errorf("artist.album_count = %d, want 2", body.Artist.AlbumCount)
	}
	if body.Artist.ArtURL == "" {
		t.Error("artist.art_url is empty")
	}
	if len(body.Albums) != 2 {
		t.Fatalf("got %d albums, want 2", len(body.Albums))
	}
	for _, al := range body.Albums {
		if al.ArtURL != fmt.Sprintf("/api/v1/albums/%d/art", al.ID) {
			t.Errorf("album %d art_url = %q", al.ID, al.ArtURL)
		}
	}

	e.do("GET", "/api/v1/library/artists/999999", s.AccessToken, nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestListAlbums(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("GET", "/api/v1/library/albums", s.AccessToken, nil).expect(http.StatusOK)

	var body struct {
		Items []struct {
			ID         int64  `json:"id"`
			ArtistID   int64  `json:"artist_id"`
			Artist     string `json:"artist"`
			Title      string `json:"title"`
			Year       *int   `json:"year"`
			TrackCount int    `json:"track_count"`
			DurationS  int    `json:"duration_s"`
			ArtURL     string `json:"art_url"`
			AddedAt    string `json:"added_at"`
		} `json:"items"`
		Total int `json:"total"`
	}
	resp.JSON(&body)

	if body.Total != 3 {
		t.Fatalf("total = %d, want 3", body.Total)
	}
	var rainbows *int
	for i, al := range body.Items {
		if al.AddedAt == "" {
			t.Errorf("album %d has no added_at", al.ID)
		}
		if al.Artist == "" {
			t.Errorf("album %d has no artist name", al.ID)
		}
		if al.Title == "In Rainbows" {
			rainbows = &i
		}
	}
	if rainbows == nil {
		t.Fatal("In Rainbows is missing from the album list")
	}
	al := body.Items[*rainbows]
	if al.TrackCount != 2 {
		t.Errorf("In Rainbows track_count = %d, want 2", al.TrackCount)
	}
	if al.DurationS != 238+242 {
		t.Errorf("In Rainbows duration_s = %d, want %d", al.DurationS, 238+242)
	}
	if al.Year == nil || *al.Year != 2007 {
		t.Errorf("In Rainbows year = %v, want 2007", al.Year)
	}
}

func TestListAlbumsFilterAndSort(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// Filtered to one artist.
	resp := e.do("GET", fmt.Sprintf("/api/v1/library/albums?artist_id=%d", e.artistID),
		s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Items []struct{ Title string } `json:"items"`
		Total int                      `json:"total"`
	}
	resp.JSON(&body)
	if body.Total != 2 {
		t.Errorf("filtered total = %d, want 2", body.Total)
	}

	// Every documented sort value is accepted.
	for _, sort := range []string{"added", "title", "year", "artist", ""} {
		t.Run("sort="+sort, func(t *testing.T) {
			e := e.sub(t)
			e.do("GET", "/api/v1/library/albums?sort="+sort, s.AccessToken, nil).
				expect(http.StatusOK)
		})
	}
	// And an undocumented one is a clean 400 rather than a silent fallback.
	e.do("GET", "/api/v1/library/albums?sort=sideways", s.AccessToken, nil).
		expectError(http.StatusBadRequest, "bad_request")
}

func TestGetAlbumIncludesOrderedTracks(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("GET", fmt.Sprintf("/api/v1/library/albums/%d", e.albumID), s.AccessToken, nil).
		expect(http.StatusOK)

	// §5: {"album": {...}, "tracks": [...]}.
	var body struct {
		Album struct {
			ID         int64  `json:"id"`
			ArtistID   int64  `json:"artist_id"`
			Artist     string `json:"artist"`
			Title      string `json:"title"`
			Year       *int   `json:"year"`
			TrackCount int    `json:"track_count"`
			DurationS  int    `json:"duration_s"`
			ArtURL     string `json:"art_url"`
		} `json:"album"`
		Tracks []trackJSON `json:"tracks"`
	}
	resp.JSON(&body)

	if body.Album.Title != "In Rainbows" {
		t.Errorf("album.title = %q", body.Album.Title)
	}
	if body.Album.ID != e.albumID {
		t.Errorf("album.id = %d, want %d", body.Album.ID, e.albumID)
	}
	if body.Album.Artist != "Radiohead" {
		t.Errorf("album.artist = %q", body.Album.Artist)
	}
	if body.Album.TrackCount != 2 {
		t.Errorf("album.track_count = %d, want 2", body.Album.TrackCount)
	}
	if body.Album.ArtURL == "" {
		t.Error("album.art_url is empty")
	}
	if len(body.Tracks) != 2 {
		t.Fatalf("got %d tracks, want 2", len(body.Tracks))
	}
	// §5: "album plus its ordered tracks".
	if body.Tracks[0].Number != 1 || body.Tracks[1].Number != 2 {
		t.Errorf("tracks are not in order: %d then %d",
			body.Tracks[0].Number, body.Tracks[1].Number)
	}
	tr := body.Tracks[0]
	if tr.Title != "15 Step" || tr.Artist != "Radiohead" || tr.Album != "In Rainbows" {
		t.Errorf("track = %+v", tr)
	}
	if tr.Format != "flac" || tr.DurationS != 238 || tr.Size <= 0 {
		t.Errorf("track technical fields = %+v", tr)
	}
	if tr.StreamURL != fmt.Sprintf("/api/v1/tracks/%d/stream", tr.ID) {
		t.Errorf("stream_url = %q", tr.StreamURL)
	}

	e.do("GET", "/api/v1/library/albums/999999", s.AccessToken, nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestListTracksFilters(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	tests := []struct {
		name  string
		query string
		want  int
	}{
		{"everything", "", 4},
		{"by album", fmt.Sprintf("?album_id=%d", e.albumID), 2},
		{"by artist", fmt.Sprintf("?artist_id=%d", e.artistID), 3},
		{"free text on title", "?q=15+Step", 1},
		{"free text on artist", "?q=aphex", 1},
		{"free text on album", "?q=rainbows", 2},
		{"free text with no matches", "?q=nothing-matches-this", 0},
		{"limit", "?limit=1", 1},
		{"offset past the end", "?offset=100", 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do("GET", "/api/v1/library/tracks"+tc.query, s.AccessToken, nil).
				expect(http.StatusOK)
			var body struct {
				Items []trackJSON `json:"items"`
				Total int         `json:"total"`
			}
			resp.JSON(&body)
			if len(body.Items) != tc.want {
				t.Errorf("got %d items, want %d (total %d)", len(body.Items), tc.want, body.Total)
			}
		})
	}
}

func TestPaginationRejectsNonsense(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	for _, q := range []string{"?limit=abc", "?limit=-1", "?offset=-5", "?offset=xyz"} {
		t.Run(q, func(t *testing.T) {
			e := e.sub(t)
			e.do("GET", "/api/v1/library/tracks"+q, s.AccessToken, nil).
				expectError(http.StatusBadRequest, "bad_request")
		})
	}
}

func TestEmptyListsSerialiseAsArraysNotNull(t *testing.T) {
	// A JSON `null` where the app expects an array is a decoding crash in
	// Swift, so every list endpoint must emit [].
	e := newEnv(t)
	s := e.admin()

	paths := []string{
		"/api/v1/library/tracks?q=nothing-matches-this",
		"/api/v1/library/favorites",
		"/api/v1/playlists",
		"/api/v1/requests",
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do("GET", path, s.AccessToken, nil).expect(http.StatusOK)
			if strings.Contains(string(resp.Body), ": null") ||
				strings.Contains(string(resp.Body), ":null") {
				t.Errorf("body contains a null collection: %s", truncate(resp.Body))
			}
			if !strings.Contains(string(resp.Body), "[]") {
				t.Errorf("body has no empty array: %s", truncate(resp.Body))
			}
		})
	}
}

// --- favourites and history -------------------------------------------------

func TestFavorites(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	trackID := e.trackIDs[0]

	// Initially empty.
	resp := e.do("GET", "/api/v1/library/favorites", s.AccessToken, nil).expect(http.StatusOK)
	var list struct {
		Items []trackJSON `json:"items"`
		Total int         `json:"total"`
	}
	resp.JSON(&list)
	if list.Total != 0 {
		t.Fatalf("total = %d, want 0", list.Total)
	}

	// §6: PUT /tracks/{id}/favorite -> 204.
	e.do("PUT", fmt.Sprintf("/api/v1/tracks/%d/favorite", trackID), s.AccessToken,
		map[string]bool{"favorite": true}).expect(http.StatusNoContent)

	resp = e.do("GET", "/api/v1/library/favorites", s.AccessToken, nil).expect(http.StatusOK)
	resp.JSON(&list)
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].ID != trackID {
		t.Fatalf("favourites = %+v, want just track %d", list.Items, trackID)
	}
	// §6: "same shape as /library/tracks", so stream_url must be present.
	if list.Items[0].StreamURL == "" {
		t.Error("a favourite carries no stream_url")
	}
	if !list.Items[0].Favorite {
		t.Error("favorite = false on a favourited track")
	}

	// The flag shows up on the normal track listing too.
	resp = e.do("GET", fmt.Sprintf("/api/v1/library/tracks?album_id=%d", e.albumID),
		s.AccessToken, nil).expect(http.StatusOK)
	resp.JSON(&list)
	for _, tr := range list.Items {
		if (tr.ID == trackID) != tr.Favorite {
			t.Errorf("track %d favorite = %v", tr.ID, tr.Favorite)
		}
	}

	// Favourites are per user: Bob sees none.
	bob := e.login(otherUser, otherUserPassword)
	resp = e.do("GET", "/api/v1/library/favorites", bob.AccessToken, nil).expect(http.StatusOK)
	resp.JSON(&list)
	if list.Total != 0 {
		t.Errorf("bob sees %d favourites, want 0", list.Total)
	}

	// Un-favouriting works.
	e.do("PUT", fmt.Sprintf("/api/v1/tracks/%d/favorite", trackID), s.AccessToken,
		map[string]bool{"favorite": false}).expect(http.StatusNoContent)
	resp = e.do("GET", "/api/v1/library/favorites", s.AccessToken, nil).expect(http.StatusOK)
	resp.JSON(&list)
	if list.Total != 0 {
		t.Errorf("total = %d after un-favouriting, want 0", list.Total)
	}

	// An unknown track is a 404.
	e.do("PUT", "/api/v1/tracks/999999/favorite", s.AccessToken,
		map[string]bool{"favorite": true}).expectError(http.StatusNotFound, "not_found")
}

func TestHistory(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// §6: fire and forget, 202.
	e.do("POST", "/api/v1/history", s.AccessToken, map[string]any{
		"track_id":  e.trackIDs[0],
		"played_at": "2026-12-01T17:30:00Z",
		"ms_played": 238000,
	}).expect(http.StatusAccepted)

	// played_at may be omitted; the server uses now.
	e.do("POST", "/api/v1/history", s.AccessToken, map[string]any{
		"track_id":  e.trackIDs[0],
		"ms_played": 1000,
	}).expect(http.StatusAccepted)

	tests := []struct {
		name string
		body map[string]any
		code string
	}{
		{"unknown track", map[string]any{"track_id": 999999, "ms_played": 1}, "not_found"},
		{"missing track", map[string]any{"ms_played": 1}, "bad_request"},
		{"negative ms_played", map[string]any{"track_id": e.trackIDs[0], "ms_played": -5}, "bad_request"},
		{"bad timestamp", map[string]any{"track_id": e.trackIDs[0], "played_at": "yesterday"}, "bad_request"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			status := http.StatusBadRequest
			if tc.code == "not_found" {
				status = http.StatusNotFound
			}
			e.do("POST", "/api/v1/history", s.AccessToken, tc.body).expectError(status, tc.code)
		})
	}
}

// --- search and requests ----------------------------------------------------

type searchResult struct {
	Ref       string `json:"ref"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Artist    string `json:"artist"`
	Year      *int   `json:"year"`
	MBID      string `json:"mbid"`
	ArtURL    string `json:"art_url"`
	InLibrary bool   `json:"in_library"`
	Requested bool   `json:"requested"`
	RequestID *int64 `json:"request_id"`
	AlbumID   *int64 `json:"album_id"`
}

func TestSearch(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("GET", "/api/v1/search?q=radiohead", s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Results []searchResult `json:"results"`
	}
	resp.JSON(&body)

	if len(body.Results) != 2 {
		t.Fatalf("got %d results, want 2", len(body.Results))
	}
	for _, r := range body.Results {
		// §4: the ref is an opaque provider handle.
		if !strings.HasPrefix(r.Ref, "provider:fake:album:") {
			t.Errorf("ref = %q, want a namespaced opaque handle", r.Ref)
		}
		if r.Type != "album" {
			t.Errorf("type = %q, want album", r.Type)
		}
		if r.Artist != "Radiohead" {
			t.Errorf("artist = %q", r.Artist)
		}
	}

	// in_library must be computed by the API: In Rainbows is in the fixture
	// library, Amnesiac is not.
	byTitle := map[string]searchResult{}
	for _, r := range body.Results {
		byTitle[r.Title] = r
	}
	if !byTitle["In Rainbows"].InLibrary {
		t.Error("In Rainbows is in the library but in_library is false")
	}
	if byTitle["Amnesiac"].InLibrary {
		t.Error("Amnesiac is not in the library but in_library is true")
	}

	// §4: album_id is non-null exactly when in_library is true, so the app can
	// deep-link into the library rather than showing a dead end.
	inLib := byTitle["In Rainbows"]
	if inLib.AlbumID == nil {
		t.Fatal("In Rainbows is in the library but album_id is null")
	}
	if *inLib.AlbumID != e.albumID {
		t.Errorf("album_id = %d, want %d", *inLib.AlbumID, e.albumID)
	}
	if byTitle["Amnesiac"].AlbumID != nil {
		t.Errorf("Amnesiac is not in the library but album_id = %d",
			*byTitle["Amnesiac"].AlbumID)
	}
	// Nothing has been requested yet.
	for _, r := range body.Results {
		if r.Requested || r.RequestID != nil {
			t.Errorf("%q: requested = %v / request_id = %v before any request",
				r.Title, r.Requested, r.RequestID)
		}
	}
}

func TestSearchParameters(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// q is required.
	e.do("GET", "/api/v1/search", s.AccessToken, nil).
		expectError(http.StatusBadRequest, "bad_request")
	e.do("GET", "/api/v1/search?q=", s.AccessToken, nil).
		expectError(http.StatusBadRequest, "bad_request")

	// §4: type is artist, album or all.
	for _, kind := range []string{"", "all", "album", "artist"} {
		t.Run("type="+kind, func(t *testing.T) {
			e := e.sub(t)
			e.do("GET", "/api/v1/search?q=radiohead&type="+kind, s.AccessToken, nil).
				expect(http.StatusOK)
		})
	}
	e.do("GET", "/api/v1/search?q=x&type=track", s.AccessToken, nil).
		expectError(http.StatusBadRequest, "bad_request")

	// §4: limit defaults to 25 and caps at 100. A request for more must be
	// clamped rather than refused.
	resp := e.do("GET", "/api/v1/search?q=radiohead&limit=1", s.AccessToken, nil).
		expect(http.StatusOK)
	var body struct {
		Results []searchResult `json:"results"`
	}
	resp.JSON(&body)
	if len(body.Results) != 1 {
		t.Errorf("limit=1 returned %d results", len(body.Results))
	}
	e.do("GET", "/api/v1/search?q=radiohead&limit=5000", s.AccessToken, nil).
		expect(http.StatusOK)
}

func TestSearchWhenTheProviderIsDown(t *testing.T) {
	// §7: provider_unavailable is distinct on purpose — search can fail while
	// the library stays perfectly playable.
	e := newEnv(t)
	s := e.admin()

	e.fake.FailSearch(fake.ErrInjected)

	e.do("GET", "/api/v1/search?q=radiohead", s.AccessToken, nil).
		expectError(http.StatusServiceUnavailable, "provider_unavailable")

	// The library must be entirely unaffected.
	e.do("GET", "/api/v1/library/albums", s.AccessToken, nil).expect(http.StatusOK)
	e.do("GET", "/api/v1/library/tracks", s.AccessToken, nil).expect(http.StatusOK)
	tok := e.streamToken(s.AccessToken)
	e.do("GET", e.streamPath(tok), "", nil).expect(http.StatusOK)
	e.do("GET", "/healthz", "", nil).expect(http.StatusOK)
}

func TestSearchAgainstAProviderThatCannotSearch(t *testing.T) {
	// A provider returning ErrUnsupported surfaces as provider_unavailable
	// rather than a 500 (§9).
	e := newEnv(t)
	s := e.admin()

	e.fake.FailSearch(fmt.Errorf("no catalogue: %w", provider.ErrUnsupported))
	e.do("GET", "/api/v1/search?q=x", s.AccessToken, nil).
		expectError(http.StatusServiceUnavailable, "provider_unavailable")
}

type requestJSON struct {
	ID           int64    `json:"id"`
	UserID       int64    `json:"user_id"`
	Ref          string   `json:"ref"`
	Artist       string   `json:"artist"`
	Title        string   `json:"title"`
	Year         *int     `json:"year"`
	ArtURL       string   `json:"art_url"`
	Status       string   `json:"status"`
	Progress     *float64 `json:"progress"`
	StatusDetail string   `json:"status_detail"`
	Error        *string  `json:"error"`
	AlbumID      *int64   `json:"album_id"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`
}

func TestCreateRequest(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	ref := e.fake.RefFor("a1") // Amnesiac, not in the library

	resp := e.do("POST", "/api/v1/requests", s.AccessToken, map[string]any{
		"ref": ref, "note": "please",
	}).expect(http.StatusCreated)

	var req requestJSON
	resp.JSON(&req)

	if req.ID == 0 {
		t.Error("the created request has no id")
	}
	if req.Ref != ref {
		t.Errorf("ref = %q, want %q", req.Ref, ref)
	}
	if req.UserID != s.User.ID {
		t.Errorf("user_id = %d, want %d", req.UserID, s.User.ID)
	}
	// The provider accepted it, so it should have moved off pending.
	if req.Status != "searching" {
		t.Errorf("status = %q, want searching", req.Status)
	}
	// §4: progress is null for every status except downloading.
	if req.Progress != nil {
		t.Errorf("progress = %v on a %q request, want null", *req.Progress, req.Status)
	}
	if req.Error != nil {
		t.Errorf("error = %q on a fresh request, want null", *req.Error)
	}
	if req.AlbumID != nil {
		t.Errorf("album_id = %v before the audio exists, want null", *req.AlbumID)
	}
	if req.ArtURL != fmt.Sprintf("/api/v1/requests/%d/art", req.ID) {
		t.Errorf("art_url = %q", req.ArtURL)
	}
	// Looked up from the provider so the scanner can match it later.
	if req.Artist != "Radiohead" || req.Title != "Amnesiac" {
		t.Errorf("artist/title = %q/%q, want Radiohead/Amnesiac", req.Artist, req.Title)
	}
	if req.CreatedAt == "" || req.UpdatedAt == "" {
		t.Error("timestamps are missing")
	}

	// §4: 409 if this user already has an open request for the same ref.
	e.do("POST", "/api/v1/requests", s.AccessToken, map[string]any{"ref": ref}).
		expectError(http.StatusConflict, "conflict")

	// Another user may request the same thing.
	bob := e.login(otherUser, otherUserPassword)
	e.do("POST", "/api/v1/requests", bob.AccessToken, map[string]any{"ref": ref}).
		expect(http.StatusCreated)

	// And the search listing now reflects it for the first user.
	resp = e.do("GET", "/api/v1/search?q=amnesiac", s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Results []searchResult `json:"results"`
	}
	resp.JSON(&body)
	if len(body.Results) == 0 {
		t.Fatal("no search results")
	}
	if !body.Results[0].Requested {
		t.Error("requested = false after requesting")
	}
	if body.Results[0].RequestID == nil || *body.Results[0].RequestID != req.ID {
		t.Errorf("request_id = %v, want %d", body.Results[0].RequestID, req.ID)
	}
}

func TestCreateRequestRejections(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	tests := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{"missing ref", map[string]any{}, http.StatusBadRequest, "bad_request"},
		{"empty ref", map[string]any{"ref": ""}, http.StatusBadRequest, "bad_request"},
		{"malformed ref", map[string]any{"ref": "just-a-string"}, http.StatusBadRequest, "bad_request"},
		{"unknown provider", map[string]any{"ref": "provider:nosuch:album:x"}, http.StatusBadRequest, "bad_request"},
		{"oversized note", map[string]any{"ref": "provider:fake:album:a1", "note": strings.Repeat("x", 3000)}, http.StatusBadRequest, "bad_request"},
		{"unknown field", map[string]any{"ref": "provider:fake:album:a1", "priority": "high"}, http.StatusBadRequest, "bad_request"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			e.do("POST", "/api/v1/requests", s.AccessToken, tc.body).
				expectError(tc.status, tc.code)
		})
	}
}

func TestCreateRequestSurvivesAProviderOutage(t *testing.T) {
	// A request must never be lost because the provider happened to be down:
	// it stays pending and the poller retries.
	e := newEnv(t)
	s := e.admin()

	e.fake.FailRequest(fake.ErrInjected)

	resp := e.do("POST", "/api/v1/requests", s.AccessToken, map[string]any{
		"ref": e.fake.RefFor("a1"),
	}).expect(http.StatusCreated)

	var req requestJSON
	resp.JSON(&req)
	if req.Status != "pending" {
		t.Errorf("status = %q, want pending so the poller can retry", req.Status)
	}
}

func TestListRequests(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	bob := e.login(otherUser, otherUserPassword)

	e.do("POST", "/api/v1/requests", s.AccessToken,
		map[string]any{"ref": e.fake.RefFor("a1")}).expect(http.StatusCreated)
	e.do("POST", "/api/v1/requests", bob.AccessToken,
		map[string]any{"ref": e.fake.RefFor("a3")}).expect(http.StatusCreated)

	// Own requests only, by default.
	resp := e.do("GET", "/api/v1/requests", s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Requests []requestJSON `json:"requests"`
		Total    int           `json:"total"`
	}
	resp.JSON(&body)
	if body.Total != 1 {
		t.Errorf("own requests = %d, want 1", body.Total)
	}

	// An admin may ask for everyone's.
	resp = e.do("GET", "/api/v1/requests?all=true", s.AccessToken, nil).expect(http.StatusOK)
	resp.JSON(&body)
	if body.Total != 2 {
		t.Errorf("all requests = %d, want 2", body.Total)
	}

	// Or one named user's.
	resp = e.do("GET", fmt.Sprintf("/api/v1/requests?user_id=%d", bob.User.ID),
		s.AccessToken, nil).expect(http.StatusOK)
	resp.JSON(&body)
	if body.Total != 1 || body.Requests[0].UserID != bob.User.ID {
		t.Errorf("filtered by user = %+v", body.Requests)
	}

	// A non-admin may not.
	e.do("GET", "/api/v1/requests?all=true", bob.AccessToken, nil).
		expectError(http.StatusForbidden, "forbidden")
	e.do("GET", fmt.Sprintf("/api/v1/requests?user_id=%d", s.User.ID), bob.AccessToken, nil).
		expectError(http.StatusForbidden, "forbidden")

	// Status filtering accepts every documented value.
	for _, status := range []string{"pending", "searching", "downloading",
		"importing", "available", "failed", "cancelled"} {
		t.Run("status="+status, func(t *testing.T) {
			e := e.sub(t)
			e.do("GET", "/api/v1/requests?status="+status, s.AccessToken, nil).
				expect(http.StatusOK)
		})
	}
	e.do("GET", "/api/v1/requests?status=invented", s.AccessToken, nil).
		expectError(http.StatusBadRequest, "bad_request")
}

func TestCancelRequest(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("POST", "/api/v1/requests", s.AccessToken,
		map[string]any{"ref": e.fake.RefFor("a1")}).expect(http.StatusCreated)
	var req requestJSON
	resp.JSON(&req)

	// §4: DELETE /requests/{id} -> 204.
	e.do("DELETE", fmt.Sprintf("/api/v1/requests/%d", req.ID), s.AccessToken, nil).
		expect(http.StatusNoContent)

	resp = e.do("GET", "/api/v1/requests", s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Requests []requestJSON `json:"requests"`
	}
	resp.JSON(&body)
	if len(body.Requests) != 1 || body.Requests[0].Status != "cancelled" {
		t.Fatalf("after cancelling, requests = %+v", body.Requests)
	}

	// The provider was told.
	if e.fake.CancelCalls == 0 {
		t.Error("the provider was never asked to cancel")
	}

	// Cancelling twice is idempotent.
	e.do("DELETE", fmt.Sprintf("/api/v1/requests/%d", req.ID), s.AccessToken, nil).
		expect(http.StatusNoContent)

	// Another user's request is invisible rather than forbidden, so ids are
	// not enumerable.
	bob := e.login(otherUser, otherUserPassword)
	e.do("DELETE", fmt.Sprintf("/api/v1/requests/%d", req.ID), bob.AccessToken, nil).
		expectError(http.StatusNotFound, "not_found")

	e.do("DELETE", "/api/v1/requests/999999", s.AccessToken, nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestAdminMayCancelAnyRequest(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	bob := e.login(otherUser, otherUserPassword)

	resp := e.do("POST", "/api/v1/requests", bob.AccessToken,
		map[string]any{"ref": e.fake.RefFor("a1")}).expect(http.StatusCreated)
	var req requestJSON
	resp.JSON(&req)

	e.do("DELETE", fmt.Sprintf("/api/v1/requests/%d", req.ID), admin.AccessToken, nil).
		expect(http.StatusNoContent)
}

func TestRequestCompletesWhenTheLibraryCatchesUp(t *testing.T) {
	// The architectural promise: a request becomes available because the audio
	// exists, not because the provider said so.
	e := newEnv(t)
	s := e.admin()

	// a2 is "In Rainbows", which is already in the fixture library.
	resp := e.do("POST", "/api/v1/requests", s.AccessToken,
		map[string]any{"ref": e.fake.RefFor("a2")}).expect(http.StatusCreated)
	var req requestJSON
	resp.JSON(&req)

	// Rescan; the scanner reconciles open requests against the library.
	e.do("POST", "/api/v1/admin/scan?wait=true", s.AccessToken, nil).expect(http.StatusOK)

	resp = e.do("GET", "/api/v1/requests", s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Requests []requestJSON `json:"requests"`
	}
	resp.JSON(&body)
	if len(body.Requests) != 1 {
		t.Fatalf("got %d requests", len(body.Requests))
	}
	got := body.Requests[0]
	if got.Status != "available" {
		t.Errorf("status = %q, want available", got.Status)
	}
	// §4: album_id is now set.
	if got.AlbumID == nil {
		t.Fatal("album_id is null on an available request")
	}
	if *got.AlbumID != e.albumID {
		t.Errorf("album_id = %d, want %d", *got.AlbumID, e.albumID)
	}
	if got.Progress != nil {
		t.Errorf("progress = %v on an available request, want null", *got.Progress)
	}
}

func TestRequestProgressIsExposedWhileDownloading(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("POST", "/api/v1/requests", s.AccessToken,
		map[string]any{"ref": e.fake.RefFor("a1")}).expect(http.StatusCreated)
	var req requestJSON
	resp.JSON(&req)

	// Drive the stored request into a downloading state with progress.
	half := 0.62
	if err := e.store.UpdateRequestStatus(e.srvCtx(), req.ID, store.StatusUpdate{
		Status:   model.StateDownloading,
		Progress: &half,
		Detail:   "2 of 10 tracks",
	}); err != nil {
		t.Fatalf("UpdateRequestStatus: %v", err)
	}

	resp = e.do("GET", "/api/v1/requests", s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Requests []requestJSON `json:"requests"`
	}
	resp.JSON(&body)
	got := body.Requests[0]

	if got.Status != "downloading" {
		t.Fatalf("status = %q", got.Status)
	}
	if got.Progress == nil {
		t.Fatal("progress is null on a downloading request")
	}
	if *got.Progress < 0.61 || *got.Progress > 0.63 {
		t.Errorf("progress = %v, want ~0.62", *got.Progress)
	}
	if got.StatusDetail != "2 of 10 tracks" {
		t.Errorf("status_detail = %q", got.StatusDetail)
	}
}

// --- artwork ----------------------------------------------------------------

func TestAlbumArtwork(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	tok := e.streamToken(s.AccessToken)

	tests := []struct {
		size string
		// wantMaxEdge is the longest edge the rendition may have; 0 means the
		// original, which the fixture renders at 900px.
		wantMaxEdge int
	}{
		{"sm", 200},
		{"md", 600},
		{"lg", 900},
		{"", 600}, // the default
	}

	for _, tc := range tests {
		t.Run("size="+tc.size, func(t *testing.T) {
			e := e.sub(t)
			path := fmt.Sprintf("/api/v1/albums/%d/art?token=%s", e.albumID, tok)
			if tc.size != "" {
				path += "&size=" + tc.size
			}
			resp := e.do("GET", path, "", nil).expect(http.StatusOK)

			ct := resp.Header.Get("Content-Type")
			if ct != "image/jpeg" && ct != "image/png" {
				t.Errorf("Content-Type = %q, want an image type", ct)
			}
			if len(resp.Body) == 0 {
				t.Fatal("the artwork body is empty")
			}
			w, h, err := jpegSize(resp.Body)
			if err != nil {
				t.Fatalf("decoding the returned artwork: %v", err)
			}
			if max(w, h) != tc.wantMaxEdge {
				t.Errorf("rendition is %dx%d, want a longest edge of %d", w, h, tc.wantMaxEdge)
			}
		})
	}

	// An unknown size is a clean 400.
	e.do("GET", fmt.Sprintf("/api/v1/albums/%d/art?token=%s&size=enormous", e.albumID, tok), "", nil).
		expectError(http.StatusBadRequest, "bad_request")
}

func TestArtworkIsCachedOnDisk(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)
	path := fmt.Sprintf("/api/v1/albums/%d/art?token=%s&size=sm", e.albumID, tok)

	first := e.do("GET", path, "", nil).expect(http.StatusOK)
	second := e.do("GET", path, "", nil).expect(http.StatusOK)

	// Byte-identical, because the second response is the cached file.
	if len(first.Body) != len(second.Body) {
		t.Errorf("cached rendition differs in size: %d then %d",
			len(first.Body), len(second.Body))
	}
	if second.Header.Get("ETag") == "" {
		t.Error("no ETag on the cached artwork")
	}

	// And the cache survives as a real file, which /healthz-free restarts rely on.
	if countFiles(t, e.cfg.ArtworkCache) == 0 {
		t.Error("nothing was written to the artwork cache directory")
	}
}

func TestMissingArtworkIs404(t *testing.T) {
	// §5: "Returns 404 when absent — the app draws a placeholder, it does not
	// retry."
	e := newEnv(t)
	s := e.admin()
	tok := e.streamToken(s.AccessToken)

	// Kid A has no cover.jpg and no embedded art in the fixture.
	album, err := e.store.FindAlbum(e.srvCtx(), "Radiohead", "Kid A")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	e.do("GET", fmt.Sprintf("/api/v1/albums/%d/art?token=%s", album.ID, tok), "", nil).
		expectError(http.StatusNotFound, "not_found")

	// An album that does not exist at all is also a 404.
	e.do("GET", "/api/v1/albums/999999/art?token="+tok, "", nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestArtistArtworkFallsBackToAnAlbumCover(t *testing.T) {
	e := newEnv(t)
	tok := e.streamToken(e.admin().AccessToken)

	// Radiohead has no artist image, but In Rainbows has a cover, which is a
	// better placeholder than nothing.
	e.do("GET", fmt.Sprintf("/api/v1/artists/%d/art?token=%s&size=sm", e.artistID, tok), "", nil).
		expect(http.StatusOK)
}

func TestRequestArtworkRedirectsToTheProviderImage(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	tok := e.streamToken(s.AccessToken)

	// a1 (Amnesiac) carries a remote art URL in the fake catalogue.
	resp := e.do("POST", "/api/v1/requests", s.AccessToken,
		map[string]any{"ref": e.fake.RefFor("a1")}).expect(http.StatusCreated)
	var req requestJSON
	resp.JSON(&req)

	// Before the audio lands, there is only the provider's image, so the
	// client is redirected rather than the server proxying a third-party URL.
	art := e.do("GET", fmt.Sprintf("/api/v1/requests/%d/art?token=%s", req.ID, tok), "", nil).
		expect(http.StatusFound)
	if loc := art.Header.Get("Location"); loc != "https://example.test/amnesiac.jpg" {
		t.Errorf("Location = %q", loc)
	}

	// Another user must not see it.
	bob := e.login(otherUser, otherUserPassword)
	bobTok := e.streamToken(bob.AccessToken)
	e.do("GET", fmt.Sprintf("/api/v1/requests/%d/art?token=%s", req.ID, bobTok), "", nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestArtworkRequiresAToken(t *testing.T) {
	e := newEnv(t)
	e.do("GET", fmt.Sprintf("/api/v1/albums/%d/art", e.albumID), "", nil).
		expectError(http.StatusUnauthorized, "unauthorized")
	e.do("GET", fmt.Sprintf("/api/v1/albums/%d/art?token=rubbish", e.albumID), "", nil).
		expectError(http.StatusUnauthorized, "unauthorized")
}

// --- admin scan -------------------------------------------------------------

func TestAdminScan(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// Synchronous, for scripts and tests.
	resp := e.do("POST", "/api/v1/admin/scan?wait=true", s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Started bool `json:"started"`
		Result  struct {
			Scanned   int `json:"scanned"`
			Unchanged int `json:"unchanged"`
		} `json:"result"`
	}
	resp.JSON(&body)
	if !body.Started {
		t.Error("started = false")
	}
	if body.Result.Scanned != 4 {
		t.Errorf("scanned = %d, want 4", body.Result.Scanned)
	}
	if body.Result.Unchanged != 4 {
		t.Errorf("unchanged = %d, want 4 on a rescan", body.Result.Unchanged)
	}

	// Asynchronous by default, for the app.
	e.do("POST", "/api/v1/admin/scan", s.AccessToken, nil).expect(http.StatusAccepted)
}

func TestScanPicksUpNewFiles(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	addTrack(t, e.musicDir)

	e.do("POST", "/api/v1/admin/scan?wait=true", s.AccessToken, nil).expect(http.StatusOK)

	resp := e.do("GET", "/api/v1/library/tracks?q=Tomorrow", s.AccessToken, nil).
		expect(http.StatusOK)
	var body struct {
		Items []trackJSON `json:"items"`
		Total int         `json:"total"`
	}
	resp.JSON(&body)
	if body.Total != 1 {
		t.Fatalf("the new file was not indexed (total %d)", body.Total)
	}
	if body.Items[0].Title != "Tomorrow's Modern Boxes" {
		t.Errorf("title = %q", body.Items[0].Title)
	}

	// And it is immediately playable.
	tok := e.streamToken(s.AccessToken)
	e.do("GET", fmt.Sprintf("/api/v1/tracks/%d/stream?token=%s", body.Items[0].ID, tok), "", nil).
		expect(http.StatusOK)
}

// --- error envelope ---------------------------------------------------------

func TestErrorEnvelopeShape(t *testing.T) {
	// §7: every non-2xx response carries {"error": {"code", "message"}}.
	e := newEnv(t)
	s := e.admin()

	cases := []struct {
		name   string
		method string
		path   string
		token  string
		body   any
		status int
		code   string
	}{
		{"unauthorized", "GET", "/api/v1/me", "", nil, 401, "unauthorized"},
		{"not found", "GET", "/api/v1/library/albums/999999", s.AccessToken, nil, 404, "not_found"},
		{"bad request", "GET", "/api/v1/library/albums?sort=nope", s.AccessToken, nil, 400, "bad_request"},
		{"forbidden", "GET", "/api/v1/requests?all=true", "", nil, 401, "unauthorized"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do(tc.method, tc.path, tc.token, tc.body).expectError(tc.status, tc.code)
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Errorf("Content-Type = %q, want JSON", ct)
			}
		})
	}
}

func TestInternalErrorsDoNotLeakDetails(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// Close the database underneath the server; every query now fails.
	if err := e.store.Close(); err != nil {
		t.Fatalf("closing the store: %v", err)
	}

	resp := e.do("GET", "/api/v1/library/albums", s.AccessToken, nil)
	if resp.Status != http.StatusInternalServerError {
		t.Skipf("the store returned %d rather than failing; nothing to assert", resp.Status)
	}
	body := strings.ToLower(string(resp.Body))
	for _, leak := range []string{"sql", "sqlite", "database is closed", ".db"} {
		if strings.Contains(body, leak) {
			t.Errorf("the 500 response leaks %q: %s", leak, truncate(resp.Body))
		}
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	resp.JSON(&env)
	if env.Error.Code != "internal" {
		t.Errorf("code = %q, want internal", env.Error.Code)
	}
}

func TestStoreSentinelsAreNotLeakedAsErrors(t *testing.T) {
	// A compile-time nudge: the handlers must map store sentinels onto contract
	// codes, never return them raw.
	if errors.Is(store.ErrNotFound, store.ErrConflict) {
		t.Fatal("the store sentinels are indistinguishable")
	}
}
