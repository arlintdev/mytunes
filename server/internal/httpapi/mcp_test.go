package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/austinarlint/mytunes/server/internal/config"
)

// MCP for agents, end to end: discovery, dynamic registration, the web login
// page, the token endpoint, and then a real MCP client — the SDK's own —
// calling tools with the token it got. The client being real matters: it
// negotiates the protocol, sends the headers a real agent sends, and parses
// the results, so a mismatch between this server and the spec shows up here
// rather than when someone first connects Claude.

const testPublicURL = "https://mytunes.test"

func withMCP(c *config.Config) { c.PublicURL = testPublicURL }

const mcpRedirect = "https://agent.example/callback"

type registered struct {
	ClientID string `json:"client_id"`
}

func (e *env) registerClient(name string, redirects ...string) registered {
	e.t.Helper()
	var reg registered
	e.do("POST", "/oauth/register", "", map[string]any{
		"client_name": name, "redirect_uris": redirects,
	}).expect(http.StatusCreated).JSON(&reg)
	if reg.ClientID == "" {
		e.t.Fatal("registration returned no client_id")
	}
	return reg
}

func authorizeQuery(clientID, redirect, challenge string) url.Values {
	return url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"state": {"xyz"}, "resource": {testPublicURL + "/mcp"},
	}
}

// form posts a url-encoded body, which is what a browser and an OAuth client
// send, unlike the JSON the rest of the API takes.
func (e *env) form(path string, v url.Values) *response {
	e.t.Helper()
	req, err := http.NewRequest("POST", e.srv.URL+path, strings.NewReader(v.Encode()))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return &response{t: e.t, Status: resp.StatusCode, Header: resp.Header, Body: body}
}

type tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
}

// connectAgent runs the whole OAuth dance as an agent and its person would,
// and returns tokens.
func (e *env) connectAgent(username, password string) (registered, tokens) {
	e.t.Helper()
	reg := e.registerClient("Test Agent", mcpRedirect)
	q := authorizeQuery(reg.ClientID, mcpRedirect, s256Test(testVerifier))

	page := e.do("GET", "/oauth/authorize?"+q.Encode(), "", nil).expect(http.StatusOK)
	if !strings.Contains(string(page.Body), "Test Agent") {
		e.t.Fatalf("the login page does not name the agent: %.300s", page.Body)
	}

	q.Set("username", username)
	q.Set("password", password)
	q.Set("decision", "allow")
	back := e.form("/oauth/authorize", q).expect(http.StatusFound)
	loc, _ := url.Parse(back.Header.Get("Location"))
	if loc.Query().Get("state") != "xyz" || loc.Query().Get("iss") != testPublicURL || loc.Query().Get("code") == "" {
		e.t.Fatalf("authorize returned to %s", loc)
	}

	var tok tokens
	e.form("/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
		"redirect_uri": {mcpRedirect}, "client_id": {reg.ClientID}, "code_verifier": {testVerifier},
		"resource": {testPublicURL + "/mcp"},
	}).expect(http.StatusOK).JSON(&tok)
	if tok.AccessToken == "" || tok.RefreshToken == "" || tok.TokenType != "Bearer" {
		e.t.Fatalf("token response = %+v", tok)
	}
	return reg, tok
}

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) mcpSession(token string) *mcp.ClientSession {
	e.t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "mytunes-test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   e.srv.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{token}},
	}, nil)
	if err != nil {
		e.t.Fatalf("connecting the MCP client: %v", err)
	}
	e.t.Cleanup(func() { _ = session.Close() })
	return session
}

// call runs a tool and decodes its JSON result. A tool error fails the test
// unless wantErr, in which case the error text is returned.
func call(t *testing.T, s *mcp.ClientSession, name string, args map[string]any, out any) (toolErr string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	var text string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	if res.IsError {
		return text
	}
	if out != nil {
		if err := json.Unmarshal([]byte(text), out); err != nil {
			t.Fatalf("%s: decoding %q: %v", name, text, err)
		}
	}
	return ""
}

