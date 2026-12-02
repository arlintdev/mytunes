package httpapi_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/store"
)

// Family accounts, end to end.
//
// The most important test in this file is TestChildSeesOnlyWhatIsShared: it
// walks every endpoint that returns library content as a child and checks the
// child sees exactly what was shared and nothing else. A visibility bug is
// silent by nature — a child seeing the whole library looks, from the child's
// side, exactly like a child seeing theirs — so the only way to know it holds
// is to go looking through every door.

const kidPassword = "kid-password-1"

type account struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	IsAdmin  bool   `json:"is_admin"`
}

func (e *env) createAccount(admin session, body map[string]any) account {
	e.t.Helper()
	var a account
	e.do("POST", "/api/v1/admin/users", admin.AccessToken, body).expect(http.StatusCreated).JSON(&a)
	return a
}

func (e *env) share(admin session, userID int64, kind string, id int64) {
	e.t.Helper()
	e.do("POST", fmt.Sprintf("/api/v1/admin/users/%d/shares", userID), admin.AccessToken,
		map[string]any{"kind": kind, "id": id}).expect(http.StatusNoContent)
}

// fixtureIDs finds the fixture library's albums and tracks by name.
type fixtureIDs struct {
	inRainbows, kidA, drukqs int64
	radiohead, aphex         int64
	step, bodysnatchers      int64
	everything, jynweythek   int64
}

func (e *env) fixture() fixtureIDs {
	e.t.Helper()
	ctx := e.srvCtx()
	var f fixtureIDs
	tracks, _, err := e.store.ListTracks(ctx, 0, store.TrackFilter{}, store.Page{Limit: 100})
	if err != nil {
		e.t.Fatalf("ListTracks: %v", err)
	}
	for _, t := range tracks {
		switch t.Title {
		case "15 Step":
			f.step, f.inRainbows = t.ID, t.AlbumID
		case "Bodysnatchers":
			f.bodysnatchers = t.ID
		case "Everything In Its Right Place":
			f.everything, f.kidA = t.ID, t.AlbumID
		case "Jynweythek":
			f.jynweythek, f.drukqs = t.ID, t.AlbumID
		}
	}
	artists, _, err := e.store.ListArtists(ctx, 0, store.Page{Limit: 100})
	if err != nil {
		e.t.Fatalf("ListArtists: %v", err)
	}
	for _, a := range artists {
		switch a.Name {
		case "Radiohead":
			f.radiohead = a.ID
		case "Aphex Twin":
			f.aphex = a.ID
		}
	}
	if f.step == 0 || f.everything == 0 || f.jynweythek == 0 || f.radiohead == 0 || f.aphex == 0 {
		e.t.Fatalf("fixture library is not what this test expects: %+v", f)
	}
	return f
}

func titles(e *env, token, path string) []string {
	e.t.Helper()
	var body struct {
		Items []struct {
			Title string `json:"title"`
			Name  string `json:"name"`
		} `json:"items"`
	}
	e.do("GET", path, token, nil).expect(http.StatusOK).JSON(&body)
	out := []string{}
	for _, it := range body.Items {
		if it.Title != "" {
			out = append(out, it.Title)
		} else {
			out = append(out, it.Name)
		}
	}
	return out
}

