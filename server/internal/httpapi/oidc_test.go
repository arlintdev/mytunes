package httpapi_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/austinarlint/mytunes/server/internal/config"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/oidc"
)

// OIDC sign-in against a fake identity provider.
//
// The provider is fake; the cryptography is not. It publishes a real discovery
// document and JWKS and signs real RS256 ID tokens, so the code under test
// does genuine verification — signature, issuer, audience, expiry, nonce —
// rather than being handed a mock that agrees with it. A test that mocked the
// verifier would pass with the verification deleted.

const fakeClientID = "mytunes-test-client"

type fakeIdP struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey

	mu    sync.Mutex
	codes map[string]fakeGrant
	// lastAuthorize is the query of the most recent authorize request, so a
	// test can read the state, nonce and PKCE challenge myTunes sent.
	challenges map[string]string // code -> code_challenge myTunes sent with the authorize request
}

type fakeGrant struct {
	claims    map[string]any
	challenge string
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIdP{t: t, key: key, codes: map[string]fakeGrant{}, challenges: map[string]string{}}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.srv.URL,
			"authorization_endpoint":                f.srv.URL + "/authorize",
			"token_endpoint":                        f.srv.URL + "/token",
			"jwks_uri":                              f.srv.URL + "/jwks",
			"userinfo_endpoint":                     f.srv.URL + "/userinfo",
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
			Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig",
		}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		grant, ok := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code"))
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		// myTunes's own PKCE toward the provider must check out, the way a
		// strict provider would insist.
		if grant.challenge != "" && s256Test(r.Form.Get("code_verifier")) != grant.challenge {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"pkce"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "token_type": "Bearer", "expires_in": 300,
			"id_token": f.sign(grant.claims),
		})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIdP) sign(claims map[string]any) string {
	f.t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: f.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	if err != nil {
		f.t.Fatal(err)
	}
	tok, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		f.t.Fatal(err)
	}
	return tok
}

// grant makes the provider answer `code` with an ID token for these claims.
// The standard ones are filled in; a test overrides what it is testing.
func (f *fakeIdP) grant(code, nonce, challenge string, claims map[string]any) {
	now := time.Now()
	base := map[string]any{
		"iss": f.srv.URL, "aud": fakeClientID, "sub": "subject-1",
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "nonce": nonce,
	}
	for k, v := range claims {
		base[k] = v
	}
	f.mu.Lock()
	f.codes[code] = fakeGrant{claims: base, challenge: challenge}
	f.mu.Unlock()
}

func s256Test(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func withOIDC(idp *fakeIdP, autoCreate model.Role) func(*config.Config) {
	return func(c *config.Config) {
		c.PublicURL = "https://mytunes.test"
		c.OIDCProviders = []oidc.ProviderConfig{{
			Name: "fake", DisplayName: "Fake ID", Issuer: idp.srv.URL,
			ClientID: fakeClientID, ClientSecret: "shh", AutoCreate: autoCreate,
		}}
	}
}

// signIn drives the whole flow as the app and the browser would, and returns
// where the server finally sent the browser back to.
func (e *env) oidcSignIn(idp *fakeIdP, verifier string, claims map[string]any) *url.URL {
	e.t.Helper()
	challenge := s256Test(verifier)

	start := e.do("GET", "/api/v1/auth/oidc/fake/start?code_challenge="+challenge+
		"&code_challenge_method=S256&redirect_uri="+url.QueryEscape("mytunes://auth/callback"), "", nil).
		expect(http.StatusFound)
	authz, err := url.Parse(start.Header.Get("Location"))
	if err != nil || !strings.HasPrefix(authz.String(), idp.srv.URL+"/authorize") {
		e.t.Fatalf("start redirected to %q, want the provider's authorize endpoint", start.Header.Get("Location"))
	}
	q := authz.Query()
	if q.Get("client_id") != fakeClientID || q.Get("redirect_uri") != "https://mytunes.test/api/v1/auth/oidc/fake/callback" {
		e.t.Fatalf("authorize request = %v", q)
	}

	idp.grant("idp-code", q.Get("nonce"), q.Get("code_challenge"), claims)

	cb := e.do("GET", "/api/v1/auth/oidc/fake/callback?code=idp-code&state="+url.QueryEscape(q.Get("state")), "", nil).
		expect(http.StatusFound)
	back, err := url.Parse(cb.Header.Get("Location"))
	if err != nil {
		e.t.Fatalf("callback redirect %q: %v", cb.Header.Get("Location"), err)
	}
	return back
}

func (e *env) exchange(code, verifier string) (*response, session) {
	e.t.Helper()
	resp := e.do("POST", "/api/v1/auth/oidc/exchange", "", map[string]any{
		"code": code, "code_verifier": verifier,
	})
	var s session
	if resp.Status == http.StatusOK {
		resp.JSON(&s)
	}
	return resp, s
}

const testVerifier = "a-very-long-pkce-verifier-for-tests-0123456789-abcdefghijklmnop"

func TestAuthMethods(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	var m struct {
		Password bool `json:"password"`
		OIDC     []struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		} `json:"oidc"`
	}
	e.do("GET", "/api/v1/auth/methods", "", nil).expect(http.StatusOK).JSON(&m)
	if !m.Password || len(m.OIDC) != 1 || m.OIDC[0].DisplayName != "Fake ID" {
		t.Errorf("methods = %+v", m)
	}

	// With none configured: password only, and an empty list — not null.
	plain := newEnv(t)
	resp := plain.do("GET", "/api/v1/auth/methods", "", nil).expect(http.StatusOK)
	if !strings.Contains(string(resp.Body), `"oidc":[]`) {
		t.Errorf("methods with no providers = %s, want an empty oidc list", resp.Body)
	}
}