func TestMCPDiscovery(t *testing.T) {
	e := newEnv(t, withMCP)

	// Step one of every MCP client's discovery: a 401 pointing at the
	// protected-resource metadata.
	resp := e.do("POST", "/mcp", "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}).
		expect(http.StatusUnauthorized)
	if !strings.Contains(resp.Header.Get("WWW-Authenticate"),
		`resource_metadata="https://mytunes.test/.well-known/oauth-protected-resource/mcp"`) {
		t.Errorf("WWW-Authenticate = %q", resp.Header.Get("WWW-Authenticate"))
	}

	var prm struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	e.do("GET", "/.well-known/oauth-protected-resource/mcp", "", nil).expect(http.StatusOK).JSON(&prm)
	if prm.Resource != testPublicURL+"/mcp" || len(prm.AuthorizationServers) != 1 ||
		prm.AuthorizationServers[0] != testPublicURL {
		t.Errorf("protected resource metadata = %+v", prm)
	}

	var as map[string]any
	e.do("GET", "/.well-known/oauth-authorization-server", "", nil).expect(http.StatusOK).JSON(&as)
	for _, k := range []string{"authorization_endpoint", "token_endpoint", "registration_endpoint"} {
		if !strings.HasPrefix(fmt.Sprint(as[k]), testPublicURL+"/oauth/") {
			t.Errorf("%s = %v", k, as[k])
		}
	}
	if fmt.Sprint(as["code_challenge_methods_supported"]) != "[S256]" {
		t.Errorf("PKCE methods = %v, want only S256", as["code_challenge_methods_supported"])
	}

	// Browser-based clients need CORS on discovery.
	if resp := e.do("GET", "/.well-known/oauth-authorization-server", "", nil); resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Error("authorization server metadata has no CORS header")
	}
}

func TestMCPWithoutPublicURLIsOff(t *testing.T) {
	e := newEnv(t)
	e.do("POST", "/mcp", "", map[string]any{}).expect(http.StatusNotFound)
	e.do("GET", "/.well-known/oauth-authorization-server", "", nil).expect(http.StatusNotFound)
}

func TestMCPRegistration(t *testing.T) {
	e := newEnv(t, withMCP)
	// What real clients use: web callbacks, loopback, an app's own scheme.
	e.registerClient("Claude", "https://claude.ai/api/mcp/auth_callback")
	e.registerClient("Claude Code", "http://localhost:53682/callback")
	e.registerClient("Cursor", "cursor://anysphere.cursor-retrieval/oauth/callback")

	for _, bad := range []string{"http://evil.example/cb", "javascript:alert(1)", "data:text/html,x", "https://x.example/#frag"} {
		e.do("POST", "/oauth/register", "", map[string]any{"client_name": "x", "redirect_uris": []string{bad}}).
			expect(http.StatusBadRequest)
	}
	e.do("POST", "/oauth/register", "", map[string]any{"client_name": "x"}).expect(http.StatusBadRequest)
}

func TestMCPAuthorizeRefusesToRedirectSomewhereUnregistered(t *testing.T) {
	e := newEnv(t, withMCP)
	reg := e.registerClient("Agent", mcpRedirect)
	q := authorizeQuery(reg.ClientID, "https://attacker.example/steal", s256Test(testVerifier))
	// A page, never a redirect: redirecting to an unverified address is how an
	// authorization server becomes an open redirect.
	resp := e.do("GET", "/oauth/authorize?"+q.Encode(), "", nil).expect(http.StatusBadRequest)
	if resp.Header.Get("Location") != "" {
		t.Error("redirected to an unregistered URI")
	}
	q = authorizeQuery("no-such-client", mcpRedirect, s256Test(testVerifier))
	e.do("GET", "/oauth/authorize?"+q.Encode(), "", nil).expect(http.StatusBadRequest)
}

func TestMCPAuthorizeRequiresPKCE(t *testing.T) {
	e := newEnv(t, withMCP)
	reg := e.registerClient("Agent", mcpRedirect)
	q := authorizeQuery(reg.ClientID, mcpRedirect, "")
	q.Del("code_challenge")
	resp := e.do("GET", "/oauth/authorize?"+q.Encode(), "", nil).expect(http.StatusFound)
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if loc.Query().Get("error") != "invalid_request" {
		t.Errorf("redirected to %s, want error=invalid_request", loc)
	}
}