func TestChildSeesOnlyWhatIsShared(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	f := e.fixture()

	kid := e.createAccount(admin, map[string]any{
		"username": "kiddo", "display_name": "Kiddo", "password": kidPassword, "role": "child",
	})
	if kid.Role != "child" {
		t.Fatalf("role = %q, want child", kid.Role)
	}
	e.share(admin, kid.ID, "album", f.kidA)
	k := e.login("kiddo", kidPassword)
	tok := k.AccessToken

	t.Run("lists", func(t *testing.T) {
		s := e.sub(t)
		if got := titles(s, tok, "/api/v1/library/tracks"); len(got) != 1 || got[0] != "Everything In Its Right Place" {
			t.Errorf("tracks = %v, want only the shared album's track", got)
		}
		if got := titles(s, tok, "/api/v1/library/albums"); len(got) != 1 || got[0] != "Kid A" {
			t.Errorf("albums = %v, want only Kid A", got)
		}
		if got := titles(s, tok, "/api/v1/library/artists"); len(got) != 1 || got[0] != "Radiohead" {
			t.Errorf("artists = %v, want only Radiohead", got)
		}
		// Searching the library is a list too, and the obvious way to probe.
		if got := titles(s, tok, "/api/v1/library/tracks?q=Step"); len(got) != 0 {
			t.Errorf("library search for an unshared title found %v", got)
		}
	})

	t.Run("counts are of what the child can see", func(t *testing.T) {
		var a struct {
			Artist struct {
				AlbumCount int `json:"album_count"`
				TrackCount int `json:"track_count"`
			} `json:"artist"`
			Albums []struct {
				Title string `json:"title"`
			} `json:"albums"`
		}
		e.sub(t).do("GET", fmt.Sprintf("/api/v1/library/artists/%d", f.radiohead), tok, nil).
			expect(http.StatusOK).JSON(&a)
		if a.Artist.AlbumCount != 1 || a.Artist.TrackCount != 1 {
			t.Errorf("radiohead counts = %d albums / %d tracks, want 1/1",
				a.Artist.AlbumCount, a.Artist.TrackCount)
		}
		if len(a.Albums) != 1 || a.Albums[0].Title != "Kid A" {
			t.Errorf("radiohead's albums = %+v, want only Kid A", a.Albums)
		}
	})

	t.Run("unshared things are 404 by id, not 403", func(t *testing.T) {
		s := e.sub(t)
		// 404 rather than 403 so ids cannot be used to learn what exists.
		for _, path := range []string{
			fmt.Sprintf("/api/v1/library/albums/%d", f.inRainbows),
			fmt.Sprintf("/api/v1/library/albums/%d", f.drukqs),
			fmt.Sprintf("/api/v1/library/artists/%d", f.aphex),
			fmt.Sprintf("/api/v1/albums/%d/art", f.inRainbows),
			fmt.Sprintf("/api/v1/artists/%d/art", f.aphex),
			fmt.Sprintf("/api/v1/tracks/%d/stream", f.step),
		} {
			s.do("GET", path, tok, nil).expect(http.StatusNotFound)
		}
	})

	t.Run("cannot act on unshared tracks", func(t *testing.T) {
		s := e.sub(t)
		s.do("PUT", fmt.Sprintf("/api/v1/tracks/%d/favorite", f.step), tok,
			map[string]any{"favorite": true}).expect(http.StatusNotFound)
		s.do("POST", "/api/v1/history", tok,
			map[string]any{"track_id": f.step, "ms_played": 1000}).expect(http.StatusNotFound)

		var pl struct {
			ID int64 `json:"id"`
		}
		s.do("POST", "/api/v1/playlists", tok, map[string]any{"name": "Mine"}).
			expect(http.StatusCreated).JSON(&pl)
		s.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), tok,
			map[string]any{"track_ids": []int64{f.step}}).expect(http.StatusNotFound)
		s.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), tok,
			map[string]any{"track_ids": []int64{f.everything}}).expect(http.StatusOK)
	})

	t.Run("the shared track can be played", func(t *testing.T) {
		e.sub(t).do("GET", fmt.Sprintf("/api/v1/tracks/%d/stream", f.everything), tok, nil).
			expect(http.StatusOK)
	})

	t.Run("no provider capabilities", func(t *testing.T) {
		s := e.sub(t)
		var p struct {
			Providers []any `json:"providers"`
		}
		s.do("GET", "/api/v1/providers", tok, nil).expect(http.StatusOK).JSON(&p)
		if len(p.Providers) != 0 {
			t.Errorf("a child was offered %d providers", len(p.Providers))
		}
		s.do("GET", "/api/v1/search?q=radiohead", tok, nil).expectError(http.StatusForbidden, "forbidden")
		s.do("POST", "/api/v1/requests", tok, map[string]any{"ref": "provider:fake:album:a1"}).
			expectError(http.StatusForbidden, "forbidden")
		s.do("DELETE", fmt.Sprintf("/api/v1/library/tracks/%d", f.everything), tok, nil).
			expectError(http.StatusForbidden, "forbidden")
		s.do("DELETE", fmt.Sprintf("/api/v1/library/albums/%d", f.kidA), tok, nil).
			expectError(http.StatusForbidden, "forbidden")
		s.do("GET", fmt.Sprintf("/api/v1/library/tracks/%d/alternatives", f.everything), tok, nil).
			expectError(http.StatusForbidden, "forbidden")
	})

	t.Run("not an admin", func(t *testing.T) {
		e.sub(t).do("GET", "/api/v1/admin/users", tok, nil).expect(http.StatusForbidden)
	})

	t.Run("unsharing takes it away, playlists included", func(t *testing.T) {
		s := e.sub(t)
		s.do("DELETE", fmt.Sprintf("/api/v1/admin/users/%d/shares/album/%d", kid.ID, f.kidA),
			admin.AccessToken, nil).expect(http.StatusNoContent)
		if got := titles(s, tok, "/api/v1/library/tracks"); len(got) != 0 {
			t.Errorf("tracks after unsharing = %v, want none", got)
		}
		var lists struct {
			Items []struct {
				TrackCount int `json:"track_count"`
			} `json:"items"`
		}
		s.do("GET", "/api/v1/playlists", tok, nil).expect(http.StatusOK).JSON(&lists)
		for _, pl := range lists.Items {
			if pl.TrackCount != 0 {
				t.Errorf("the child's own playlist still counts %d unshared tracks", pl.TrackCount)
			}
		}
	})
}

