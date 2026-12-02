package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/auth"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// myTunes as an OAuth 2.1 authorization server, for /mcp (docs/API.md §16).
//
// The MCP authorization spec asks a remote server to be — or to name — an
// OAuth authorization server, and MCP clients (Claude, editors) find it by
// discovery: a 401 from /mcp points at the protected-resource metadata, which
// names the authorization server, whose metadata lists the endpoints below.
// Clients register themselves dynamically (RFC 7591), send the person to the
// web login page, and exchange the resulting code with PKCE.
//
// Why myTunes does this itself rather than delegating to the OIDC providers:
// those are optional, and a server with none configured must still be able to
// connect an agent. Username and password is the one sign-in every myTunes
// server has, so it is what the web login page asks for.
//
// What the login page deliberately does not have is a cookie session. Every
// authorization asks for the password. That costs a few keystrokes on the rare
// occasion someone connects an agent, and buys a page with no ambient
// authority for a cross-site request to borrow — CSRF has nothing to forge.

const (
	oauthCodeTTL    = 5 * time.Minute
	mcpAccessTTL    = time.Hour
	mcpRefreshTTL   = 30 * 24 * time.Hour
	mcpScope        = "mytunes"
	maxRedirectURIs = 10
	maxClientName   = 100
)

// mcpEnabled reports whether the MCP endpoint and its OAuth server are on.
// They need the public URL: the issuer and the resource are named by it, and
// a client checks both against what it connected to.
func (s *Server) mcpEnabled() bool {
	return s.Config != nil && s.Config.PublicURL != ""
}

func (s *Server) issuer() string         { return strings.TrimRight(s.Config.PublicURL, "/") }
func (s *Server) mcpResourceURL() string { return s.issuer() + "/mcp" }
func (s *Server) resourceMetadataURL() string {
	return s.issuer() + "/.well-known/oauth-protected-resource/mcp"
}

// --- discovery ------------------------------------------------------------------

func (s *Server) protectedResourceMetadata() http.Handler {
	return mcpauth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
		Resource:               s.mcpResourceURL(),
		AuthorizationServers:   []string{s.issuer()},
		ScopesSupported:        []string{mcpScope},
		BearerMethodsSupported: []string{"header"},
		ResourceName:           "myTunes",
	})
}

func (s *Server) handleAuthServerMetadata(w http.ResponseWriter, r *http.Request) error {
	iss := s.issuer()
	return writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                     iss,
		"authorization_endpoint":                     iss + "/oauth/authorize",
		"token_endpoint":                             iss + "/oauth/token",
		"registration_endpoint":                      iss + "/oauth/register",
		"revocation_endpoint":                        iss + "/oauth/revoke",
		"scopes_supported":                           []string{mcpScope},
		"response_types_supported":                   []string{"code"},
		"grant_types_supported":                      []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":           []string{"S256"},
		"token_endpoint_auth_methods_supported":      []string{"none"},
		"revocation_endpoint_auth_methods_supported": []string{"none"},
		// RFC 9207: the authorization response carries `iss`, so a client
		// talking to several servers can tell which one answered.
		"authorization_response_iss_parameter_supported": true,
	})
}

// --- dynamic client registration (RFC 7591) ---------------------------------------

type registrationRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