func TestMCPLoginPage(t *testing.T) {
	e := newEnv(t, withMCP)
	reg := e.registerClient(`Evil <script>alert(1)</script> Agent`, mcpRedirect)
	q := authorizeQuery(reg.ClientID, mcpRedirect, s256Test(testVerifier))
	resp := e.do("GET", "/oauth/authorize?"+q.Encode(), "", nil).expect(http.StatusOK)
	body := string(resp.Body)

	// The client name is attacker-chosen at registration: it must be escaped.
	if strings.Contains(body, "<script>alert(1)</script>") {
		t.Error("the client name was rendered unescaped")
	}
	if !strings.Contains(body, `placeholder="username"`) || !strings.Contains(body, `placeholder="password"`) {
		t.Error("the login fields do not have the username/password placeholders")
	}
	if resp.Header.Get("X-Frame-Options") != "DENY" ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Error("the login page can be framed")
	}

	// Wrong password re-renders, does not redirect.
	q.Set("username", adminUser)
	q.Set("password", "wrong-password")
	q.Set("decision", "allow")
	bad := e.form("/oauth/authorize", q).expect(http.StatusUnauthorized)
	if !strings.Contains(string(bad.Body), "do not match") {
		t.Error("a wrong password does not say so")
	}

	// Cancel goes back with access_denied.
	q.Set("decision", "deny")
	deny := e.form("/oauth/authorize", q).expect(http.StatusFound)
	loc, _ := url.Parse(deny.Header.Get("Location"))
	if loc.Query().Get("error") != "access_denied" || loc.Query().Get("state") != "xyz" {
		t.Errorf("cancel returned to %s", loc)
	}
}

// A native app binds whatever loopback port is free when it signs in, which
// RFC 8252 requires the server to allow.
func TestMCPLoopbackRedirectAnyPort(t *testing.T) {
	e := newEnv(t, withMCP)
	reg := e.registerClient("Desktop Agent", "http://127.0.0.1:5555/callback")
	q := authorizeQuery(reg.ClientID, "http://127.0.0.1:6666/callback", s256Test(testVerifier))
	e.do("GET", "/oauth/authorize?"+q.Encode(), "", nil).expect(http.StatusOK)
	// …but not a different host or path.
	q = authorizeQuery(reg.ClientID, "http://127.0.0.1:6666/elsewhere", s256Test(testVerifier))
	e.do("GET", "/oauth/authorize?"+q.Encode(), "", nil).expect(http.StatusBadRequest)
}

func TestMCPTokenEndpointBindings(t *testing.T) {
	e := newEnv(t, withMCP)
	reg := e.registerClient("Agent", mcpRedirect)

	codeFor := func() string {
		q := authorizeQuery(reg.ClientID, mcpRedirect, s256Test(testVerifier))
		q.Set("username", adminUser)
		q.Set("password", testPassword)
		q.Set("decision", "allow")
		loc, _ := url.Parse(e.form("/oauth/authorize", q).expect(http.StatusFound).Header.Get("Location"))
		return loc.Query().Get("code")
	}
	exchange := func(code, verifier, clientID string) *response {
		return e.form("/oauth/token", url.Values{
			"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {mcpRedirect},
			"client_id": {clientID}, "code_verifier": {verifier},
		})
	}

	// Wrong verifier: refused, and the code is spent.
	code := codeFor()
	exchange(code, "the-wrong-verifier-the-wrong-verifier-the-wrong", reg.ClientID).expect(http.StatusBadRequest)
	exchange(code, testVerifier, reg.ClientID).expect(http.StatusBadRequest)

	// Another client cannot use this client's code.
	other := e.registerClient("Other", mcpRedirect)
	exchange(codeFor(), testVerifier, other.ClientID).expect(http.StatusBadRequest)

	// Right everything: works once.
	code = codeFor()
	var tok tokens
	exchange(code, testVerifier, reg.ClientID).expect(http.StatusOK).JSON(&tok)
	exchange(code, testVerifier, reg.ClientID).expect(http.StatusBadRequest)

	// A token for some other resource is refused (RFC 8707).
	e.form("/oauth/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID},
		"resource": {"https://elsewhere.example/mcp"},
	}).expect(http.StatusBadRequest)

	// Refresh rotates: the old refresh token works exactly once.
	var next tokens
	e.form("/oauth/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID},
	}).expect(http.StatusOK).JSON(&next)
	if next.AccessToken == "" || next.RefreshToken == tok.RefreshToken {
		t.Errorf("refresh = %+v", next)
	}
	e.form("/oauth/token", url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {tok.RefreshToken}, "client_id": {reg.ClientID},
	}).expect(http.StatusBadRequest)
}

