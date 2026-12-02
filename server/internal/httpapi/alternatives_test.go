package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
)

type alternativesResponse struct {
	Track struct {
		ID     int64  `json:"id"`
		Title  string `json:"title"`
		Artist string `json:"artist"`
	} `json:"track"`
	Query    string `json:"query"`
	Provider string `json:"provider"`
	Results  []struct {
		Ref       string `json:"ref"`
		Title     string `json:"title"`
		Artist    string `json:"artist"`
		Requested bool   `json:"requested"`
		RequestID *int64 `json:"request_id"`
	} `json:"results"`
}

func (e *env) alternatives(token string, trackID int64, query string) alternativesResponse {
	e.t.Helper()
	path := fmt.Sprintf("/api/v1/library/tracks/%d/alternatives%s", trackID, query)
	var out alternativesResponse
	e.do("GET", path, token, nil).expect(http.StatusOK).JSON(&out)
	return out
}

// The endpoint takes a track id, not a query, so the client never has to
// decide what "an alternative" means. It echoes back both the track and the
// words it searched for.
func TestAlternativesEchoesTheTrackAndTheQuery(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	var track struct {
		Items []struct {
			ID     int64  `json:"id"`
			Title  string `json:"title"`
			Artist string `json:"artist"`
		} `json:"items"`
	}
	e.do("GET", "/api/v1/library/tracks", s.AccessToken, nil).expect(http.StatusOK).JSON(&track)
	if len(track.Items) == 0 {
		t.Fatal("no tracks in the fixture library")
	}
	first := track.Items[0]

	out := e.alternatives(s.AccessToken, first.ID, "")
	if out.Track.ID != first.ID {
		t.Errorf("track = %d, want %d", out.Track.ID, first.ID)
	}
	if out.Query == "" {
		t.Error("query is empty; the user cannot see what was searched for")
	}
	// Title first, then artist — and deliberately not the album, because
	// pinning the search to the release stops a provider finding the better
	// copy that exists on a different one.
	if out.Query != first.Title+" "+first.Artist && out.Query != first.Title {
		t.Errorf("query = %q, want the title and artist of %q", out.Query, first.Title)
	}
	if out.Provider == "" {
		t.Error("the provider that answered is not named")
	}
}

func TestAlternativesUnknownTrack(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	e.do("GET", "/api/v1/library/tracks/999999/alternatives", s.AccessToken, nil).
		expect(http.StatusNotFound)
}

func TestAlternativesRequiresAuth(t *testing.T) {
	e := newEnv(t)
	e.do("GET", "/api/v1/library/tracks/1/alternatives", "", nil).expect(http.StatusUnauthorized)
}

func TestAlternativesRejectsAnUnknownProvider(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	// A client holding a stale provider list gets a plain parameter error and
	// re-reads /providers; it must not look like an outage.
	e.do("GET", fmt.Sprintf("/api/v1/library/tracks/%d/alternatives?provider=nope", e.trackIDs[0]),
		s.AccessToken, nil).expect(http.StatusBadRequest)
}

func TestAlternativesLimitIsBounded(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	out := e.alternatives(s.AccessToken, e.trackIDs[0], "?limit=9999")
	if len(out.Results) > 50 {
		t.Errorf("got %d results, want the limit capped at 50", len(out.Results))
	}
}

// Replacing: the request carries the track it displaces, and that track is
// checked at request time so a typo is an answer rather than a download that
// silently replaces nothing.
func TestReplacementRequestRecordsItsTarget(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// One of the albums the harness seeds into the fake provider.
	const ref = "provider:fake:album:a1"

	var created struct {
		ID              int64  `json:"id"`
		Status          string `json:"status"`
		ReplacesTrackID *int64 `json:"replaces_track_id"`
	}
	e.do("POST", "/api/v1/requests", s.AccessToken, map[string]any{
		"ref": ref, "replaces_track_id": e.trackIDs[0],
	}).expect(http.StatusCreated).JSON(&created)

	if created.ReplacesTrackID == nil || *created.ReplacesTrackID != e.trackIDs[0] {
		t.Errorf("replaces_track_id = %v, want %d", created.ReplacesTrackID, e.trackIDs[0])
	}

	// Visible on the list too, so a client can show a pending replacement as
	// such rather than as an unexplained duplicate request.
	var list struct {
		Items []struct {
			ID              int64  `json:"id"`
			ReplacesTrackID *int64 `json:"replaces_track_id"`
		} `json:"requests"`
	}
	e.do("GET", "/api/v1/requests", s.AccessToken, nil).expect(http.StatusOK).JSON(&list)
	found := false
	for _, r := range list.Items {
		if r.ID == created.ID {
			found = true
			if r.ReplacesTrackID == nil {
				t.Error("the listed request does not say what it replaces")
			}
		}
	}
	if !found {
		t.Error("the created request is not in the list")
	}
}

func TestReplacementRequestRejectsAnUnknownTarget(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// One of the albums the harness seeds into the fake provider.
	const ref = "provider:fake:album:a1"

	e.do("POST", "/api/v1/requests", s.AccessToken, map[string]any{
		"ref": ref, "replaces_track_id": 999999,
	}).expect(http.StatusNotFound)
}

// An ordinary request still works and is not a replacement.
func TestOrdinaryRequestReplacesNothing(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// One of the albums the harness seeds into the fake provider.
	const ref = "provider:fake:album:a1"

	var created struct {
		ReplacesTrackID *int64 `json:"replaces_track_id"`
	}
	e.do("POST", "/api/v1/requests", s.AccessToken, map[string]any{"ref": ref}).
		expect(http.StatusCreated).JSON(&created)
	if created.ReplacesTrackID != nil {
		t.Errorf("replaces_track_id = %v, want absent", *created.ReplacesTrackID)
	}
}