// The normal first sign-in: the admin created the account with an email, and
// the person signs in with a provider that has verified that email.
func TestOIDCSignInMatchesAnAccountByVerifiedEmail(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	admin := e.admin()
	kid := e.createAccount(admin, map[string]any{
		"username": "kiddo", "role": "child", "email": "kid@example.test",
	})

	back := e.oidcSignIn(idp, testVerifier, map[string]any{
		"sub": "google-123", "email": "KID@example.test", "email_verified": true,
	})
	if back.Scheme != "mytunes" || back.Query().Get("code") == "" {
		t.Fatalf("returned to %s, want mytunes://…?code=", back)
	}

	resp, sess := e.exchange(back.Query().Get("code"), testVerifier)
	resp.expect(http.StatusOK)
	if sess.User.ID != kid.ID || sess.AccessToken == "" || sess.RefreshToken == "" {
		t.Fatalf("session = %+v, want a full session for the kid", sess)
	}
	// An ordinary session: it refreshes like any other.
	e.do("POST", "/api/v1/auth/refresh", "", map[string]any{"refresh_token": sess.RefreshToken}).
		expect(http.StatusOK)

	// Now linked by subject: a later sign-in works even if the email changed
	// at the provider, because accounts are linked by `sub`, not by email.
	back = e.oidcSignIn(idp, testVerifier, map[string]any{
		"sub": "google-123", "email": "new-address@example.test", "email_verified": true,
	})
	_, again := e.exchange(back.Query().Get("code"), testVerifier)
	if again.User.ID != kid.ID {
		t.Errorf("second sign-in landed on account %d, want the linked %d", again.User.ID, kid.ID)
	}
}

// An unverified email is never trusted for matching: anyone can type one into
// a self-hosted identity provider.
func TestOIDCUnverifiedEmailDoesNotMatch(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	e.createAccount(e.admin(), map[string]any{"username": "kiddo", "role": "child", "email": "kid@example.test"})

	back := e.oidcSignIn(idp, testVerifier, map[string]any{
		"sub": "attacker", "email": "kid@example.test", "email_verified": false,
	})
	if back.Query().Get("error") != "no_account" || back.Query().Get("code") != "" {
		t.Errorf("returned to %s, want error=no_account and no code", back)
	}
}

func TestOIDCNoAccountWithoutAutoCreate(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	back := e.oidcSignIn(idp, testVerifier, map[string]any{
		"sub": "stranger", "email": "stranger@example.test", "email_verified": true,
	})
	if back.Query().Get("error") != "no_account" {
		t.Errorf("returned to %s, want error=no_account", back)
	}
	if !strings.Contains(back.Query().Get("error_description"), "Ask") {
		t.Errorf("description %q should tell the person what to do", back.Query().Get("error_description"))
	}
}