func (s *Server) handleOAuthRegister(w http.ResponseWriter, r *http.Request) error {
	// Not decodeJSON. That decoder refuses unknown fields, which is right for
	// this server's own API and wrong here: RFC 7591 §2 says a server MUST
	// ignore client metadata it does not understand, and real clients send
	// plenty of it — scope, client_uri, logo_uri, software_id, contacts. The
	// first version used the strict decoder, and Claude's registration was
	// refused for the crime of describing itself.
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		return oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the body could not be read")
	}
	var req registrationRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return oauthError(w, http.StatusBadRequest, "invalid_client_metadata",
			"the body must be a JSON object of client metadata: "+err.Error())
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > maxRedirectURIs {
		return oauthError(w, http.StatusBadRequest, "invalid_redirect_uri",
			fmt.Sprintf("between 1 and %d redirect_uris are required", maxRedirectURIs))
	}
	for _, u := range req.RedirectURIs {
		if !validRedirectURI(u) {
			s.log.WarnContext(r.Context(), "mcp client registration refused", "redirect_uri", u)
			return oauthError(w, http.StatusBadRequest, "invalid_redirect_uri",
				fmt.Sprintf("%q is not an acceptable redirect URI: use https, a loopback http address, or an app's own scheme", u))
		}
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "An unnamed agent"
	}
	if len(name) > maxClientName {
		name = name[:maxClientName]
	}

	id, err := randomToken()
	if err != nil {
		return s.oauth500(w, r, err)
	}
	if err := s.Store.RegisterOAuthClient(r.Context(), store.OAuthClient{
		ClientID: id, Name: name, RedirectURIs: req.RedirectURIs,
	}); err != nil {
		return s.oauth500(w, r, err)
	}
	// What the client asked for, as well as who it is: when a client cannot
	// complete sign-in, the first question is what it requested, and the
	// answer should be in the log rather than reconstructed.
	s.log.InfoContext(r.Context(), "mcp client registered", "client", name,
		"redirect_uris", req.RedirectURIs, "requested_auth_method", req.TokenEndpointAuthMethod,
		"grant_types", req.GrantTypes)

	// Public clients only. A client asking for a secret gets told what it
	// actually is, which RFC 7591 allows: PKCE is the proof of possession, and
	// a "secret" baked into a desktop app or shipped to a browser is not one.
	return writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_name":                name,
		"redirect_uris":              req.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"client_id_issued_at":        time.Now().Unix(),
	})
}

// validRedirectURI accepts what MCP clients actually use: https callbacks
// (Claude on the web), loopback http with any port (Claude Code, desktop
// apps, RFC 8252 §7.3), and an app's own private-use scheme (RFC 8252 §7.1).
// It rejects schemes that would execute or read something rather than
// navigate, and plain http to anywhere but this machine.
func validRedirectURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.Scheme == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u.Host != ""
	case "http":
		return isLoopback(u.Hostname())
	case "javascript", "data", "file", "vbscript", "blob", "about", "ftp", "ws", "wss":
		return false
	default:
		return true
	}
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// redirectMatches compares a requested redirect URI with a registered one:
// exactly, except that a loopback http address may differ in port. RFC 8252
// requires that allowance — a native app binds whatever port is free at the
// moment it signs in — and it is safe because only this machine can listen
// on its own loopback address.
func redirectMatches(registered, requested string) bool {
	if registered == requested {
		return true
	}
	a, errA := url.Parse(registered)
	b, errB := url.Parse(requested)
	if errA != nil || errB != nil {
		return false
	}
	return a.Scheme == "http" && b.Scheme == "http" &&
		isLoopback(a.Hostname()) && a.Hostname() == b.Hostname() &&
		a.Path == b.Path && a.RawQuery == b.RawQuery
}

// --- the web login page -----------------------------------------------------------

// authorizeParams is an authorization request, as it arrives on the GET and
// is carried through the login form's hidden fields on the POST. The POST
// validates everything again from scratch: a hidden field is user input.
type authorizeParams struct {
	ClientID      string
	RedirectURI   string
	State         string
	CodeChallenge string
	Method        string
	Resource      string
	ResponseType  string
}

func readAuthorizeParams(v url.Values) authorizeParams {
	return authorizeParams{
		ClientID:      v.Get("client_id"),
		RedirectURI:   v.Get("redirect_uri"),
		State:         v.Get("state"),
		CodeChallenge: v.Get("code_challenge"),
		Method:        v.Get("code_challenge_method"),
		Resource:      v.Get("resource"),
		ResponseType:  v.Get("response_type"),
	}
}

