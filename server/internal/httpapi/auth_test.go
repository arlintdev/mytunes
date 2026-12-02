package httpapi_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/auth"
)

func TestLoginSuccess(t *testing.T) {
	e := newEnv(t)

	resp := e.do("POST", "/api/v1/auth/login", "", map[string]string{
		"username": adminUser, "password": testPassword,
	}).expect(http.StatusOK)

	var s session
	resp.JSON(&s)

	// §2 as amended by §10.11: a one-hour access token.
	if s.ExpiresIn != 3600 {
		t.Errorf("expires_in = %d, want 3600", s.ExpiresIn)
	}
	// §2: refresh tokens are opaque random 32 bytes.
	if len(s.RefreshToken) != auth.RefreshTokenBytes*2 {
		t.Errorf("refresh_token length = %d, want %d hex characters",
			len(s.RefreshToken), auth.RefreshTokenBytes*2)
	}
	if s.User.Username != adminUser || !s.User.IsAdmin || s.User.ID == 0 {
		t.Errorf("user = %+v", s.User)
	}
	if s.User.DisplayName != "Austin" {
		t.Errorf("display_name = %q, want Austin", s.User.DisplayName)
	}
	// §2: the password hash must never be returned.
	if strings.Contains(string(resp.Body), "$2a$") ||
		strings.Contains(strings.ToLower(string(resp.Body)), "password_hash") {
		t.Errorf("the login response leaks password material: %s", truncate(resp.Body))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestLoginIsCaseInsensitiveOnUsername(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/api/v1/auth/login", "", map[string]string{
		"username": "AUSTIN", "password": testPassword,
	}).expect(http.StatusOK)
}

func TestLoginFailures(t *testing.T) {
	e := newEnv(t)

	tests := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{
			name:   "wrong password",
			body:   map[string]string{"username": adminUser, "password": "nope"},
			status: http.StatusUnauthorized,
			code:   "unauthorized",
		},
		{
			name:   "unknown user",
			body:   map[string]string{"username": "nobody", "password": testPassword},
			status: http.StatusUnauthorized,
			code:   "unauthorized",
		},
		{
			name:   "missing password",
			body:   map[string]string{"username": adminUser},
			status: http.StatusBadRequest,
			code:   "bad_request",
		},
		{
			name:   "missing username",
			body:   map[string]string{"password": testPassword},
			status: http.StatusBadRequest,
			code:   "bad_request",
		},
		{
			name:   "empty body",
			body:   map[string]string{},
			status: http.StatusBadRequest,
			code:   "bad_request",
		},
		{
			name:   "malformed JSON",
			body:   "{not json",
			status: http.StatusBadRequest,
			code:   "bad_request",
		},
		{
			name:   "unknown field",
			body:   map[string]string{"username": adminUser, "password": testPassword, "admin": "yes"},
			status: http.StatusBadRequest,
			code:   "bad_request",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// A fresh env per case so the rate limiter does not interfere.
			env := newEnv(t)
			env.do("POST", "/api/v1/auth/login", "", tc.body).expectError(tc.status, tc.code)
		})
	}
	_ = e
}

func TestLoginDoesNotRevealWhetherAUsernameExists(t *testing.T) {
	e := newEnv(t)

	// Both responses must be byte-identical: §2 requires that timing not reveal
	// existence, and the body must not either.
	existing := e.do("POST", "/api/v1/auth/login", "", map[string]string{
		"username": adminUser, "password": "the wrong password",
	}).expect(http.StatusUnauthorized)

	missing := e.do("POST", "/api/v1/auth/login", "", map[string]string{
		"username": "definitely-not-a-user", "password": "the wrong password",
	}).expect(http.StatusUnauthorized)

	if string(existing.Body) != string(missing.Body) {
		t.Errorf("the responses differ and so reveal whether an account exists:\n"+
			" existing: %s\n missing:  %s", truncate(existing.Body), truncate(missing.Body))
	}
}

