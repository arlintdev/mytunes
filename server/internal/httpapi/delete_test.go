package httpapi_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// The endpoint contract for DELETE /library/tracks/{id} and
// /library/albums/{id}: 204, 404, 400, and an authentication requirement.
// What the delete *does* is covered against the library package, where the
// filesystem and the cascade are; these are about the HTTP shape.

func TestDeleteTrackReturns204AndRemovesIt(t *testing.T) {
	e := newEnv(t)
	token := e.login(adminUser, testPassword).AccessToken

	id := e.trackIDs[0]
	e.do(http.MethodDelete, apiPath("/library/tracks/%d", id), token, nil).expect(http.StatusNoContent)

	// Gone from the library as the app sees it.
	e.do(http.MethodGet, apiPath("/tracks/%d/stream", id), token, nil).expect(http.StatusNotFound)

	var listed struct {
		Items []struct {
			ID int64 `json:"id"`
		} `json:"items"`
		Total int `json:"total"`
	}
	e.do(http.MethodGet, apiPath("/library/tracks?limit=200"), token, nil).
		expect(http.StatusOK).JSON(&listed)
	for _, it := range listed.Items {
		if it.ID == id {
			t.Fatalf("track %d is still listed after a 204", id)
		}
	}
}

// A second delete of the same id is a 404, not a 204: the contract's `not_found`
// is what tells a client its list is stale.
func TestDeleteTrackTwiceIsNotFound(t *testing.T) {
	e := newEnv(t)
	token := e.login(adminUser, testPassword).AccessToken

	id := e.trackIDs[0]
	e.do(http.MethodDelete, apiPath("/library/tracks/%d", id), token, nil).expect(http.StatusNoContent)
	e.do(http.MethodDelete, apiPath("/library/tracks/%d", id), token, nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestDeleteUnknownIDsAreNotFound(t *testing.T) {
	e := newEnv(t)
	token := e.login(adminUser, testPassword).AccessToken

	e.do(http.MethodDelete, apiPath("/library/tracks/987654"), token, nil).
		expectError(http.StatusNotFound, "not_found")
	e.do(http.MethodDelete, apiPath("/library/albums/987654"), token, nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestDeleteRejectsAnIDThatIsNotAPositiveInteger(t *testing.T) {
	e := newEnv(t)
	token := e.login(adminUser, testPassword).AccessToken

	for _, id := range []string{"abc", "0", "-3"} {
		e.do(http.MethodDelete, apiPath("/library/tracks/%s", id), token, nil).
			expectError(http.StatusBadRequest, "bad_request")
	}
	// An empty segment does not match the route at all, so it is a no-route
	// 404 rather than a parameter error. Asserted rather than left implicit:
	// it is the one input that does not reach the handler.
	e.do(http.MethodDelete, apiPath("/library/tracks/"), token, nil).
		expectError(http.StatusNotFound, "not_found")
}

func TestDeleteRequiresAuthentication(t *testing.T) {
	e := newEnv(t)

	e.do(http.MethodDelete, apiPath("/library/tracks/%d", e.trackIDs[0]), "", nil).
		expectError(http.StatusUnauthorized, "unauthorized")
	e.do(http.MethodDelete, apiPath("/library/albums/%d", e.albumID), "", nil).
		expectError(http.StatusUnauthorized, "unauthorized")

	// And nothing was touched.
	token := e.login(adminUser, testPassword).AccessToken
	e.do(http.MethodGet, apiPath("/library/albums/%d", e.albumID), token, nil).expect(http.StatusOK)
}

// Deleting is not admin-only. The library is the shared layer and a household
// server whose second account cannot tidy up is a worse product; what makes it
// safe is the trash and the confirmation, not a role check. This test exists so
// that decision is explicit rather than incidental.
func TestANonAdminMayDelete(t *testing.T) {
	e := newEnv(t)
	token := e.login(otherUser, otherUserPassword).AccessToken

	e.do(http.MethodDelete, apiPath("/library/tracks/%d", e.trackIDs[0]), token, nil).
		expect(http.StatusNoContent)
}

// Deleting an album takes its tracks with it, and the album itself stops
// existing as far as the API is concerned.
func TestDeleteAlbumReturns204AndTakesItsTracks(t *testing.T) {
	e := newEnv(t)
	token := e.login(adminUser, testPassword).AccessToken

	e.do(http.MethodDelete, apiPath("/library/albums/%d", e.albumID), token, nil).
		expect(http.StatusNoContent)

	e.do(http.MethodGet, apiPath("/library/albums/%d", e.albumID), token, nil).
		expectError(http.StatusNotFound, "not_found")
	for _, id := range e.trackIDs {
		e.do(http.MethodGet, apiPath("/tracks/%d/stream", id), token, nil).expect(http.StatusNotFound)
	}
}

// The audio must be in the trash, not unlinked. This is the whole safety
// property, asserted at the HTTP boundary as well as the library one.
func TestADeletedTrackIsInTheTrashAndNotInTheMusicRoot(t *testing.T) {
	e := newEnv(t)
	token := e.login(adminUser, testPassword).AccessToken

	path := e.trackPath(e.trackIDs[0])
	e.do(http.MethodDelete, apiPath("/library/tracks/%d", e.trackIDs[0]), token, nil).
		expect(http.StatusNoContent)

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the audio is still in the music root: %v", err)
	}
	if n := countFilesUnder(t, e.trashDir); n == 0 {
		t.Errorf("nothing was moved into %s: a delete must not unlink", e.trashDir)
	}
}

// /healthz is where the counts come from, so a delete has to be visible there
// too — the app reads it to decide whether the library is worth showing.
func TestHealthzCountsDropAfterADelete(t *testing.T) {
	e := newEnv(t)
	token := e.login(adminUser, testPassword).AccessToken

	type health struct {
		Library struct {
			Artists int `json:"artists"`
			Albums  int `json:"albums"`
			Tracks  int `json:"tracks"`
		} `json:"library"`
	}
	var before, after health
	e.do(http.MethodGet, apiPath("/healthz"), "", nil).expect(http.StatusOK).JSON(&before)

	e.do(http.MethodDelete, apiPath("/library/albums/%d", e.albumID), token, nil).
		expect(http.StatusNoContent)

	e.do(http.MethodGet, apiPath("/healthz"), "", nil).expect(http.StatusOK).JSON(&after)
	if after.Library.Tracks != before.Library.Tracks-2 {
		t.Errorf("tracks = %d, want %d", after.Library.Tracks, before.Library.Tracks-2)
	}
	if after.Library.Albums != before.Library.Albums-1 {
		t.Errorf("albums = %d, want %d", after.Library.Albums, before.Library.Albums-1)
	}
}

// An admin rescan is the operation most likely to undo a delete by accident,
// so it is the one worth asserting against through the API the app uses.
func TestAnAdminRescanDoesNotBringADeletedTrackBack(t *testing.T) {
	e := newEnv(t)
	token := e.login(adminUser, testPassword).AccessToken

	id := e.trackIDs[0]
	e.do(http.MethodDelete, apiPath("/library/tracks/%d", id), token, nil).expect(http.StatusNoContent)

	var scan struct {
		Result struct {
			Added   int `json:"added"`
			Removed int `json:"removed"`
		} `json:"result"`
	}
	e.do(http.MethodPost, apiPath("/admin/scan?wait=true"), token, nil).
		expect(http.StatusOK).JSON(&scan)
	if scan.Result.Added != 0 {
		t.Errorf("the rescan added %d track(s); a deleted track must stay deleted", scan.Result.Added)
	}
	e.do(http.MethodGet, apiPath("/tracks/%d/stream", id), token, nil).expect(http.StatusNotFound)
}

// --- helpers ----------------------------------------------------------------

func apiPath(format string, args ...any) string {
	return "/api/v1" + fmt.Sprintf(format, args...)
}

// trackPath reads a track's on-disk path, which the API deliberately never
// exposes — the filesystem layout is not part of the contract.
func (e *env) trackPath(id int64) string {
	e.t.Helper()
	var path string
	if err := e.store.DB().QueryRow(`SELECT path FROM tracks WHERE id = ?`, id).Scan(&path); err != nil {
		e.t.Fatalf("reading the path of track %d: %v", id, err)
	}
	return path
}

func countFilesUnder(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil //nolint:nilerr // a missing trash directory simply counts zero
		}
		n++
		return nil
	})
	return n
}