// A playlist shared with a child is how a parent hands over "car songs": the
// child sees the playlist, plays what is in it, and nothing else from those
// albums — and cannot change it.
func TestSharedPlaylistIsReadOnlyAndScopesVisibility(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	f := e.fixture()

	var pl struct {
		ID int64 `json:"id"`
	}
	e.do("POST", "/api/v1/playlists", admin.AccessToken, map[string]any{"name": "Car Songs"}).
		expect(http.StatusCreated).JSON(&pl)
	e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), admin.AccessToken,
		map[string]any{"track_ids": []int64{f.step}}).expect(http.StatusOK)

	kid := e.createAccount(admin, map[string]any{
		"username": "kiddo", "password": kidPassword, "role": "child",
	})
	e.share(admin, kid.ID, "playlist", pl.ID)
	tok := e.login("kiddo", kidPassword).AccessToken

	var lists struct {
		Items []struct {
			ID     int64  `json:"id"`
			Name   string `json:"name"`
			Shared bool   `json:"shared"`
		} `json:"items"`
	}
	e.do("GET", "/api/v1/playlists", tok, nil).expect(http.StatusOK).JSON(&lists)
	if len(lists.Items) != 1 || lists.Items[0].Name != "Car Songs" || !lists.Items[0].Shared {
		t.Fatalf("playlists = %+v, want the shared Car Songs marked shared", lists.Items)
	}

	if got := titles(e, tok, "/api/v1/library/tracks"); len(got) != 1 || got[0] != "15 Step" {
		t.Errorf("tracks = %v, want only the playlist's track — not the rest of its album", got)
	}
	e.do("GET", fmt.Sprintf("/api/v1/tracks/%d/stream", f.step), tok, nil).expect(http.StatusOK)
	e.do("GET", fmt.Sprintf("/api/v1/tracks/%d/stream", f.bodysnatchers), tok, nil).expect(http.StatusNotFound)

	// Read-only for them: every mutation is a 404, as for anyone else's.
	e.do("PATCH", fmt.Sprintf("/api/v1/playlists/%d", pl.ID), tok,
		map[string]any{"name": "Mine now"}).expect(http.StatusNotFound)
	e.do("DELETE", fmt.Sprintf("/api/v1/playlists/%d", pl.ID), tok, nil).expect(http.StatusNotFound)
	e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), tok,
		map[string]any{"track_ids": []int64{f.step}}).expect(http.StatusNotFound)

	// Adding to the shared playlist later reaches the child at once.
	e.do("POST", fmt.Sprintf("/api/v1/playlists/%d/tracks", pl.ID), admin.AccessToken,
		map[string]any{"track_ids": []int64{f.jynweythek}}).expect(http.StatusOK)
	if got := titles(e, tok, "/api/v1/library/tracks"); len(got) != 2 {
		t.Errorf("tracks after the admin added one = %v, want 2", got)
	}
}

// Role is read from the database on every request, so changing it changes
// what the same access token can see on the very next call — no sign-out, no
// waiting for the token to expire.
func TestRoleChangeIsImmediate(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()

	kid := e.createAccount(admin, map[string]any{
		"username": "kiddo", "password": kidPassword, "role": "child",
	})
	tok := e.login("kiddo", kidPassword).AccessToken
	if got := titles(e, tok, "/api/v1/library/tracks"); len(got) != 0 {
		t.Fatalf("a new child sees %v, want nothing", got)
	}

	e.do("PATCH", fmt.Sprintf("/api/v1/admin/users/%d", kid.ID), admin.AccessToken,
		map[string]any{"role": "member"}).expect(http.StatusOK)
	if got := titles(e, tok, "/api/v1/library/tracks"); len(got) != 4 {
		t.Errorf("after becoming a member the same token sees %d tracks, want all 4", len(got))
	}

	e.do("PATCH", fmt.Sprintf("/api/v1/admin/users/%d", kid.ID), admin.AccessToken,
		map[string]any{"role": "child"}).expect(http.StatusOK)
	if got := titles(e, tok, "/api/v1/library/tracks"); len(got) != 0 {
		t.Errorf("after becoming a child again the same token sees %v, want nothing", got)
	}
}