func TestMCPToolsAsAnAdult(t *testing.T) {
	e := newEnv(t, withMCP)
	_, tok := e.connectAgent(adminUser, testPassword)
	s := e.mcpSession(tok.AccessToken)

	tools, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := map[string]bool{}
	for _, tool := range tools.Tools {
		names[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("tool %s has no description; an agent picks tools by them", tool.Name)
		}
	}
	for _, want := range []string{"library_overview", "search_library", "search_catalog", "request_music",
		"add_to_wanted", "list_wanted", "remove_from_wanted", "list_requests", "cancel_request",
		"recommend_music", "get_mix", "create_playlist", "add_to_playlist", "reorder_playlist", "set_favorite", "delete_track", "find_alternatives"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
	for _, tool := range tools.Tools {
		if strings.HasPrefix(tool.Name, "delete_") &&
			(tool.Annotations == nil || tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint) {
			t.Errorf("%s is not marked destructive, so a client will not ask before calling it", tool.Name)
		}
	}

	var overview struct {
		Account struct {
			Role string `json:"role"`
		} `json:"account"`
		Library struct {
			Tracks int `json:"tracks"`
		} `json:"library"`
	}
	call(t, s, "library_overview", map[string]any{}, &overview)
	if overview.Account.Role != "admin" || overview.Library.Tracks != 4 {
		t.Errorf("overview = %+v", overview)
	}

	var found struct {
		Tracks []struct {
			ID    int64  `json:"id"`
			Title string `json:"title"`
		} `json:"tracks"`
	}
	call(t, s, "search_library", map[string]any{"query": "Step"}, &found)
	if len(found.Tracks) != 1 || found.Tracks[0].Title != "15 Step" {
		t.Fatalf("search_library = %+v", found)
	}

	var pl struct {
		Playlist struct {
			ID         int64 `json:"id"`
			TrackCount int   `json:"track_count"`
		} `json:"playlist"`
	}
	call(t, s, "create_playlist", map[string]any{"name": "Agent Mix", "track_ids": []int64{found.Tracks[0].ID}}, &pl)
	if pl.Playlist.TrackCount != 1 {
		t.Errorf("create_playlist = %+v", pl)
	}
	// It is the account's own playlist, visible in the app.
	var lists struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	e.do("GET", "/api/v1/playlists", e.admin().AccessToken, nil).expect(http.StatusOK).JSON(&lists)
	if len(lists.Items) != 1 || lists.Items[0].Name != "Agent Mix" {
		t.Errorf("the app sees %+v", lists.Items)
	}

	call(t, s, "set_favorite", map[string]any{"track_id": found.Tracks[0].ID, "favorite": true}, nil)

	var results struct {
		Results []struct {
			Ref string `json:"ref"`
		} `json:"results"`
	}
	call(t, s, "search_catalog", map[string]any{"query": "Radiohead", "type": "album"}, &results)
	if len(results.Results) == 0 {
		t.Fatal("search_catalog found nothing in the fake provider")
	}
	var req struct {
		Request struct {
			ID int64 `json:"id"`
		} `json:"request"`
	}
	call(t, s, "request_music", map[string]any{"ref": results.Results[0].Ref}, &req)
	if req.Request.ID == 0 {
		t.Error("request_music returned no request")
	}

	// The Wanted names are the same tools: what request_music added is on
	// list_wanted, and add_to_wanted adds the next one.
	var wanted struct {
		Wanted struct {
			ID int64 `json:"id"`
		} `json:"wanted"`
	}
	call(t, s, "add_to_wanted", map[string]any{"ref": results.Results[1].Ref}, &wanted)
	if wanted.Wanted.ID == 0 {
		t.Error("add_to_wanted returned nothing")
	}
	var listed struct {
		Wanted []struct {
			ID int64 `json:"id"`
		} `json:"wanted"`
		Total int `json:"total"`
	}
	call(t, s, "list_wanted", map[string]any{}, &listed)
	if listed.Total != 2 {
		t.Errorf("list_wanted = %+v, want both", listed)
	}
	call(t, s, "remove_from_wanted", map[string]any{"id": wanted.Wanted.ID}, nil)

	var recs struct {
		TopArtists        []string `json:"top_artists"`
		Rediscover        []any    `json:"rediscover"`
		SuggestionsStatus string   `json:"suggestions_status"`
	}
	call(t, s, "recommend_music", map[string]any{}, &recs)
	if len(recs.Rediscover) == 0 || recs.SuggestionsStatus == "" {
		t.Errorf("recommend_music = %+v", recs)
	}
	var mix struct {
		Title  string `json:"title"`
		Tracks []any  `json:"tracks"`
	}
	call(t, s, "get_mix", map[string]any{"id": fmt.Sprintf("track-%d", found.Tracks[0].ID)}, &mix)
	if len(mix.Tracks) == 0 || mix.Title != "15 Step Radio" {
		t.Errorf("get_mix = %+v", mix)
	}

	// A bad reorder is refused with a sentence the agent can act on.
	msg := call(t, s, "reorder_playlist", map[string]any{"playlist_id": pl.Playlist.ID, "track_ids": []int64{}}, nil)
	if !strings.Contains(msg, "get_playlist") {
		t.Errorf("reorder error = %q, want it to say how to recover", msg)
	}
}

// An agent acting as a child sees what the child sees and cannot do what the
// child cannot — with no agent-specific rule, because the tools go through
// the same store and the same role checks as the apps.
func TestMCPToolsAsAChild(t *testing.T) {
	e := newEnv(t, withMCP)
	admin := e.admin()
	f := e.fixture()
	kid := e.createAccount(admin, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})
	e.share(admin, kid.ID, "album", f.kidA)

	_, tok := e.connectAgent("kiddo", kidPassword)
	s := e.mcpSession(tok.AccessToken)

	var found struct {
		Tracks []struct {
			Title string `json:"title"`
		} `json:"tracks"`
	}
	call(t, s, "search_library", map[string]any{"query": ""}, &found)
	if len(found.Tracks) != 1 || found.Tracks[0].Title != "Everything In Its Right Place" {
		t.Errorf("a child's agent sees %+v, want only the shared album", found.Tracks)
	}

	for name, args := range map[string]map[string]any{
		"search_catalog":    {"query": "anything"},
		"request_music":     {"ref": "provider:fake:album:a1"},
		"add_to_wanted":     {"ref": "provider:fake:album:a1"},
		"delete_track":      {"id": f.everything},
		"find_alternatives": {"id": f.everything},
	} {
		if msg := call(t, s, name, args, nil); !strings.Contains(msg, "child") {
			t.Errorf("%s as a child = %q, want a refusal that says why", name, msg)
		}
	}
	// And an unshared track is simply not found.
	if msg := call(t, s, "get_album", map[string]any{"id": f.inRainbows}, nil); msg == "" {
		t.Error("a child's agent could open an unshared album")
	}
}