func TestOIDCAutoCreatesAChild(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, model.RoleChild))
	back := e.oidcSignIn(idp, testVerifier, map[string]any{
		"sub": "new-kid", "email": "newkid@example.test", "email_verified": true, "name": "New Kid",
	})
	_, sess := e.exchange(back.Query().Get("code"), testVerifier)
	if sess.User.ID == 0 {
		t.Fatalf("no session: returned to %s", back)
	}
	var me struct {
		Role     string `json:"role"`
		Username string `json:"username"`
	}
	e.do("GET", "/api/v1/me", sess.AccessToken, nil).expect(http.StatusOK).JSON(&me)
	if me.Role != "child" || me.Username != "newkid" {
		t.Errorf("auto-created account = %+v, want child named newkid", me)
	}
	// And it starts with nothing, like any new child.
	if got := titles(e, sess.AccessToken, "/api/v1/library/tracks"); len(got) != 0 {
		t.Errorf("a new auto-created child sees %v", got)
	}
}

func TestOIDCCodeNeedsTheRightVerifierAndWorksOnce(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	e.createAccount(e.admin(), map[string]any{"username": "kiddo", "role": "child", "email": "kid@example.test"})
	claims := map[string]any{"sub": "s", "email": "kid@example.test", "email_verified": true}

	// Intercepted code, wrong verifier: refused — and the code is spent, so
	// the real app's attempt afterwards fails too rather than an attacker
	// getting unlimited guesses.
	back := e.oidcSignIn(idp, testVerifier, claims)
	code := back.Query().Get("code")
	resp, _ := e.exchange(code, "the-wrong-verifier-the-wrong-verifier-the-wrong")
	resp.expect(http.StatusUnauthorized)
	resp, _ = e.exchange(code, testVerifier)
	resp.expect(http.StatusUnauthorized)

	// Right verifier, used twice: the second is refused.
	back = e.oidcSignIn(idp, testVerifier, claims)
	code = back.Query().Get("code")
	resp, _ = e.exchange(code, testVerifier)
	resp.expect(http.StatusOK)
	resp, _ = e.exchange(code, testVerifier)
	resp.expect(http.StatusUnauthorized)
}

func TestOIDCStateIsSingleUse(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	challenge := s256Test(testVerifier)
	start := e.do("GET", "/api/v1/auth/oidc/fake/start?code_challenge="+challenge+"&code_challenge_method=S256", "", nil).
		expect(http.StatusFound)
	authz, _ := url.Parse(start.Header.Get("Location"))
	state := authz.Query().Get("state")
	idp.grant("c1", authz.Query().Get("nonce"), authz.Query().Get("code_challenge"),
		map[string]any{"sub": "x"})

	e.do("GET", "/api/v1/auth/oidc/fake/callback?code=c1&state="+url.QueryEscape(state), "", nil).
		expect(http.StatusFound)
	// Replaying the same callback lands on a page, not a sign-in.
	e.do("GET", "/api/v1/auth/oidc/fake/callback?code=c1&state="+url.QueryEscape(state), "", nil).
		expect(http.StatusBadRequest)
}

// A token whose nonce is not the one this server sent is someone else's sign-in.
func TestOIDCRejectsAWrongNonce(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	e.createAccount(e.admin(), map[string]any{"username": "kiddo", "role": "child", "email": "kid@example.test"})
	back := e.oidcSignIn(idp, testVerifier, map[string]any{
		"sub": "s", "email": "kid@example.test", "email_verified": true, "nonce": "not-the-nonce",
	})
	if back.Query().Get("error") != "verification_failed" {
		t.Errorf("returned to %s, want error=verification_failed", back)
	}
}

func TestOIDCRejectsATokenForAnotherClient(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	e.createAccount(e.admin(), map[string]any{"username": "kiddo", "role": "child", "email": "kid@example.test"})
	back := e.oidcSignIn(idp, testVerifier, map[string]any{
		"sub": "s", "email": "kid@example.test", "email_verified": true, "aud": "some-other-app",
	})
	if back.Query().Get("error") != "verification_failed" {
		t.Errorf("returned to %s, want error=verification_failed", back)
	}
}

