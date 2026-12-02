package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
)

// playlistJSON is the Playlist object defined in §6.
type playlistJSON struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	TrackCount int    `json:"track_count"`
	DurationS  int    `json:"duration_s"`
	OwnerID    int64  `json:"owner_id"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

// playlistDetailJSON is the GET /playlists/{id} envelope from §6.
type playlistDetailJSON struct {
	Playlist playlistJSON `json:"playlist"`
	Tracks   []trackJSON  `json:"tracks"`
}

// createPlaylist makes a playlist and returns it.
//
// §6: POST returns a bare Playlist object, so this decodes one directly.
func (e *env) createPlaylist(token, name string) playlistJSON {
	e.t.Helper()
	resp := e.do("POST", "/api/v1/playlists", token, map[string]string{"name": name}).
		expect(http.StatusCreated)
	var pl playlistJSON
	resp.JSON(&pl)
	if pl.ID == 0 {
		e.t.Fatalf("the created playlist has no id: %+v", pl)
	}
	return pl
}

// playlistDetail fetches one playlist.
func (e *env) playlistDetail(token string, id int64) playlistDetailJSON {
	e.t.Helper()
	resp := e.do("GET", fmt.Sprintf("/api/v1/playlists/%d", id), token, nil).
		expect(http.StatusOK)
	var pl playlistDetailJSON
	resp.JSON(&pl)
	return pl
}

// playlistIDs fetches a playlist and returns its track ids in order.
func (e *env) playlistIDs(token string, id int64) []int64 {
	e.t.Helper()
	pl := e.playlistDetail(token, id)
	out := make([]int64, len(pl.Tracks))
	for i, tr := range pl.Tracks {
		out[i] = tr.ID
	}
	return out
}

func TestPlaylistCRUD(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// Empty to start with.
	resp := e.do("GET", "/api/v1/playlists", s.AccessToken, nil).expect(http.StatusOK)
	var list struct {
		Items []playlistJSON `json:"items"`
		Total int            `json:"total"`
	}
	resp.JSON(&list)
	if list.Total != 0 {
		t.Fatalf("total = %d, want 0", list.Total)
	}

	pl := e.createPlaylist(s.AccessToken, "Late Night")
	if pl.Name != "Late Night" {
		t.Errorf("name = %q", pl.Name)
	}
	if pl.TrackCount != 0 || pl.DurationS != 0 {
		t.Errorf("a new playlist reports %d tracks / %ds", pl.TrackCount, pl.DurationS)
	}
	if pl.CreatedAt == "" || pl.UpdatedAt == "" {
		t.Error("timestamps are missing")
	}
	// §6: the Playlist object carries owner_id.
	if pl.OwnerID != s.User.ID {
		t.Errorf("owner_id = %d, want %d", pl.OwnerID, s.User.ID)
	}

	// GET returns the detail envelope, with tracks as an empty array.
	detail := e.playlistDetail(s.AccessToken, pl.ID)
	if detail.Playlist.ID != pl.ID {
		t.Errorf("playlist.id = %d, want %d", detail.Playlist.ID, pl.ID)
	}
	if detail.Playlist.OwnerID != s.User.ID {
		t.Errorf("playlist.owner_id = %d, want %d", detail.Playlist.OwnerID, s.User.ID)
	}
	if detail.Tracks == nil {
		t.Error("tracks is null on a new playlist, want an empty array")
	}

	// It appears in the listing.
	resp = e.do("GET", "/api/v1/playlists", s.AccessToken, nil).expect(http.StatusOK)
	resp.JSON(&list)
	if list.Total != 1 || list.Items[0].ID != pl.ID {
		t.Errorf("listing = %+v", list.Items)
	}

	// Rename.
	// §6: PATCH returns the updated Playlist, bare.
	resp = e.do("PATCH", fmt.Sprintf("/api/v1/playlists/%d", pl.ID), s.AccessToken,
		map[string]string{"name": "Early Morning"}).expect(http.StatusOK)
	var renamed playlistJSON
	resp.JSON(&renamed)
	if renamed.Name != "Early Morning" {
		t.Errorf("name after PATCH = %q", renamed.Name)
	}
	if renamed.ID != pl.ID || renamed.OwnerID != s.User.ID {
		t.Errorf("PATCH returned %+v, want the same playlist", renamed)
	}

	// Delete.
	e.do("DELETE", fmt.Sprintf("/api/v1/playlists/%d", pl.ID), s.AccessToken, nil).
		expect(http.StatusNoContent)
	e.do("GET", fmt.Sprintf("/api/v1/playlists/%d", pl.ID), s.AccessToken, nil).
		expectError(http.StatusNotFound, "not_found")
	e.do("DELETE", fmt.Sprintf("/api/v1/playlists/%d", pl.ID), s.AccessToken, nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestPlaylistNameValidation(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	tests := []struct {
		name string
		body any
	}{
		{"missing name", map[string]string{}},
		{"empty name", map[string]string{"name": ""}},
		{"whitespace only", map[string]string{"name": "   "}},
		{"unknown field", map[string]any{"name": "ok", "colour": "blue"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			e.do("POST", "/api/v1/playlists", s.AccessToken, tc.body).
				expectError(http.StatusBadRequest, "bad_request")
		})
	}

	// Names are trimmed rather than rejected for stray whitespace.
	pl := e.createPlaylist(s.AccessToken, "  Trimmed  ")
	if pl.Name != "Trimmed" {
		t.Errorf("name = %q, want it trimmed", pl.Name)
	}
}

func TestPlaylistTrackOrdering(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// Gather four track ids from the whole library.
	resp := e.do("GET", "/api/v1/library/tracks", s.AccessToken, nil).expect(http.StatusOK)
	var all struct {
		Items []trackJSON `json:"items"`
	}
	resp.JSON(&all)
	if len(all.Items) < 4 {
		t.Fatalf("the fixture library has only %d tracks", len(all.Items))
	}
	ids := []int64{all.Items[0].ID, all.Items[1].ID, all.Items[2].ID, all.Items[3].ID}

	pl := e.createPlaylist(s.AccessToken, "Ordering")

	steps := []struct {
		name string
		body map[string]any
		want []int64
	}{
		{
			name: "append two tracks",
			body: map[string]any{"track_ids": []int64{ids[0], ids[1]}, "position": nil},
			want: []int64{ids[0], ids[1]},
		},
		{
			name: "append one more with an absent position",
			body: map[string]any{"track_ids": []int64{ids[2]}},
			want: []int64{ids[0], ids[1], ids[2]},
		},
		{
			name: "insert at the front",
			body: map[string]any{"track_ids": []int64{ids[3]}, "position": 0},
			want: []int64{ids[3], ids[0], ids[1], ids[2]},
		},
		{
			name: "insert in the middle",
			body: map[string]any{"track_ids": []int64{ids[0]}, "position": 2},
			want: []int64{ids[3], ids[0], ids[0], ids[1], ids[2]},
		},
	}

	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID),
				s.AccessToken, step.body).expect(http.StatusOK)

			// The response is the updated playlist, so the app needs no second
			// round trip.
			var got playlistDetailJSON
			resp.JSON(&got)
			gotIDs := make([]int64, len(got.Tracks))
			for i, tr := range got.Tracks {
				gotIDs[i] = tr.ID
			}
			if !equalInt64s(gotIDs, step.want) {
				t.Errorf("order = %v, want %v", gotIDs, step.want)
			}
			if got.Playlist.TrackCount != len(step.want) {
				t.Errorf("track_count = %d, want %d", got.Playlist.TrackCount, len(step.want))
			}
			// Every track must carry a usable stream_url.
			for _, tr := range got.Tracks {
				if tr.StreamURL == "" {
					t.Errorf("track %d has no stream_url", tr.ID)
				}
			}
		})
	}

	// §6: PUT /playlists/{id}/order is a full reorder.
	current := e.playlistIDs(s.AccessToken, pl.ID)
	reversed := make([]int64, len(current))
	for i := range current {
		reversed[i] = current[len(current)-1-i]
	}
	resp = e.do("PUT", fmt.Sprintf("/api/v1/playlists/%d/order", pl.ID), s.AccessToken,
		map[string]any{"track_ids": reversed}).expect(http.StatusOK)

	var reordered playlistDetailJSON
	resp.JSON(&reordered)
	gotIDs := make([]int64, len(reordered.Tracks))
	for i, tr := range reordered.Tracks {
		gotIDs[i] = tr.ID
	}
	if !equalInt64s(gotIDs, reversed) {
		t.Errorf("after reorder, order = %v, want %v", gotIDs, reversed)
	}
}

func TestPlaylistReorderRejectsNonPermutations(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	pl := e.createPlaylist(s.AccessToken, "P")

	ids := e.trackIDs
	e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), s.AccessToken,
		map[string]any{"track_ids": ids}).expect(http.StatusOK)

	bad := []struct {
		name  string
		order []int64
	}{
		{"missing a track", []int64{ids[0]}},
		{"an extra track", append(append([]int64{}, ids...), ids[0])},
		{"a track that is not a member", []int64{ids[0], 999999}},
		{"empty", []int64{}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			e.do("PUT", fmt.Sprintf("/api/v1/playlists/%d/order", pl.ID), s.AccessToken,
				map[string]any{"track_ids": tc.order}).
				expectError(http.StatusBadRequest, "bad_request")
		})
	}

	// The order is unchanged after every rejection.
	if got := e.playlistIDs(s.AccessToken, pl.ID); !equalInt64s(got, ids) {
		t.Errorf("a rejected reorder changed the playlist to %v, want %v", got, ids)
	}

	// A missing track_ids field is a 400, not a wipe.
	e.do("PUT", fmt.Sprintf("/api/v1/playlists/%d/order", pl.ID), s.AccessToken,
		map[string]any{}).expectError(http.StatusBadRequest, "bad_request")
}

func TestPlaylistRemoveTrack(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	pl := e.createPlaylist(s.AccessToken, "P")

	resp := e.do("GET", "/api/v1/library/tracks", s.AccessToken, nil).expect(http.StatusOK)
	var all struct {
		Items []trackJSON `json:"items"`
	}
	resp.JSON(&all)
	ids := []int64{all.Items[0].ID, all.Items[1].ID, all.Items[2].ID}

	e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), s.AccessToken,
		map[string]any{"track_ids": ids}).expect(http.StatusOK)

	e.do("DELETE", fmt.Sprintf("/api/v1/playlists/%d/tracks/%d", pl.ID, ids[1]),
		s.AccessToken, nil).expect(http.StatusNoContent)

	want := []int64{ids[0], ids[2]}
	if got := e.playlistIDs(s.AccessToken, pl.ID); !equalInt64s(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}

	// Removing it again is a 404: it is no longer a member.
	e.do("DELETE", fmt.Sprintf("/api/v1/playlists/%d/tracks/%d", pl.ID, ids[1]),
		s.AccessToken, nil).expectError(http.StatusNotFound, "not_found")
}

func TestPlaylistAddTrackValidation(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	pl := e.createPlaylist(s.AccessToken, "P")
	path := fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID)

	tests := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{"missing track_ids", map[string]any{}, http.StatusBadRequest, "bad_request"},
		{"empty track_ids", map[string]any{"track_ids": []int64{}}, http.StatusBadRequest, "bad_request"},
		{"zero id", map[string]any{"track_ids": []int64{0}}, http.StatusBadRequest, "bad_request"},
		{"negative id", map[string]any{"track_ids": []int64{-1}}, http.StatusBadRequest, "bad_request"},
		{"negative position", map[string]any{"track_ids": []int64{1}, "position": -1}, http.StatusBadRequest, "bad_request"},
		{"unknown track", map[string]any{"track_ids": []int64{999999}}, http.StatusNotFound, "not_found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			e.do("POST", path, s.AccessToken, tc.body).expectError(tc.status, tc.code)
		})
	}
}

func TestPlaylistsAreIsolatedBetweenUsers(t *testing.T) {
	e := newEnv(t)
	austin := e.admin()
	bob := e.login(otherUser, otherUserPassword)

	pl := e.createPlaylist(austin.AccessToken, "Austin's")

	// Bob sees nothing.
	resp := e.do("GET", "/api/v1/playlists", bob.AccessToken, nil).expect(http.StatusOK)
	var list struct {
		Items []playlistJSON `json:"items"`
		Total int            `json:"total"`
	}
	resp.JSON(&list)
	if list.Total != 0 {
		t.Errorf("bob sees %d playlists, want 0", list.Total)
	}

	// And every operation on it is a 404 for him: not forbidden, because that
	// would confirm the id exists.
	id := pl.ID
	ops := []struct {
		method string
		path   string
		body   any
	}{
		{"GET", fmt.Sprintf("/api/v1/playlists/%d", id), nil},
		{"PATCH", fmt.Sprintf("/api/v1/playlists/%d", id), map[string]string{"name": "Bob's"}},
		{"DELETE", fmt.Sprintf("/api/v1/playlists/%d", id), nil},
		{"POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", id), map[string]any{"track_ids": e.trackIDs}},
		{"PUT", fmt.Sprintf("/api/v1/playlists/%d/order", id), map[string]any{"track_ids": e.trackIDs}},
		{"DELETE", fmt.Sprintf("/api/v1/playlists/%d/tracks/%d", id, e.trackIDs[0]), nil},
	}
	for _, op := range ops {
		t.Run(op.method+" "+op.path, func(t *testing.T) {
			e := e.sub(t)
			e.do(op.method, op.path, bob.AccessToken, op.body).
				expectError(http.StatusNotFound, "not_found")
		})
	}

	// Austin's playlist is untouched.
	e.do("GET", fmt.Sprintf("/api/v1/playlists/%d", id), austin.AccessToken, nil).
		expect(http.StatusOK)
}

func TestPlaylistDurationReflectsItsTracks(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	pl := e.createPlaylist(s.AccessToken, "P")

	// The two In Rainbows tracks: 238s and 242s.
	resp := e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), s.AccessToken,
		map[string]any{"track_ids": e.trackIDs}).expect(http.StatusOK)

	var got playlistDetailJSON
	resp.JSON(&got)
	if got.Playlist.DurationS != 238+242 {
		t.Errorf("duration_s = %d, want %d", got.Playlist.DurationS, 238+242)
	}
}

func TestPlaylistPathValidation(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	for _, id := range []string{"0", "-1", "abc"} {
		t.Run("id="+id, func(t *testing.T) {
			e := e.sub(t)
			e.do("GET", "/api/v1/playlists/"+id, s.AccessToken, nil).
				expectError(http.StatusBadRequest, "bad_request")
		})
	}
	e.do("GET", "/api/v1/playlists/999999", s.AccessToken, nil).
		expectError(http.StatusNotFound, "not_found")
}

func equalInt64s(a, b []int64) bool {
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