// checkAuthorize validates a request. It returns the client and, when the
// request is bad in a way that is safe to report to the client, a redirect
// error code. When the client or redirect URI themselves are bad it returns a
// page error instead: redirecting to an address that has not been verified as
// this client's is how an authorization server becomes an open redirect.
func (s *Server) checkAuthorize(ctx context.Context, p authorizeParams) (client *store.OAuthClient, redirectErr, pageErr string) {
	c, err := s.Store.OAuthClientByID(ctx, p.ClientID)
	if err != nil {
		return nil, "", "This app is not registered with myTunes. Go back to it and connect again."
	}
	ok := false
	for _, reg := range c.RedirectURIs {
		if redirectMatches(reg, p.RedirectURI) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, "", "This app asked to return somewhere it did not register. Go back to it and connect again."
	}
	if p.ResponseType != "code" {
		return c, "unsupported_response_type", ""
	}
	if p.Method != "S256" || !pkceChallengePattern.MatchString(p.CodeChallenge) {
		return c, "invalid_request", ""
	}
	if p.Resource != "" && strings.TrimRight(p.Resource, "/") != s.mcpResourceURL() {
		return c, "invalid_target", ""
	}
	return c, "", ""
}

func (s *Server) handleOAuthAuthorizeGet(w http.ResponseWriter, r *http.Request) error {
	p := readAuthorizeParams(r.URL.Query())
	client, redirectErr, pageErr := s.checkAuthorize(r.Context(), p)
	if pageErr != "" {
		return oidcPage(w, http.StatusBadRequest, pageErr)
	}
	if redirectErr != "" {
		return s.authorizeRedirect(w, r, p, url.Values{"error": {redirectErr}})
	}
	return s.renderLogin(w, http.StatusOK, client, p, "", "")
}

func (s *Server) handleOAuthAuthorizePost(w http.ResponseWriter, r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return oidcPage(w, http.StatusBadRequest, "That form could not be read. Go back and try again.")
	}
	p := readAuthorizeParams(r.PostForm)
	client, redirectErr, pageErr := s.checkAuthorize(r.Context(), p)
	if pageErr != "" {
		return oidcPage(w, http.StatusBadRequest, pageErr)
	}
	if redirectErr != "" {
		return s.authorizeRedirect(w, r, p, url.Values{"error": {redirectErr}})
	}

	if r.PostForm.Get("decision") == "deny" {
		return s.authorizeRedirect(w, r, p, url.Values{
			"error": {"access_denied"}, "error_description": {"The person declined."},
		})
	}

	username := strings.TrimSpace(r.PostForm.Get("username"))
	password := r.PostForm.Get("password")
	if username == "" || password == "" {
		return s.renderLogin(w, http.StatusBadRequest, client, p, username, "Enter your username and password.")
	}

	// The same limiter and the same constant-time check as the app's own
	// sign-in: this page is a password form on the internet and gets no
	// cheaper attempts than the API does.
	if ok, retry := s.Limiter.Allowed(username); !ok {
		return s.renderLogin(w, http.StatusTooManyRequests, client, p, username,
			fmt.Sprintf("Too many attempts. Try again in %d seconds.", int(retry.Seconds())+1))
	}
	rec, err := s.Store.UserByUsername(r.Context(), username)
	switch {
	case errors.Is(err, store.ErrNotFound):
		rec = &store.UserRecord{}
	case err != nil:
		return s.oauth500(w, r, err)
	}
	if err := auth.CheckPassword(rec.PasswordHash, password); err != nil {
		s.Limiter.RecordFailure(username)
		s.log.WarnContext(r.Context(), "failed mcp authorization sign-in", "username", username)
		return s.renderLogin(w, http.StatusUnauthorized, client, p, username, "That username and password do not match.")
	}
	s.Limiter.Reset(username)

	code, err := randomToken()
	if err != nil {
		return s.oauth500(w, r, err)
	}
	if err := s.Store.CreateOAuthCode(r.Context(), hashToken(code), store.OAuthCode{
		ClientID: client.ClientID, UserID: rec.ID,
		RedirectURI: p.RedirectURI, CodeChallenge: p.CodeChallenge,
	}, oauthCodeTTL); err != nil {
		return s.oauth500(w, r, err)
	}
	s.log.InfoContext(r.Context(), "mcp agent authorized", "user_id", rec.ID, "client", client.Name)
	return s.authorizeRedirect(w, r, p, url.Values{"code": {code}})
}

