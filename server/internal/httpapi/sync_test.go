package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"
)

type syncState struct {
	Library   string `json:"library"`
	Playlists string `json:"playlists"`
	Favorites string `json:"favorites"`
	Requests  string `json:"requests"`
}

func (e *env) syncState(token string) syncState {
	e.t.Helper()
	var s syncState
	e.do("GET", "/api/v1/sync", token, nil).expect(http.StatusOK).JSON(&s)
	return s
}

// Each change moves exactly the area it belongs to, and nothing moves when
// nothing changed — a fingerprint that drifted on its own would reload every
// list every 15 seconds, and one that missed a change is the bug this fixes.
func TestSyncFingerprints(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	tok := admin.AccessToken
	f := e.fixture()

	before := e.syncState(tok)
	if again := e.syncState(tok); again != before {
		t.Fatalf("fingerprint moved with nothing changing: %+v → %+v", before, again)
	}

	var pl struct {
		ID int64 `json:"id"`
	}
	e.do("POST", "/api/v1/playlists", tok, map[string]any{"name": "Road Trip"}).
		expect(http.StatusCreated).JSON(&pl)
	afterCreate := e.syncState(tok)
	if afterCreate.Playlists == before.Playlists {
		t.Error("creating a playlist did not change the playlists fingerprint")
	}
	if afterCreate.Library != before.Library || afterCreate.Favorites != before.Favorites {
		t.Error("creating a playlist moved unrelated fingerprints")
	}

	e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), tok,
		map[string]any{"track_ids": []int64{f.step}}).expect(http.StatusOK)
	afterAdd := e.syncState(tok)
	if afterAdd.Playlists == afterCreate.Playlists {
		t.Error("adding a track to a playlist did not change the fingerprint")
	}

	e.do("PUT", fmt.Sprintf("/api/v1/tracks/%d/favorite", f.step), tok,
		map[string]any{"favorite": true}).expect(http.StatusNoContent)
	afterFav := e.syncState(tok)
	if afterFav.Favorites == afterAdd.Favorites {
		t.Error("favouriting did not change the favourites fingerprint")
	}

	e.do("POST", "/api/v1/requests", tok, map[string]any{"ref": "provider:fake:album:a1"}).
		expect(http.StatusCreated)
	if e.syncState(tok).Requests == afterFav.Requests {
		t.Error("requesting did not change the requests fingerprint")
	}

	e.do("DELETE", fmt.Sprintf("/api/v1/library/tracks/%d", f.jynweythek), tok, nil).
		expect(http.StatusNoContent)
	if e.syncState(tok).Library == afterFav.Library {
		t.Error("deleting a track did not change the library fingerprint")
	}
}

// A child's library fingerprint is of what they can see, so sharing music with
// them is a change their app is told about.
func TestSyncFollowsSharing(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	f := e.fixture()
	kid := e.createAccount(admin, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})
	tok := e.login("kiddo", kidPassword).AccessToken

	before := e.syncState(tok)
	e.share(admin, kid.ID, "album", f.kidA)
	if e.syncState(tok).Library == before.Library {
		t.Error("sharing an album with a child did not change their library fingerprint")
	}
	// Another account's playlist edits are not this account's change.
	same := e.syncState(tok)
	e.do("POST", "/api/v1/playlists", admin.AccessToken, map[string]any{"name": "Admin's"}).
		expect(http.StatusCreated)
	if e.syncState(tok).Playlists != same.Playlists {
		t.Error("someone else's playlist changed this account's fingerprint")
	}
}