func TestOIDCStartValidation(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	ch := s256Test(testVerifier)

	e.do("GET", "/api/v1/auth/oidc/nope/start?code_challenge="+ch+"&code_challenge_method=S256", "", nil).
		expect(http.StatusNotFound)
	// PKCE is required, and S256 only.
	e.do("GET", "/api/v1/auth/oidc/fake/start", "", nil).expect(http.StatusBadRequest)
	e.do("GET", "/api/v1/auth/oidc/fake/start?code_challenge="+ch+"&code_challenge_method=plain", "", nil).
		expect(http.StatusBadRequest)
	// Only the allowlisted app redirect — and exactly it, not a prefix of it.
	for _, bad := range []string{
		"https://evil.example/steal",
		"mytunes://auth/callback.evil.example",
		"mytunes://auth/callback/../elsewhere",
	} {
		e.do("GET", "/api/v1/auth/oidc/fake/start?code_challenge="+ch+
			"&code_challenge_method=S256&redirect_uri="+url.QueryEscape(bad), "", nil).
			expect(http.StatusBadRequest)
	}
}

func TestOIDCCancelledAtTheProvider(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	ch := s256Test(testVerifier)
	start := e.do("GET", "/api/v1/auth/oidc/fake/start?code_challenge="+ch+"&code_challenge_method=S256", "", nil).
		expect(http.StatusFound)
	authz, _ := url.Parse(start.Header.Get("Location"))
	cb := e.do("GET", "/api/v1/auth/oidc/fake/callback?error=access_denied&state="+
		url.QueryEscape(authz.Query().Get("state")), "", nil).expect(http.StatusFound)
	back, _ := url.Parse(cb.Header.Get("Location"))
	if back.Query().Get("error") != "cancelled" {
		t.Errorf("returned to %s, want error=cancelled", back)
	}
}

// An admin can see and remove a linked identity; afterwards that identity no
// longer signs in as the account unless the email matches again.
func TestUnlinkIdentity(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	admin := e.admin()
	kid := e.createAccount(admin, map[string]any{"username": "kiddo", "role": "child", "email": "kid@example.test"})
	back := e.oidcSignIn(idp, testVerifier, map[string]any{
		"sub": "s", "email": "kid@example.test", "email_verified": true,
	})
	e.exchange(back.Query().Get("code"), testVerifier)

	var list struct {
		Accounts []struct {
			ID         int64    `json:"id"`
			Identities []string `json:"identities"`
		} `json:"accounts"`
	}
	e.do("GET", "/api/v1/admin/users", admin.AccessToken, nil).expect(http.StatusOK).JSON(&list)
	for _, a := range list.Accounts {
		if a.ID == kid.ID && (len(a.Identities) != 1 || a.Identities[0] != "fake") {
			t.Errorf("identities = %v, want [fake]", a.Identities)
		}
	}
	e.do("DELETE", fmt.Sprintf("/api/v1/admin/users/%d/identities/fake", kid.ID), admin.AccessToken, nil).
		expect(http.StatusNoContent)
	e.do("DELETE", fmt.Sprintf("/api/v1/admin/users/%d/identities/fake", kid.ID), admin.AccessToken, nil).
		expect(http.StatusNotFound)
}

// An account with no password and an OIDC identity cannot be signed in to with
// any password — the empty hash never matches.
func TestPasswordlessAccountRejectsPasswords(t *testing.T) {
	idp := newFakeIdP(t)
	e := newEnv(t, withOIDC(idp, ""))
	e.createAccount(e.admin(), map[string]any{"username": "oidconly", "email": "o@example.test"})
	for _, pw := range []string{"", "password", "anything-at-all"} {
		resp := e.do("POST", "/api/v1/auth/login", "", map[string]any{"username": "oidconly", "password": pw})
		if resp.Status == http.StatusOK {
			t.Errorf("password %q signed in to a passwordless account", pw)
		}
	}
}

func TestOIDCAutoCreateNeverAdmin(t *testing.T) {
	_, err := oidc.NewRegistry("https://x.test", []oidc.ProviderConfig{{
		Name: "p", Issuer: "https://idp.test", ClientID: "c", AutoCreate: model.RoleAdmin,
	}})
	if err == nil {
		t.Error("a provider configured to auto-create admins was accepted")
	}
	_, err = oidc.NewRegistry("", []oidc.ProviderConfig{{Name: "p", Issuer: "https://idp.test", ClientID: "c"}})
	if err == nil {
		t.Error("a provider without a public URL was accepted; its redirect URI cannot be built")
	}
}