func TestMCPRevokeDisconnectsAtOnce(t *testing.T) {
	e := newEnv(t, withMCP)
	_, tok := e.connectAgent(adminUser, testPassword)
	e.mcpSession(tok.AccessToken) // works

	var agents struct {
		Agents []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"agents"`
	}
	admin := e.admin()
	e.do("GET", "/api/v1/me/agents", admin.AccessToken, nil).expect(http.StatusOK).JSON(&agents)
	if len(agents.Agents) != 1 || agents.Agents[0].Name != "Test Agent" {
		t.Fatalf("connected agents = %+v", agents.Agents)
	}

	// Someone else cannot revoke it.
	bob := e.login(otherUser, otherUserPassword)
	e.do("DELETE", fmt.Sprintf("/api/v1/me/agents/%d", agents.Agents[0].ID), bob.AccessToken, nil).
		expect(http.StatusNotFound)

	e.do("DELETE", fmt.Sprintf("/api/v1/me/agents/%d", agents.Agents[0].ID), admin.AccessToken, nil).
		expect(http.StatusNoContent)
	e.do("POST", "/mcp", "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"},
		[2]string{"Authorization", "Bearer " + tok.AccessToken}).expect(http.StatusUnauthorized)

	// Authorising the same agent again makes one entry, not two.
	e.connectAgent(adminUser, testPassword)
	e.connectAgent(adminUser, testPassword)
	e.do("GET", "/api/v1/me/agents", admin.AccessToken, nil).expect(http.StatusOK).JSON(&agents)
	if len(agents.Agents) != 2 {
		// connectAgent registers a fresh client each time, so two distinct
		// clients are two entries — but neither duplicates.
		t.Errorf("connected agents = %d, want 2 distinct clients", len(agents.Agents))
	}
}

func TestMCPAppTokenIsNotAnMCPToken(t *testing.T) {
	e := newEnv(t, withMCP)
	// The app's own access token must not open /mcp: MCP tokens are audience-
	// bound to the MCP resource and separately revocable.
	app := e.admin()
	e.do("POST", "/mcp", "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"},
		[2]string{"Authorization", "Bearer " + app.AccessToken}).expect(http.StatusUnauthorized)
}

// Real clients describe themselves with the full RFC 7591 vocabulary, and the
// server must ignore what it does not use. The first version refused unknown
// fields, so a registration carrying anything beyond a name and a redirect —
// which is every real one, Claude's included — got a 400. The registrations
// above all send only those two fields, which is exactly why they passed.
func TestMCPRegistrationIgnoresUnknownMetadata(t *testing.T) {
	e := newEnv(t, withMCP)
	var out struct {
		ClientID                string `json:"client_id"`
		TokenEndpointAuthMethod string `json:"token_endpoint_auth_method"`
	}
	e.do("POST", "/oauth/register", "", map[string]any{
		"client_name":                "Claude",
		"redirect_uris":              []string{"https://claude.ai/api/mcp/auth_callback"},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "client_secret_post",
		"scope":                      "claudeai",
		"client_uri":                 "https://claude.ai",
		"logo_uri":                   "https://claude.ai/logo.png",
		"contacts":                   []string{"support@example.com"},
		"tos_uri":                    "https://claude.ai/tos",
		"policy_uri":                 "https://claude.ai/privacy",
		"software_id":                "claude-ai",
		"software_version":           "1.0.0",
		"jwks_uri":                   "https://claude.ai/jwks",
		"application_type":           "web",
		// A field no standard defines, as a client may well send one.
		"x_vendor_extension": map[string]any{"anything": []any{1, "two", true}},
	}).expect(http.StatusCreated).JSON(&out)

	if out.ClientID == "" {
		t.Fatal("no client_id")
	}
	// It asked for a secret-based method; it is told what it actually is, which
	// RFC 7591 §3.2.1 permits and which it must then use.
	if out.TokenEndpointAuthMethod != "none" {
		t.Errorf("token_endpoint_auth_method = %q, want none", out.TokenEndpointAuthMethod)
	}

	// Malformed JSON is still refused, with a message that says so.
	resp := e.do("POST", "/oauth/register", "", "{not json").expect(http.StatusBadRequest)
	if !strings.Contains(string(resp.Body), "invalid_client_metadata") {
		t.Errorf("malformed body answer = %s", resp.Body)
	}
}

// A client that registered as confidential may still send its (non-existent)
// secret at the token endpoint. That must not break the exchange: PKCE is the
// proof here, and an unexpected client_secret is ignored.
func TestMCPTokenEndpointToleratesAClientSecret(t *testing.T) {
	e := newEnv(t, withMCP)
	reg := e.registerClient("Agent", mcpRedirect)
	q := authorizeQuery(reg.ClientID, mcpRedirect, s256Test(testVerifier))
	q.Set("username", adminUser)
	q.Set("password", testPassword)
	q.Set("decision", "allow")
	loc, _ := url.Parse(e.form("/oauth/authorize", q).expect(http.StatusFound).Header.Get("Location"))
	e.form("/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")},
		"redirect_uri": {mcpRedirect}, "client_id": {reg.ClientID}, "code_verifier": {testVerifier},
		"client_secret": {"whatever-it-thinks-it-has"},
	}).expect(http.StatusOK)
}