func TestLoginRateLimit(t *testing.T) {
	e := newEnv(t)

	// §2: 5 failures per username per minute, then 429.
	for i := 1; i <= auth.LoginMaxFailures; i++ {
		e.do("POST", "/api/v1/auth/login", "", map[string]string{
			"username": adminUser, "password": "wrong",
		}).expectError(http.StatusUnauthorized, "unauthorized")
		_ = i
	}

	resp := e.do("POST", "/api/v1/auth/login", "", map[string]string{
		"username": adminUser, "password": "wrong",
	}).expectError(http.StatusTooManyRequests, "rate_limited")

	if resp.Header.Get("Retry-After") == "" {
		t.Error("a 429 response carries no Retry-After header")
	}

	// Even the *correct* password is refused while the limiter is tripped;
	// otherwise the limit would not slow a guessing attack down at all.
	e.do("POST", "/api/v1/auth/login", "", map[string]string{
		"username": adminUser, "password": testPassword,
	}).expectError(http.StatusTooManyRequests, "rate_limited")

	// A different account is unaffected: the limit is per username.
	e.do("POST", "/api/v1/auth/login", "", map[string]string{
		"username": otherUser, "password": otherUserPassword,
	}).expect(http.StatusOK)
}

func TestLoginRateLimitResetsAfterASuccess(t *testing.T) {
	e := newEnv(t)

	for range auth.LoginMaxFailures - 1 {
		e.do("POST", "/api/v1/auth/login", "", map[string]string{
			"username": adminUser, "password": "wrong",
		}).expect(http.StatusUnauthorized)
	}

	// One success clears the counter...
	e.admin()

	// ...so the next four failures are all still allowed.
	for i := range auth.LoginMaxFailures - 1 {
		e.do("POST", "/api/v1/auth/login", "", map[string]string{
			"username": adminUser, "password": "wrong",
		}).expect(http.StatusUnauthorized)
		_ = i
	}
}