func TestDeletedAccountIsSignedOutAtOnce(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	kid := e.createAccount(admin, map[string]any{
		"username": "kiddo", "password": kidPassword, "role": "child",
	})
	tok := e.login("kiddo", kidPassword).AccessToken
	e.do("GET", "/api/v1/me", tok, nil).expect(http.StatusOK)

	e.do("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", kid.ID), admin.AccessToken, nil).
		expect(http.StatusNoContent)
	// Not "when the access token expires in up to an hour": now.
	e.do("GET", "/api/v1/me", tok, nil).expect(http.StatusUnauthorized)
}

func TestAccountManagement(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()

	t.Run("list includes roles", func(t *testing.T) {
		var out struct {
			Accounts []struct {
				Username    string `json:"username"`
				Role        string `json:"role"`
				HasPassword bool   `json:"has_password"`
			} `json:"accounts"`
		}
		e.sub(t).do("GET", "/api/v1/admin/users", admin.AccessToken, nil).expect(http.StatusOK).JSON(&out)
		if len(out.Accounts) < 2 || out.Accounts[0].Role != "admin" {
			t.Errorf("accounts = %+v, want admins first", out.Accounts)
		}
	})

	t.Run("validation", func(t *testing.T) {
		s := e.sub(t)
		for name, body := range map[string]map[string]any{
			"bad username":   {"username": "a b", "password": kidPassword},
			"short password": {"username": "shorty", "password": "short"},
			"bad role":       {"username": "roley", "password": kidPassword, "role": "overlord"},
			"no way in":      {"username": "nopass"},
			"bad email":      {"username": "emaily", "password": kidPassword, "email": "nope"},
		} {
			s.do("POST", "/api/v1/admin/users", admin.AccessToken, body).expect(http.StatusBadRequest)
			_ = name
		}
	})

	t.Run("duplicates", func(t *testing.T) {
		s := e.sub(t)
		s.createAccount(admin, map[string]any{"username": "dupe", "password": kidPassword, "email": "d@example.test"})
		s.do("POST", "/api/v1/admin/users", admin.AccessToken,
			map[string]any{"username": "DUPE", "password": kidPassword}).expect(http.StatusConflict)
		s.do("POST", "/api/v1/admin/users", admin.AccessToken,
			map[string]any{"username": "other", "password": kidPassword, "email": "D@example.test"}).
			expect(http.StatusConflict)
	})

	t.Run("the last admin cannot be removed", func(t *testing.T) {
		s := e.sub(t)
		// Only one admin exists in the harness.
		s.do("PATCH", fmt.Sprintf("/api/v1/admin/users/%d", admin.User.ID), admin.AccessToken,
			map[string]any{"role": "member"}).expect(http.StatusConflict)
		s.do("DELETE", fmt.Sprintf("/api/v1/admin/users/%d", admin.User.ID), admin.AccessToken, nil).
			expect(http.StatusBadRequest) // yourself
	})

	t.Run("a second admin can be demoted", func(t *testing.T) {
		s := e.sub(t)
		second := s.createAccount(admin, map[string]any{"username": "second", "password": kidPassword, "role": "admin"})
		s.do("PATCH", fmt.Sprintf("/api/v1/admin/users/%d", second.ID), admin.AccessToken,
			map[string]any{"role": "member"}).expect(http.StatusOK)
	})

	t.Run("members cannot manage accounts", func(t *testing.T) {
		bob := e.login(otherUser, otherUserPassword)
		e.sub(t).do("POST", "/api/v1/admin/users", bob.AccessToken,
			map[string]any{"username": "sneaky", "password": kidPassword, "role": "admin"}).
			expect(http.StatusForbidden)
	})

	t.Run("password reset signs the account out", func(t *testing.T) {
		s := e.sub(t)
		reset := s.createAccount(admin, map[string]any{"username": "resetme", "password": kidPassword})
		old := s.login("resetme", kidPassword)
		s.do("PATCH", fmt.Sprintf("/api/v1/admin/users/%d", reset.ID), admin.AccessToken,
			map[string]any{"password": "a-brand-new-password"}).expect(http.StatusOK)
		s.do("POST", "/api/v1/auth/refresh", "", map[string]any{"refresh_token": old.RefreshToken}).
			expect(http.StatusUnauthorized)
		s.login("resetme", "a-brand-new-password")
	})

	t.Run("albums are only shared with children", func(t *testing.T) {
		bobID := e.login(otherUser, otherUserPassword).User.ID
		f := e.fixture()
		// An adult already sees everything; sharing an album with one would
		// succeed and change nothing, which reads as a bug.
		e.sub(t).do("POST", fmt.Sprintf("/api/v1/admin/users/%d/shares", bobID), admin.AccessToken,
			map[string]any{"kind": "album", "id": f.kidA}).expect(http.StatusBadRequest)
	})
}

