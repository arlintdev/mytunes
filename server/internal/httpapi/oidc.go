package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/oidc"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Signing in through OIDC (docs/API.md §15).
//
// The shape, and the reason for each piece:
//
//  1. The app opens `GET /auth/oidc/{provider}/start` in the system's
//     authentication browser, with its own PKCE challenge and the redirect it
//     wants to come back to. This server records a pending sign-in and sends
//     the browser to the identity provider.
//  2. The provider sends the browser back to `/auth/oidc/{provider}/callback`
//     — on *this server*, which holds the client secret, exchanges the code
//     and verifies the ID token. The app never sees a provider token or the
//     secret, so a confidential client works and there is nothing in the app
//     binary to extract.
//  3. This server redirects to the app's `mytunes://` URL with a one-time
//     code, which the app exchanges at `POST /auth/oidc/exchange` together
//     with its PKCE verifier for an ordinary myTunes session.
//
// Step 3's PKCE is what makes a custom URL scheme safe: any app can register
// `mytunes://`, so the code may be intercepted, but it is useless without the
// verifier that never left the app that started the sign-in.

// oidcCodeTTL is how long the app has to exchange the one-time code. The app
// does it immediately on receiving the redirect; two minutes is slack for a
// slow network, not for anything a person does.
const oidcCodeTTL = 2 * time.Minute

// defaultAppRedirect is the URL the apps come back to. Anything not on the
// configured allowlist is refused, so this server cannot be used to bounce a
// sign-in to somewhere else.
const defaultAppRedirect = "mytunes://auth/callback"

// handleAuthMethods tells the sign-in screen how this server can be signed in
// to. Public, because the screen renders before anyone is signed in; it
// contains nothing secret.
func (s *Server) handleAuthMethods(w http.ResponseWriter, r *http.Request) error {
	return writeJSON(w, http.StatusOK, map[string]any{
		// Always true: username and password is the default and cannot be
		// switched off from here. A server that only allowed OIDC would lock
		// its admin out the first time the identity provider was down.
		"password": true,
		"oidc":     s.OIDC.Describe(),
	})
}

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) error {
	prov, err := s.OIDC.Get(r.PathValue("provider"))
	if err != nil {
		return apierr.NotFound("no such sign-in provider")
	}

	q := r.URL.Query()
	redirect := q.Get("redirect_uri")
	if redirect == "" {
		redirect = defaultAppRedirect
	}
	if !s.appRedirectAllowed(redirect) {
		return apierr.BadRequest("redirect_uri is not one this server returns to")
	}
	challenge := q.Get("code_challenge")
	if q.Get("code_challenge_method") != "S256" || !pkceChallengePattern.MatchString(challenge) {
		// Required, and S256 only. `plain` would make the challenge the
		// verifier, which defeats the point of having one.
		return apierr.BadRequest("an S256 code_challenge is required")
	}

	state, err := randomToken()
	if err != nil {
		return apierr.Internal(err, "starting the sign-in failed")
	}
	nonce, err := randomToken()
	if err != nil {
		return apierr.Internal(err, "starting the sign-in failed")
	}
	idpVerifier := oauth2.GenerateVerifier()

	authURL, err := prov.AuthCodeURL(r.Context(), state, nonce, idpVerifier)
	if err != nil {
		s.log.WarnContext(r.Context(), "oidc discovery failed", "provider", prov.Config().Name, "err", err)
		return apierr.ProviderUnavailable(err, "%s cannot be reached right now", prov.Config().DisplayName)
	}

	if err := s.Store.CreateOIDCLogin(r.Context(), store.OIDCLogin{
		StateHash: hashToken(state), Provider: prov.Config().Name, Nonce: nonce,
		IdPVerifier: idpVerifier, AppChallenge: challenge, AppRedirect: redirect,
	}); err != nil {
		return apierr.Internal(err, "starting the sign-in failed")
	}

	http.Redirect(w, r, authURL, http.StatusFound)
	return nil
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	name := r.PathValue("provider")

	login, err := s.Store.TakeOIDCLogin(r.Context(), hashToken(q.Get("state")))
	if err != nil || login.Provider != name {
		// No pending sign-in means no known app to return to, so this has to
		// be a page. It is shown in the app's sign-in browser sheet.
		return oidcPage(w, http.StatusBadRequest,
			"This sign-in has expired or was already used. Close this and try signing in again.")
	}

	back := func(params url.Values) error {
		http.Redirect(w, r, withQuery(login.AppRedirect, params), http.StatusFound)
		return nil
	}
	fail := func(code, message string) error {
		return back(url.Values{"error": {code}, "error_description": {message}})
	}

	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			return fail("cancelled", "Sign-in was cancelled.")
		}
		s.log.WarnContext(r.Context(), "oidc provider returned an error",
			"provider", name, "error", e, "description", q.Get("error_description"))
		return fail("provider_error", "The sign-in provider reported a problem. Try again.")
	}

	prov, err := s.OIDC.Get(name)
	if err != nil {
		return fail("provider_error", "That sign-in provider is no longer configured.")
	}
	id, err := prov.Exchange(r.Context(), q.Get("code"), login.IdPVerifier, login.Nonce)
	if err != nil {
		s.log.WarnContext(r.Context(), "oidc exchange failed", "provider", name, "err", err)
		return fail("verification_failed", "The sign-in could not be verified. Try again.")
	}

	user, err := s.resolveIdentity(r.Context(), prov.Config(), id)
	if err != nil {
		var ne *noAccountError
		if errors.As(err, &ne) {
			s.log.InfoContext(r.Context(), "oidc sign-in with no matching account",
				"provider", name, "email", id.Email, "email_verified", id.EmailVerified)
			return fail("no_account", ne.message)
		}
		s.log.ErrorContext(r.Context(), "resolving an oidc identity failed", "provider", name, "err", err)
		return fail("server_error", "Something went wrong on the server. Try again.")
	}

	code, err := randomToken()
	if err != nil {
		return fail("server_error", "Something went wrong on the server. Try again.")
	}
	if err := s.Store.CreateOIDCCode(r.Context(), hashToken(code), user.ID, login.AppChallenge, oidcCodeTTL); err != nil {
		return fail("server_error", "Something went wrong on the server. Try again.")
	}
	s.log.InfoContext(r.Context(), "oidc sign-in", "provider", name, "user_id", user.ID)
	return back(url.Values{"code": {code}})
}