func (s *Server) authorizeRedirect(w http.ResponseWriter, r *http.Request, p authorizeParams, v url.Values) error {
	if p.State != "" {
		v.Set("state", p.State)
	}
	v.Set("iss", s.issuer())
	http.Redirect(w, r, withQuery(p.RedirectURI, v), http.StatusFound)
	return nil
}

var loginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en"><head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Connect {{.ClientName}} to myTunes</title>
<style>
  :root { color-scheme: dark; }
  body { margin:0; min-height:100vh; display:flex; align-items:center; justify-content:center;
         background:#0e0e12; color:#f2f2f5; font:16px -apple-system,system-ui,sans-serif; padding:24px; }
  main { width:100%; max-width:380px; }
  .mark { width:64px; height:64px; border-radius:16px; margin:0 auto 18px;
          background:linear-gradient(135deg,#ff2d55,#ff7a45); display:flex; align-items:center; justify-content:center; }
  .mark span { width:44px; height:44px; border-radius:50%; background:#111;
               box-shadow:inset 0 0 0 4px #111,inset 0 0 0 6px #ffffffcc,inset 0 0 0 11px #111,inset 0 0 0 13px #ffffffcc; }
  h1 { font-size:21px; text-align:center; margin:0 0 6px; }
  p.lede { text-align:center; color:#a8a8b3; margin:0 0 22px; line-height:1.4; }
  .who { color:#f2f2f5; font-weight:600; }
  .box { background:#18181e; border:1px solid #2a2a33; border-radius:14px; padding:14px 16px; margin-bottom:18px;
         color:#a8a8b3; font-size:14px; line-height:1.5; }
  .box b { color:#f2f2f5; font-weight:600; }
  label { display:block; font-size:12px; font-weight:600; color:#a8a8b3; margin:0 0 6px; }
  input[type=text],input[type=password] { width:100%; box-sizing:border-box; padding:12px; margin:0 0 14px;
         border-radius:12px; border:1px solid #2a2a33; background:#18181e; color:#f2f2f5; font-size:16px; }
  input:focus { outline:none; border-color:#ff2d55b3; }
  .err { color:#ff6b81; font-size:14px; margin:0 0 14px; }
  button { width:100%; padding:13px; border:0; border-radius:12px; font-size:16px; font-weight:600; cursor:pointer; }
  .allow { background:linear-gradient(135deg,#ff2d55,#ff7a45); color:#fff; margin-bottom:10px; }
  .deny { background:transparent; color:#a8a8b3; }
  .fine { font-size:12px; color:#6e6e7a; text-align:center; margin-top:16px; line-height:1.5; }
</style>
</head><body><main>
  <div class="mark"><span></span></div>
  <h1>Connect to myTunes</h1>
  <p class="lede"><span class="who">{{.ClientName}}</span> wants to use your myTunes library.</p>
  <div class="box">
    It will be able to <b>search and browse your library</b>, <b>request music</b>, and
    <b>organise your playlists and favourites</b> — as you, with what your account can do.
    You can disconnect it any time in myTunes › Settings › Connected Agents.
  </div>
  {{if .Error}}<p class="err" role="alert">{{.Error}}</p>{{end}}
  <form method="post" action="/oauth/authorize" autocomplete="on">
    <input type="hidden" name="client_id" value="{{.P.ClientID}}">
    <input type="hidden" name="redirect_uri" value="{{.P.RedirectURI}}">
    <input type="hidden" name="state" value="{{.P.State}}">
    <input type="hidden" name="code_challenge" value="{{.P.CodeChallenge}}">
    <input type="hidden" name="code_challenge_method" value="{{.P.Method}}">
    <input type="hidden" name="resource" value="{{.P.Resource}}">
    <input type="hidden" name="response_type" value="{{.P.ResponseType}}">
    <label for="username">Username</label>
    <input id="username" type="text" name="username" placeholder="username" value="{{.Username}}"
           autocapitalize="none" autocorrect="off" spellcheck="false" autocomplete="username" required {{if not .Username}}autofocus{{end}}>
    <label for="password">Password</label>
    <input id="password" type="password" name="password" placeholder="password"
           autocomplete="current-password" required {{if .Username}}autofocus{{end}}>
    <button class="allow" type="submit" name="decision" value="allow">Allow</button>
    <button class="deny" type="submit" name="decision" value="deny" formnovalidate>Cancel</button>
  </form>
  <p class="fine">You will be sent back to {{.RedirectHost}}.</p>
</main></body></html>`))

func (s *Server) renderLogin(w http.ResponseWriter, status int, client *store.OAuthClient, p authorizeParams, username, errMsg string) error {
	host := p.RedirectURI
	if u, err := url.Parse(p.RedirectURI); err == nil {
		if u.Host != "" {
			host = u.Host
		} else {
			host = u.Scheme + "://"
		}
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	// No framing: a password form inside someone else's page is a
	// clickjacking kit. No scripts at all — the page needs none.
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	return loginPage.Execute(w, map[string]any{
		"ClientName": client.Name, "P": p, "Username": username,
		"Error": errMsg, "RedirectHost": host,
	})
}

// --- token endpoint -----------------------------------------------------------------

func (s *Server) handleOAuthToken(w http.ResponseWriter, r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return oauthError(w, http.StatusBadRequest, "invalid_request", "the body could not be read")
	}
	f := r.PostForm
	if res := f.Get("resource"); res != "" && strings.TrimRight(res, "/") != s.mcpResourceURL() {
		return oauthError(w, http.StatusBadRequest, "invalid_target", "this server issues tokens only for "+s.mcpResourceURL())
	}

	switch f.Get("grant_type") {
	case "authorization_code":
		code, err := s.Store.TakeOAuthCode(r.Context(), hashToken(f.Get("code")))
		if err != nil {
			return oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is invalid, expired or already used")
		}
		// Every binding checked: the client it was issued to, the redirect it
		// was issued for, and the PKCE verifier only that client holds. The
		// code is already spent, so a mismatch burns it.
		if code.ClientID != f.Get("client_id") || code.RedirectURI != f.Get("redirect_uri") {
			return oauthError(w, http.StatusBadRequest, "invalid_grant", "the code was not issued to this client and redirect URI")
		}
		if s256(f.Get("code_verifier")) != code.CodeChallenge {
			return oauthError(w, http.StatusBadRequest, "invalid_grant", "the code_verifier does not match")
		}
		client, err := s.Store.OAuthClientByID(r.Context(), code.ClientID)
		if err != nil {
			return oauthError(w, http.StatusBadRequest, "invalid_client", "unknown client")
		}
		pair, access, refresh, err := newTokenPair()
		if err != nil {
			return s.oauth500(w, r, err)
		}
		if _, err := s.Store.GrantTokens(r.Context(), code.UserID, client.ClientID, client.Name, pair); err != nil {
			return s.oauth500(w, r, err)
		}
		return writeTokenResponse(w, access, refresh)

	case "refresh_token":
		pair, access, refresh, err := newTokenPair()
		if err != nil {
			return s.oauth500(w, r, err)
		}
		if _, err := s.Store.RotateOAuthRefresh(r.Context(), hashToken(f.Get("refresh_token")), f.Get("client_id"), pair); err != nil {
			return oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is invalid, expired or already used")
		}
		return writeTokenResponse(w, access, refresh)

	default:
		return oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
}

func newTokenPair() (store.OAuthTokenPair, string, string, error) {
	access, err := randomToken()
	if err != nil {
		return store.OAuthTokenPair{}, "", "", err
	}
	refresh, err := randomToken()
	if err != nil {
		return store.OAuthTokenPair{}, "", "", err
	}
	now := time.Now()
	return store.OAuthTokenPair{
		AccessHash: hashToken(access), AccessExpires: now.Add(mcpAccessTTL),
		RefreshHash: hashToken(refresh), RefreshExpires: now.Add(mcpRefreshTTL),
	}, access, refresh, nil
}

func writeTokenResponse(w http.ResponseWriter, access, refresh string) error {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	return writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(mcpAccessTTL.Seconds()),
		"refresh_token": refresh,
		"scope":         mcpScope,
	})
}

func (s *Server) handleOAuthRevoke(w http.ResponseWriter, r *http.Request) error {
	if err := r.ParseForm(); err == nil {
		if t := r.PostForm.Get("token"); t != "" {
			_ = s.Store.RevokeOAuthToken(r.Context(), hashToken(t))
		}
	}
	// 200 whatever happened (RFC 7009 §2.2), so revocation cannot be used to
	// find out whether a token was valid.
	w.WriteHeader(http.StatusOK)
	return nil
}

// --- verifying MCP requests -----------------------------------------------------------

// verifyMCPToken resolves a bearer token for the SDK's middleware. The user id
// travels in TokenInfo; every tool reloads the account from it, so a role
// change or a deleted account takes effect on the agent's very next call, as
// it does for the apps.
func (s *Server) verifyMCPToken(ctx context.Context, token string, _ *http.Request) (*mcpauth.TokenInfo, error) {
	a, err := s.Store.LookupOAuthAccess(ctx, hashToken(token))
	if err != nil {
		return nil, mcpauth.ErrInvalidToken
	}
	_ = s.Store.TouchGrant(ctx, a.GrantID)
	return &mcpauth.TokenInfo{
		Scopes:     []string{mcpScope},
		Expiration: a.ExpiresAt,
		UserID:     strconv.FormatInt(a.UserID, 10),
		Extra:      map[string]any{"grant_id": a.GrantID},
	}, nil
}

// --- small helpers --------------------------------------------------------------------

// oauthError writes an RFC 6749 §5.2 error body, which is what OAuth clients
// parse — not this server's own error envelope.
func oauthError(w http.ResponseWriter, status int, code, description string) error {
	w.Header().Set("Cache-Control", "no-store")
	return writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

func (s *Server) oauth500(w http.ResponseWriter, r *http.Request, err error) error {
	s.log.ErrorContext(r.Context(), "oauth endpoint failed", "path", r.URL.Path, "err", err)
	return oauthError(w, http.StatusInternalServerError, "server_error", "something went wrong on the server")
}

// withCORS opens an endpoint to browser-based MCP clients. Safe here because
// nothing it guards rides on cookies: the metadata is public, registration is
// unauthenticated by design, and the token endpoint and /mcp require a code
// or a bearer token that a foreign page does not have.
func withCORS(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Access-Control-Allow-Origin", "*")
		hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Last-Event-ID")
		hd.Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		hd.Set("Access-Control-Expose-Headers", "Mcp-Session-Id, WWW-Authenticate")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// requireBearer is the SDK's bearer-token middleware, pointed at this
// server's protected-resource metadata so a 401 tells the client where to
// begin discovery.
func requireBearer(v mcpauth.TokenVerifier, metadataURL string) func(http.Handler) http.Handler {
	return mcpauth.RequireBearerToken(v, &mcpauth.RequireBearerTokenOptions{
		ResourceMetadataURL: metadataURL,
	})
}

// onlyMethod answers 405 for anything but m. CORS preflights never get here:
// withCORS answers OPTIONS first.
func onlyMethod(m string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != m {
			w.Header().Set("Allow", m+", OPTIONS")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// --- connected agents, for the apps ---------------------------------------------------

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) error {
	agents, err := s.Store.ConnectedAgents(r.Context(), mustUser(r).ID)
	if err != nil {
		return apierr.Internal(err, "listing connected agents failed")
	}
	return writeJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

func (s *Server) handleRevokeAgent(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if err := s.Store.RevokeGrant(r.Context(), mustUser(r).ID, id); err != nil {
		return storeError(err, "connected agent %d", id)
	}
	s.log.InfoContext(r.Context(), "mcp agent disconnected", "user_id", mustUser(r).ID, "grant_id", id)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