func TestShareListAndSharedWith(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	f := e.fixture()
	kid := e.createAccount(admin, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})

	e.share(admin, kid.ID, "album", f.kidA)
	e.share(admin, kid.ID, "track", f.jynweythek)
	e.share(admin, kid.ID, "album", f.kidA) // idempotent

	var list struct {
		Shares []struct {
			Kind     string `json:"kind"`
			ID       int64  `json:"id"`
			Title    string `json:"title"`
			Subtitle string `json:"subtitle"`
		} `json:"shares"`
	}
	e.do("GET", fmt.Sprintf("/api/v1/admin/users/%d/shares", kid.ID), admin.AccessToken, nil).
		expect(http.StatusOK).JSON(&list)
	if len(list.Shares) != 2 {
		t.Fatalf("shares = %+v, want 2 (sharing twice is a no-op)", list.Shares)
	}
	for _, sh := range list.Shares {
		if sh.Title == "" {
			t.Errorf("share %+v has no title for the admin's list", sh)
		}
	}

	var who struct {
		UserIDs []int64 `json:"user_ids"`
	}
	e.do("GET", fmt.Sprintf("/api/v1/admin/shares?kind=album&id=%d", f.kidA), admin.AccessToken, nil).
		expect(http.StatusOK).JSON(&who)
	if len(who.UserIDs) != 1 || who.UserIDs[0] != kid.ID {
		t.Errorf("shared with = %v, want [%d]", who.UserIDs, kid.ID)
	}

	e.do("DELETE", fmt.Sprintf("/api/v1/admin/users/%d/shares/album/%d", kid.ID, f.inRainbows),
		admin.AccessToken, nil).expect(http.StatusNotFound)
	e.do("POST", fmt.Sprintf("/api/v1/admin/users/%d/shares", kid.ID), admin.AccessToken,
		map[string]any{"kind": "album", "id": 999999}).expect(http.StatusNotFound)
}

func TestMeReportsRole(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	e.createAccount(admin, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})
	var me struct {
		Role    string `json:"role"`
		IsAdmin bool   `json:"is_admin"`
	}
	e.do("GET", "/api/v1/me", e.login("kiddo", kidPassword).AccessToken, nil).expect(http.StatusOK).JSON(&me)
	if me.Role != "child" || me.IsAdmin {
		t.Errorf("me = %+v, want role child, not admin", me)
	}
	e.do("GET", "/api/v1/me", admin.AccessToken, nil).expect(http.StatusOK).JSON(&me)
	if me.Role != "admin" || !me.IsAdmin {
		t.Errorf("admin me = %+v", me)
	}
}

// Deleting your own account: a member can, and it takes their sign-in with it;
// a child cannot; the only admin cannot.
func TestDeleteOwnAccount(t *testing.T) {
	e := newEnv(t)
	admin := e.admin()
	e.createAccount(admin, map[string]any{"username": "member", "password": kidPassword, "role": "member"})
	e.createAccount(admin, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})

	// The only admin would leave the server unmanageable.
	e.do("DELETE", "/api/v1/me", admin.AccessToken, nil).expect(http.StatusConflict)

	// A child's account is the admin's to manage.
	kid := e.login("kiddo", kidPassword)
	e.do("DELETE", "/api/v1/me", kid.AccessToken, nil).expect(http.StatusForbidden)

	member := e.login("member", kidPassword)
	e.do("POST", "/api/v1/playlists", member.AccessToken, map[string]any{"name": "Mine"}).
		expect(http.StatusCreated)
	e.do("DELETE", "/api/v1/me", member.AccessToken, nil).expect(http.StatusNoContent)

	// Gone: the token no longer works and the password no longer signs in.
	e.do("GET", "/api/v1/me", member.AccessToken, nil).expect(http.StatusUnauthorized)
	e.do("POST", "/api/v1/auth/login", "", map[string]any{"username": "member", "password": kidPassword}).
		expect(http.StatusUnauthorized)
}