func TestMe(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("GET", "/api/v1/me", s.AccessToken, nil).expect(http.StatusOK)

	var user struct {
		ID          int64  `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		IsAdmin     bool   `json:"is_admin"`
	}
	resp.JSON(&user)
	if user.Username != adminUser || !user.IsAdmin || user.ID != s.User.ID {
		t.Errorf("GET /me = %+v, want the logged-in user", user)
	}
}

func TestAuthenticationIsRequired(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// §2: a Bearer token on every endpoint except login, refresh, logout and
	// /healthz (see §10 of the contract on why refresh and logout are exempt).
	protected := []struct {
		method string
		path   string
	}{
		{"GET", "/api/v1/me"},
		{"POST", "/api/v1/stream-token"},
		{"GET", "/api/v1/search?q=x"},
		{"GET", "/api/v1/requests"},
		{"GET", "/api/v1/library/artists"},
		{"GET", "/api/v1/library/albums"},
		{"GET", "/api/v1/library/tracks"},
		{"GET", "/api/v1/library/favorites"},
		{"GET", "/api/v1/playlists"},
		{"POST", "/api/v1/admin/scan"},
	}

	for _, tc := range protected {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			e := e.sub(t)
			e.do(tc.method, tc.path, "", nil).
				expectError(http.StatusUnauthorized, "unauthorized")

			// A garbage token is rejected just as firmly.
			e.do(tc.method, tc.path, "not-a-real-token", nil).
				expectError(http.StatusUnauthorized, "unauthorized")
		})
	}

	// And the same endpoints work with a real token.
	e.do("GET", "/api/v1/me", s.AccessToken, nil).expect(http.StatusOK)
}

func TestMalformedAuthorizationHeaders(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	tests := []struct {
		name   string
		header string
	}{
		{"empty", ""},
		{"no scheme", s.AccessToken},
		{"wrong scheme", "Basic " + s.AccessToken},
		{"bearer with no token", "Bearer "},
		{"bearer with only spaces", "Bearer    "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			e.do("GET", "/api/v1/me", "", nil, [2]string{"Authorization", tc.header}).
				expectError(http.StatusUnauthorized, "unauthorized")
		})
	}

	// Lower-case "bearer" is valid per RFC 7235: the scheme is case-insensitive.
	e.do("GET", "/api/v1/me", "", nil, [2]string{"Authorization", "bearer " + s.AccessToken}).
		expect(http.StatusOK)
}

func TestRefreshRotation(t *testing.T) {
	e := newEnv(t)
	first := e.admin()

	// A refresh returns a complete new session.
	resp := e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expect(http.StatusOK)

	var second session
	resp.JSON(&second)
	if second.AccessToken == "" || second.RefreshToken == "" {
		t.Fatalf("refresh returned an incomplete session: %+v", second)
	}
	// §2: rotated on every use, so the new token must differ.
	if second.RefreshToken == first.RefreshToken {
		t.Error("the refresh token was not rotated")
	}
	if second.User.ID != first.User.ID {
		t.Errorf("refresh returned user %d, want %d", second.User.ID, first.User.ID)
	}
	if second.ExpiresIn != 3600 {
		t.Errorf("expires_in = %d, want 3600", second.ExpiresIn)
	}

	// The new access token works.
	e.do("GET", "/api/v1/me", second.AccessToken, nil).expect(http.StatusOK)

	// §2: "The presented refresh token is invalidated." It does not mint a
	// second session — but inside the grace window it is answered with the
	// session the first call produced, because that is what a client whose
	// concurrent refreshes raced is actually asking for (§10.11).
	resp = e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expect(http.StatusOK)

	var again session
	resp.JSON(&again)
	if again.RefreshToken != second.RefreshToken {
		t.Errorf("a replay inside the window returned a different refresh token;\n"+
			" got %q\nwant %q", again.RefreshToken, second.RefreshToken)
	}
	if again.AccessToken != second.AccessToken {
		t.Error("a replay inside the window minted a second access token")
	}

	// Crucially, the session is intact: the live token still rotates.
	e.do("GET", "/api/v1/me", second.AccessToken, nil).expect(http.StatusOK)
	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": second.RefreshToken,
	}).expect(http.StatusOK)
}

// Outside the grace window a replayed token is treated as theft again: the
// whole chain goes, and the client logs in afresh. This is the half of the
// behaviour the grace window must not weaken.
func TestRefreshReplayOutsideTheGraceWindowRevokesTheSession(t *testing.T) {
	e := newEnv(t)
	// A window short enough to leave behind. The handler reads this per
	// request, so narrowing it here needs no second server.
	e.cfg.RefreshGrace = 20 * time.Millisecond

	first := e.admin()
	resp := e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expect(http.StatusOK)
	var second session
	resp.JSON(&second)

	time.Sleep(40 * time.Millisecond)

	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expectError(http.StatusUnauthorized, "unauthorized")

	// The family is revoked, so even the token that was live is dead.
	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": second.RefreshToken,
	}).expectError(http.StatusUnauthorized, "unauthorized")
}

// A token further back than the immediate predecessor is reuse however recently
// it was rotated: no client's concurrent burst can be two steps behind.
func TestRefreshReplayOfAnOlderTokenRevokesTheSession(t *testing.T) {
	e := newEnv(t)
	first := e.admin()

	refresh := func(token string) session {
		t.Helper()
		resp := e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
			"refresh_token": token,
		}).expect(http.StatusOK)
		var s session
		resp.JSON(&s)
		return s
	}

	second := refresh(first.RefreshToken)
	third := refresh(second.RefreshToken)

	// first is now two rotations behind, well inside the window.
	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expectError(http.StatusUnauthorized, "unauthorized")

	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": third.RefreshToken,
	}).expectError(http.StatusUnauthorized, "unauthorized")
}

// The bug, end to end: the iOS app resumes, fires several requests at once,
// they all see an expired access token and they all refresh with the same
// stored token. Every one of them must get a usable session, and the account
// must come out of it with one live chain rather than none.
func TestConcurrentRefreshesWithTheSameTokenAllSucceed(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	const racers = 6
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		sessions []session
		failures []string
	)
	start := make(chan struct{})
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp := e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
				"refresh_token": s.RefreshToken,
			})
			mu.Lock()
			defer mu.Unlock()
			if resp.Status != http.StatusOK {
				failures = append(failures, truncate(resp.Body))
				return
			}
			var got session
			if err := json.Unmarshal(resp.Body, &got); err != nil {
				failures = append(failures, err.Error())
				return
			}
			sessions = append(sessions, got)
		}()
	}
	close(start)
	wg.Wait()

	if len(failures) > 0 {
		t.Fatalf("%d of %d concurrent refreshes failed: %v", len(failures), racers, failures)
	}

	// All of them hold the same session: one chain, not six.
	for i, got := range sessions {
		if got.RefreshToken != sessions[0].RefreshToken {
			t.Errorf("refresh %d returned a different refresh token; the racing "+
				"requests must share one chain", i)
		}
	}

	// And that session works, both for the API and for the next rotation.
	e.do("GET", "/api/v1/me", sessions[0].AccessToken, nil).expect(http.StatusOK)
	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": sessions[0].RefreshToken,
	}).expect(http.StatusOK)
}

func TestRefreshChainsRepeatedly(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// Rotation must work indefinitely, not just once.
	seen := map[string]bool{s.RefreshToken: true}
	token := s.RefreshToken
	for i := range 5 {
		resp := e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
			"refresh_token": token,
		}).expect(http.StatusOK)

		var next session
		resp.JSON(&next)
		if seen[next.RefreshToken] {
			t.Fatalf("refresh %d reissued a token that had already been used", i+1)
		}
		seen[next.RefreshToken] = true
		token = next.RefreshToken

		e.do("GET", "/api/v1/me", next.AccessToken, nil).expect(http.StatusOK)
	}
}

func TestRefreshRejections(t *testing.T) {
	e := newEnv(t)

	tests := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{"unknown token", map[string]string{"refresh_token": "deadbeef"}, http.StatusUnauthorized, "unauthorized"},
		{"empty token", map[string]string{"refresh_token": ""}, http.StatusBadRequest, "bad_request"},
		{"missing field", map[string]string{}, http.StatusBadRequest, "bad_request"},
		{"malformed JSON", "{", http.StatusBadRequest, "bad_request"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := e.sub(t)
			e.do("POST", "/api/v1/auth/refresh", "", tc.body).expectError(tc.status, tc.code)
		})
	}
}

func TestRefreshDoesNotRequireAnAccessToken(t *testing.T) {
	// This is the point of the contract amendment in §10: an access token has
	// usually expired by the time the client needs to refresh, so requiring one
	// would make refresh tokens useless.
	e := newEnv(t)
	s := e.admin()

	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": s.RefreshToken,
	}).expect(http.StatusOK)
}

func TestLogout(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	e.do("POST", "/api/v1/auth/logout", "", map[string]string{
		"refresh_token": s.RefreshToken,
	}).expect(http.StatusNoContent)

	// The refresh token is dead.
	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": s.RefreshToken,
	}).expectError(http.StatusUnauthorized, "unauthorized")

	// Logging out twice, or logging out a token that never existed, must look
	// identical — otherwise logout becomes an oracle for valid tokens.
	e.do("POST", "/api/v1/auth/logout", "", map[string]string{
		"refresh_token": s.RefreshToken,
	}).expect(http.StatusNoContent)
	e.do("POST", "/api/v1/auth/logout", "", map[string]string{
		"refresh_token": "never-existed-at-all",
	}).expect(http.StatusNoContent)

	// The access token keeps working until it expires: that is the documented
	// trade-off of stateless JWTs, and the access token lifetime is the blast
	// radius.
	e.do("GET", "/api/v1/me", s.AccessToken, nil).expect(http.StatusOK)
}

func TestStreamToken(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	resp := e.do("POST", "/api/v1/stream-token", s.AccessToken, nil).expect(http.StatusOK)
	var body struct {
		Token     string `json:"token"`
		ExpiresIn int    `json:"expires_in"`
	}
	resp.JSON(&body)

	if body.ExpiresIn != 3600 {
		t.Errorf("expires_in = %d, want 3600", body.ExpiresIn)
	}
	// It travels in a query string, so it must need no escaping.
	if strings.ContainsAny(body.Token, "+/= ?&#%") {
		t.Errorf("token %q is not URL-safe", body.Token)
	}
}

func TestStreamTokenDoesNotGrantAPIAccess(t *testing.T) {
	// §3: a stream token "grants read-only access to audio and artwork only,
	// never to the JSON API".
	e := newEnv(t)
	s := e.admin()
	streamTok := e.streamToken(s.AccessToken)

	// As a Bearer token on the JSON API it must be rejected.
	e.do("GET", "/api/v1/me", streamTok, nil).
		expectError(http.StatusUnauthorized, "unauthorized")
	e.do("GET", "/api/v1/library/tracks", streamTok, nil).
		expectError(http.StatusUnauthorized, "unauthorized")

	// And it must not work as a query parameter on a JSON endpoint either.
	e.do("GET", "/api/v1/library/tracks?token="+streamTok, "", nil).
		expectError(http.StatusUnauthorized, "unauthorized")
}

func TestAdminOnlyEndpoints(t *testing.T) {
	e := newEnv(t)
	bob := e.login(otherUser, otherUserPassword)
	admin := e.admin()

	e.do("POST", "/api/v1/admin/scan", bob.AccessToken, nil).
		expectError(http.StatusForbidden, "forbidden")

	e.do("POST", "/api/v1/admin/scan?wait=true", admin.AccessToken, nil).
		expect(http.StatusOK)
}

func TestUnknownRouteReturnsTheErrorEnvelope(t *testing.T) {
	e := newEnv(t)
	e.do("GET", "/api/v1/nope", "", nil).expectError(http.StatusNotFound, "not_found")
	e.do("GET", "/totally/unknown", "", nil).expectError(http.StatusNotFound, "not_found")
}

func TestHealthzIsServedAtBothPaths(t *testing.T) {
	// §8 writes the path as a bare /healthz, but §7 gives the base URL as
	// .../api/v1, so a client resolving the documented path against the
	// documented base asks for /api/v1/healthz — which the iOS client does.
	// Infrastructure probes want the unprefixed path. Both must answer.
	e := newEnv(t)

	for _, path := range []string{"/healthz", "/api/v1/healthz"} {
		t.Run(path, func(t *testing.T) {
			e := e.sub(t)
			resp := e.do("GET", path, "", nil).expect(http.StatusOK)
			var health struct {
				Status  string `json:"status"`
				Version string `json:"version"`
			}
			resp.JSON(&health)
			if health.Status != "ok" {
				t.Errorf("status = %q, want ok", health.Status)
			}
			if health.Version == "" {
				t.Error("version is empty")
			}
		})
	}
}

func TestHealthz(t *testing.T) {
	e := newEnv(t)

	// §8: unauthenticated.
	resp := e.do("GET", "/healthz", "", nil).expect(http.StatusOK)

	var health struct {
		Status  string `json:"status"`
		Version string `json:"version"`
		Library struct {
			Artists  int     `json:"artists"`
			Albums   int     `json:"albums"`
			Tracks   int     `json:"tracks"`
			LastScan *string `json:"last_scan"`
		} `json:"library"`
		Providers []struct {
			Name    string `json:"name"`
			Healthy bool   `json:"healthy"`
		} `json:"providers"`
	}
	resp.JSON(&health)

	if health.Status != "ok" {
		t.Errorf("status = %q, want ok", health.Status)
	}
	if health.Version == "" {
		t.Error("version is empty")
	}
	// The fixture library: Radiohead, Aphex Twin / In Rainbows, Kid A, Drukqs.
	if health.Library.Artists != 2 || health.Library.Albums != 3 || health.Library.Tracks != 4 {
		t.Errorf("library = %+v, want 2 artists, 3 albums, 4 tracks", health.Library)
	}
	if health.Library.LastScan == nil {
		t.Error("last_scan is null after a scan")
	}
	if len(health.Providers) != 2 {
		t.Fatalf("providers = %+v, want both registered providers", health.Providers)
	}
	for _, p := range health.Providers {
		if p.Name == "" {
			t.Error("a provider entry has no name")
		}
		if !p.Healthy {
			t.Errorf("provider %q reported unhealthy", p.Name)
		}
	}
}

// If the server forgets an in-flight refresh — it restarted inside the window,
// and the successor's plaintext only ever existed in that response — the racing
// request gets a 401. What it must *not* do is revoke anything: the client's
// newest token has to keep working, or the fallback would be the very bug this
// is fixing.
//
// Widening the window after the rotation, so the store still considers it
// recent while the in-memory answer has aged out, reproduces that state without
// restarting anything.
func TestRefreshAfterTheServerForgetsTheAnswerKeepsTheSession(t *testing.T) {
	e := newEnv(t)
	e.cfg.RefreshGrace = 20 * time.Millisecond

	first := e.admin()
	resp := e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expect(http.StatusOK)
	var second session
	resp.JSON(&second)

	// The remembered answer expires; the store's view of "recent" does not.
	time.Sleep(40 * time.Millisecond)
	e.cfg.RefreshGrace = time.Minute

	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expectError(http.StatusUnauthorized, "unauthorized")

	// The session survived: the live token still works and still rotates.
	e.do("GET", "/api/v1/me", second.AccessToken, nil).expect(http.StatusOK)
	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": second.RefreshToken,
	}).expect(http.StatusOK)
}

// With the window off, the server is strict again: the first replay revokes
// everything. An operator who wants that must get it.
func TestRefreshGraceWindowCanBeDisabled(t *testing.T) {
	e := newEnv(t)
	e.cfg.RefreshGrace = 0

	first := e.admin()
	resp := e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expect(http.StatusOK)
	var second session
	resp.JSON(&second)

	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": first.RefreshToken,
	}).expectError(http.StatusUnauthorized, "unauthorized")
	e.do("POST", "/api/v1/auth/refresh", "", map[string]string{
		"refresh_token": second.RefreshToken,
	}).expectError(http.StatusUnauthorized, "unauthorized")
}