type oidcExchangeBody struct {
	Code         string `json:"code"`
	CodeVerifier string `json:"code_verifier"`
}

func (s *Server) handleOIDCExchange(w http.ResponseWriter, r *http.Request) error {
	var body oidcExchangeBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Code == "" || body.CodeVerifier == "" {
		return apierr.BadRequest("code and code_verifier are required")
	}

	// Taken — and so spent — before the verifier is checked. A wrong verifier
	// burns the code: whoever is guessing gets one try, and the real app,
	// which has the right verifier, never sends a wrong one.
	userID, challenge, err := s.Store.TakeOIDCCode(r.Context(), hashToken(body.Code))
	if err != nil {
		return apierr.Unauthorized("this sign-in code has expired or was already used")
	}
	if subtle.ConstantTimeCompare([]byte(s256(body.CodeVerifier)), []byte(challenge)) != 1 {
		s.log.WarnContext(r.Context(), "oidc code presented with the wrong verifier", "user_id", userID)
		return apierr.Unauthorized("this sign-in code has expired or was already used")
	}

	rec, err := s.Store.UserByID(r.Context(), userID)
	if err != nil {
		return apierr.Unauthorized("this account no longer exists")
	}
	sess, hash, err := s.mintSession(rec.User)
	if err != nil {
		return err
	}
	if err := s.Store.StoreRefreshToken(r.Context(), rec.ID, hash,
		time.Now().Add(s.Config.RefreshTokenTTL)); err != nil {
		return apierr.Internal(err, "storing the refresh token failed")
	}
	return writeJSON(w, http.StatusOK, sess)
}

// --- deciding which account an identity is ------------------------------------

type noAccountError struct{ message string }

func (e *noAccountError) Error() string { return e.message }

// resolveIdentity finds — or, when the provider allows it, creates — the
// account a verified identity signs in as.
//
// In order, stopping at the first that applies:
//
//  1. An identity already linked: that account. Linked by the provider's
//     subject, which is stable, never by email, which is not.
//  2. A *verified* email matching an account's email: link it, then sign in.
//     This is the normal first sign-in for an account the admin created —
//     the admin types the kid's email, the kid taps "Sign in with Google".
//     An unverified email is never trusted for this; anyone can type one.
//  3. The provider is configured to create accounts: create one, with the
//     configured role (member or child, never admin).
//  4. Otherwise, no account. The message says to ask the admin, because on
//     an invite-only household server that is the actual next step.
func (s *Server) resolveIdentity(ctx context.Context, cfg oidc.ProviderConfig, id *oidc.Identity) (*model.User, error) {
	if rec, err := s.Store.UserByIdentity(ctx, id.Provider, id.Subject); err == nil {
		return &rec.User, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	if id.EmailVerified && id.Email != "" {
		rec, err := s.Store.UserByEmail(ctx, id.Email)
		switch {
		case err == nil:
			if err := s.Store.LinkIdentity(ctx, id.Provider, id.Subject, rec.ID, id.Email); err != nil {
				if errors.Is(err, store.ErrConflict) {
					return nil, &noAccountError{fmt.Sprintf(
						"The myTunes account for %s is already linked to a different %s account. "+
							"Ask the admin to unlink it first.", id.Email, cfg.DisplayName)}
				}
				return nil, err
			}
			return &rec.User, nil
		case !errors.Is(err, store.ErrNotFound):
			return nil, err
		}
	}

	if cfg.AutoCreate != "" {
		return s.autoCreate(ctx, cfg, id)
	}

	who := id.Email
	if who == "" {
		who = "this " + cfg.DisplayName + " account"
	}
	return nil, &noAccountError{fmt.Sprintf(
		"There is no myTunes account for %s. Ask the person who runs this server to create one "+
			"with that email address.", who)}
}

var usernameUnsafe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// autoCreate makes an account for a first-time identity. No password: it signs
// in through the provider, and an empty hash can never match one.
func (s *Server) autoCreate(ctx context.Context, cfg oidc.ProviderConfig, id *oidc.Identity) (*model.User, error) {
	base := id.PreferredUsername
	if base == "" && id.Email != "" {
		base, _, _ = strings.Cut(id.Email, "@")
	}
	if base == "" {
		base = id.Name
	}
	base = strings.Trim(usernameUnsafe.ReplaceAllString(base, ""), "._-")
	if len(base) < 2 {
		base = cfg.Name + "-user"
	}
	if len(base) > 32 {
		base = base[:32]
	}

	email := ""
	if id.EmailVerified {
		email = id.Email
	}
	display := id.Name
	if display == "" {
		display = base
	}

	for i := 0; i < 50; i++ {
		username := base
		if i > 0 {
			username = fmt.Sprintf("%s%d", base, i+1)
		}
		user, err := s.Store.CreateAccount(ctx, store.NewAccount{
			Username: username, DisplayName: display, Role: cfg.AutoCreate, Email: email,
		})
		if errors.Is(err, store.ErrConflict) {
			// Taken, or the email is on another account. If it is the email,
			// retrying with another username will not help; create without it.
			if email != "" {
				if _, lookupErr := s.Store.UserByEmail(ctx, email); lookupErr == nil {
					email = ""
				}
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := s.Store.LinkIdentity(ctx, id.Provider, id.Subject, user.ID, id.Email); err != nil {
			return nil, err
		}
		s.log.InfoContext(ctx, "oidc account created", "provider", cfg.Name,
			"user_id", user.ID, "username", user.Username, "role", user.Role)
		return user, nil
	}
	return nil, errors.New("could not find a free username for a new account")
}

// --- helpers --------------------------------------------------------------------

// pkceChallengePattern is a base64url SHA-256: 43 characters, no padding.
var pkceChallengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func (s *Server) appRedirectAllowed(u string) bool {
	allowed := []string{defaultAppRedirect}
	if s.Config != nil && len(s.Config.OIDCAppRedirects) > 0 {
		allowed = s.Config.OIDCAppRedirects
	}
	for _, a := range allowed {
		// Exact match. A prefix match on a redirect allowlist is how
		// `mytunes://auth/callback.evil.example` gets through.
		if u == a {
			return true
		}
	}
	return false
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func s256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func withQuery(base string, params url.Values) string {
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	return base + sep + params.Encode()
}

func oidcPage(w http.ResponseWriter, status int, message string) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, err := fmt.Fprintf(w, `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1">
<title>myTunes</title>
<body style="font:17px -apple-system,system-ui,sans-serif;background:#111;color:#eee;
display:flex;min-height:90vh;align-items:center;justify-content:center;padding:24px;text-align:center">
<p>%s</p></body>`, html.EscapeString(message))
	return err
}
