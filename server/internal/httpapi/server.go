// Package httpapi implements the HTTP surface described in docs/API.md.
//
// Nothing in this package knows which acquisition provider is configured. It
// talks to provider.Registry through the provider.Provider interface, and the
// only provider-shaped value that reaches a response is the opaque `ref`.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/artwork"
	"github.com/austinarlint/mytunes/server/internal/auth"
	"github.com/austinarlint/mytunes/server/internal/catalog"
	"github.com/austinarlint/mytunes/server/internal/config"
	"github.com/austinarlint/mytunes/server/internal/discover"
	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/oidc"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/recommend"
	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/video"
	"github.com/austinarlint/mytunes/server/internal/web"
)

// APIPrefix is the versioned base path for every JSON endpoint.
const APIPrefix = "/api/v1"

// Deps are the collaborators a Server needs.
type Deps struct {
	Store        *store.Store
	Signer       *auth.Signer
	StreamSigner *auth.StreamSigner
	Limiter      *auth.LoginLimiter
	Registry     *provider.Registry
	Scanner      *library.Scanner
	// Remover serves DELETE /library/tracks/{id} and /library/albums/{id}.
	// Optional: without one those two routes answer 500 and everything else
	// works, which is what lets a test build the read-only API surface without
	// a trash bin on disk.
	Remover *library.Remover
	Artwork *artwork.Cache
	// OIDC is the configured sign-in providers. Optional: nil behaves as a
	// server with none, where username and password is the only way in.
	OIDC *oidc.Registry
	// Videos finds and fetches music videos. Optional: nil is a server
	// without them, where the routes that ask for one answer 404 and
	// /providers says videos are off.
	Videos *video.Fetcher
	// Catalogs are the music databases behind artist and album pages for
	// music not in the library. Optional: nil is a server with none, where
	// /catalogs lists nothing and the catalog routes answer 404.
	Catalogs *catalog.Service
	Config   *config.Config
	Logger   *slog.Logger
}

// Server holds the dependencies and builds the router.
type Server struct {
	Deps
	log *slog.Logger

	// refreshReplay answers a client whose concurrent refreshes raced with the
	// session the first of them produced. See refreshreplay.go.
	refreshReplay *refreshReplay

	// recs builds the home screen, mixes and suggestions, and caches them.
	recs *recommend.Engine

	// similar finds music like what people play, through the catalogs
	// (docs/API.md §21). Nil when there are no catalogs.
	similar *discover.Finder

	// radio holds the radio stations that are playing (docs/API.md §22).
	radio *radioStations
}

// New validates the dependencies and returns a Server.
func New(d Deps) (*Server, error) {
	switch {
	case d.Store == nil:
		return nil, errors.New("httpapi: store is required")
	case d.Signer == nil:
		return nil, errors.New("httpapi: signer is required")
	case d.StreamSigner == nil:
		return nil, errors.New("httpapi: stream signer is required")
	case d.Registry == nil:
		return nil, errors.New("httpapi: provider registry is required")
	case d.Artwork == nil:
		return nil, errors.New("httpapi: artwork cache is required")
	case d.Config == nil:
		return nil, errors.New("httpapi: config is required")
	}
	if d.Limiter == nil {
		d.Limiter = auth.NewLoginLimiter()
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Server{
		Deps:          d,
		log:           d.Logger,
		refreshReplay: newRefreshReplay(),
		recs:          recommend.New(d.Store, d.Registry, d.Logger),
		similar:       newFinder(d),
		radio:         newRadioStations(),
	}, nil
}

func newFinder(d Deps) *discover.Finder {
	if d.Catalogs == nil {
		return nil
	}
	return discover.New(d.Catalogs, d.Logger)
}

// handler is a handler that may fail; failures become contract error envelopes.
type handler func(http.ResponseWriter, *http.Request) error

// Handler builds the complete routing tree.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// --- unauthenticated ---
	//
	// /healthz is public by design (§8). The auth endpoints below are
	// unauthenticated because they *establish* a session: requiring a valid
	// access token to refresh one would defeat the point of refresh tokens.
	//
	// Health is served at both paths on purpose. §8 writes the endpoint as a
	// bare `/healthz`, but §7 gives the base URL as `https://<host>/api/v1`,
	// so a client that resolves the documented path against the documented
	// base lands on /api/v1/healthz — which is exactly what the iOS client
	// does. Meanwhile container and load-balancer probes conventionally want
	// the unprefixed path, which is what this image's HEALTHCHECK uses.
	// Answering both costs one line and removes the ambiguity.
	mux.Handle("GET /healthz", s.wrap(s.handleHealth))
	mux.Handle("GET "+APIPrefix+"/healthz", s.wrap(s.handleHealth))
	mux.Handle("POST "+APIPrefix+"/auth/login", s.wrap(s.handleLogin))
	mux.Handle("POST "+APIPrefix+"/auth/refresh", s.wrap(s.handleRefresh))
	mux.Handle("POST "+APIPrefix+"/auth/logout", s.wrap(s.handleLogout))

	// How this server can be signed in to, and the OIDC flow. All public: the
	// sign-in screen renders before anyone is signed in. See oidc.go.
	mux.Handle("GET "+APIPrefix+"/auth/methods", s.wrap(s.handleAuthMethods))
	mux.Handle("GET "+APIPrefix+"/auth/oidc/{provider}/start", s.wrap(s.handleOIDCStart))
	mux.Handle("GET "+APIPrefix+"/auth/oidc/{provider}/callback", s.wrap(s.handleOIDCCallback))
	mux.Handle("POST "+APIPrefix+"/auth/oidc/exchange", s.wrap(s.handleOIDCExchange))

	// --- authenticated JSON API (Bearer access token) ---
	api := func(method, path string, h handler) {
		mux.Handle(method+" "+APIPrefix+path, s.requireUser(s.wrap(h)))
	}

	api("GET", "/me", s.handleMe)
	// What changed since the client last looked, per area. Polled cheaply by
	// the apps so a list edited elsewhere — by an agent, another device, a
	// finishing download — updates without being reopened. See sync.go.
	api("GET", "/sync", s.handleSync)
	api("POST", "/stream-token", s.handleStreamToken)

	// Provider discovery. The client reads this after login and on resume and
	// builds its UI from the answer; see docs/PLUGINS.md.
	api("GET", "/providers", s.handleProviders)

	api("GET", "/search", s.handleSearch)

	// Wanted: music the user wants that is not in the library yet. It was
	// called "requests", and /requests stays, answering exactly as before, so
	// apps from before the rename keep working; /wanted is the same handlers
	// under the name the apps now use. The table, the JSON and the states are
	// unchanged. See docs/API.md §4.
	for _, base := range []string{"/wanted", "/requests"} {
		api("POST", base, s.handleCreateRequest)
		api("GET", base, s.handleListRequests)
		api("DELETE", base+"/{id}", s.handleCancelRequest)
	}

	// The home screen, mixes and recommendations from the library itself; see
	// home.go and internal/recommend.
	api("GET", "/home", s.handleHome)

	// Catalogs: artist pages for music not in the library (§20).
	api("GET", "/catalogs", s.handleListCatalogs)
	api("GET", "/catalog/search", s.handleCatalogSearch)
	api("GET", "/catalog/artist", s.handleCatalogArtist)
	api("GET", "/catalog/album", s.handleCatalogAlbum)
	api("GET", "/catalog/lookup", s.handleCatalogLookup)
	api("POST", "/catalog/want", s.handleCatalogWant)
	api("GET", "/mixes/{id}", s.handleGetMix)
	api("GET", "/discover/mixes/{id}", s.handleSimilarMix)
	api("POST", "/radio", s.handleStartRadio)
	api("POST", "/radio/{id}/next", s.handleRadioNext)
	api("DELETE", "/radio/{id}", s.handleStopRadio)
	api("GET", "/recommendations/rediscover", s.handleRediscover)
	api("GET", "/recommendations/suggestions", s.handleSuggestions)
	api("GET", "/library/artists/{id}/related", s.handleRelatedArtists)

	api("GET", "/library/artists", s.handleListArtists)
	api("GET", "/library/artists/{id}", s.handleGetArtist)
	api("GET", "/library/albums", s.handleListAlbums)
	api("GET", "/library/albums/{id}", s.handleGetAlbum)
	api("GET", "/library/tracks", s.handleListTracks)
	api("GET", "/library/favorites", s.handleListFavorites)

	// Other copies of a track the user already has. Takes a track id, not a
	// query, so the client never has to decide what "an alternative" means;
	// see alternatives.go.
	api("GET", "/library/tracks/{id}/alternatives", s.handleTrackAlternatives)

	// Music videos: ask for one song's, or a whole album's, and take one
	// away. Found and fetched in the background; see video.go.
	api("POST", "/library/tracks/{id}/video", s.handleRequestVideo)
	api("DELETE", "/library/tracks/{id}/video", s.handleDeleteVideo)
	api("POST", "/library/albums/{id}/videos", s.handleRequestAlbumVideos)

	// Deleting from the library. The audio moves to a trash directory under
	// the data directory and is swept after the retention; see delete.go.
	api("DELETE", "/library/tracks/{id}", s.handleDeleteTrack)
	api("DELETE", "/library/albums/{id}", s.handleDeleteAlbum)

	api("GET", "/playlists", s.handleListPlaylists)
	api("POST", "/playlists", s.handleCreatePlaylist)
	api("GET", "/playlists/{id}", s.handleGetPlaylist)
	api("PATCH", "/playlists/{id}", s.handlePatchPlaylist)
	api("DELETE", "/playlists/{id}", s.handleDeletePlaylist)
	api("POST", "/playlists/{id}/tracks", s.handleAddPlaylistTracks)
	api("DELETE", "/playlists/{id}/tracks/{track_id}", s.handleRemovePlaylistTrack)
	api("PUT", "/playlists/{id}/order", s.handleReorderPlaylist)

	api("PUT", "/tracks/{id}/favorite", s.handleSetFavorite)
	api("POST", "/history", s.handleHistory)
	api("POST", "/signals", s.handleSignal)

	// Playback handoff: see where you are listening and move it here, or send
	// it there. Everything rides the heartbeat a playing client already sends;
	// see playback.go for why there is no socket.
	api("PUT", "/playback/state", s.handleReportPlayback)
	api("GET", "/playback/devices", s.handleListDevices)
	api("POST", "/playback/transfer", s.handleTransferPlayback)
	api("DELETE", "/playback/devices/{device_id}", s.handleForgetDevice)

	// --- admin ---
	admin := func(method, path string, h handler) {
		mux.Handle(method+" "+APIPrefix+path, s.requireUser(s.requireAdmin(s.wrap(h))))
	}
	admin("POST", "/admin/scan", s.handleAdminScan)
	admin("GET", "/admin/catalogs", s.handleAdminCatalogs)
	admin("PUT", "/admin/catalogs", s.handleAdminSetCatalogs)

	// Family accounts: creating accounts and deciding what each child can
	// see. See accounts.go and docs/API.md §14.
	admin("GET", "/admin/users", s.handleListAccounts)
	admin("POST", "/admin/users", s.handleCreateAccount)
	admin("PATCH", "/admin/users/{id}", s.handleUpdateAccount)
	admin("DELETE", "/admin/users/{id}", s.handleDeleteAccount)
	admin("DELETE", "/admin/users/{id}/identities/{provider}", s.handleUnlinkIdentity)
	admin("GET", "/admin/users/{id}/shares", s.handleListShares)
	admin("POST", "/admin/users/{id}/shares", s.handleAddShare)
	admin("DELETE", "/admin/users/{id}/shares/{kind}/{target_id}", s.handleRemoveShare)
	admin("GET", "/admin/shares", s.handleSharedWith)

	// --- loudness analyser (shared worker key; see loudness.go) ---
	//
	// Registered only when a worker key is configured: a deployment that does
	// not run the analyser has no reason to expose the routes, and a route
	// that exists but can never authenticate is just a thing to probe.
	if s.Config != nil && s.Config.WorkerKey != "" {
		worker := func(method, path string, h handler) {
			mux.Handle(method+" "+APIPrefix+path, s.requireWorker(s.wrap(h)))
		}
		worker("GET", "/loudness/pending", s.handleLoudnessPending)
		worker("POST", "/loudness", s.handleLoudnessResults)
	}

	// --- media (signed stream token in the query string, or Bearer) ---
	//
	// AVPlayer cannot reliably attach headers, so these accept `?token=`.
	media := func(method, path string, h handler) {
		mux.Handle(method+" "+APIPrefix+path, s.requireMediaUser(s.wrap(h)))
	}
	media("GET", "/tracks/{id}/stream", s.handleStream)
	media("GET", "/tracks/{id}/video", s.handleVideo)
	media("HEAD", "/tracks/{id}/video", s.handleVideo)
	media("GET", "/albums/{id}/art", s.handleAlbumArt)
	media("GET", "/artists/{id}/art", s.handleArtistArt)
	media("GET", "/requests/{id}/art", s.handleRequestArt)
	media("GET", "/wanted/{id}/art", s.handleRequestArt)
	// HEAD on the stream endpoint lets a player learn the length and
	// Accept-Ranges before committing to a download.
	media("HEAD", "/tracks/{id}/stream", s.handleStream)

	// --- MCP for agents, and the OAuth server that guards it ---
	//
	// At the root, not under /api/v1: /mcp is what a person types into their
	// agent's "add connector" box, and the .well-known paths are fixed by RFC
	// 8414 and RFC 9728. Registered only with a public URL, because the issuer
	// and the resource are named by it. See mcp.go and mcpauth.go.
	if s.mcpEnabled() {
		mux.Handle("/mcp", withCORS(s.mcpHandler()))
		prm := withCORS(s.protectedResourceMetadata())
		mux.Handle("/.well-known/oauth-protected-resource", prm)
		mux.Handle("/.well-known/oauth-protected-resource/mcp", prm)
		mux.Handle("/.well-known/oauth-authorization-server",
			withCORS(onlyMethod(http.MethodGet, s.wrap(s.handleAuthServerMetadata))))
		mux.Handle("/oauth/register", withCORS(onlyMethod(http.MethodPost, s.wrap(s.handleOAuthRegister))))
		mux.Handle("/oauth/token", withCORS(onlyMethod(http.MethodPost, s.wrap(s.handleOAuthToken))))
		mux.Handle("/oauth/revoke", withCORS(onlyMethod(http.MethodPost, s.wrap(s.handleOAuthRevoke))))
		mux.Handle("GET /oauth/authorize", s.wrap(s.handleOAuthAuthorizeGet))
		mux.Handle("POST /oauth/authorize", s.wrap(s.handleOAuthAuthorizePost))
	}
	// Connected agents, for Settings in the apps. Always registered: an empty
	// list is the right answer on a server where MCP is off.
	// Deleting your own account, which the App Store requires of any app that
	// can create one (and the Family screen can).
	api("DELETE", "/me", s.handleDeleteMe)
	api("GET", "/me/agents", s.handleListAgents)
	api("DELETE", "/me/agents/{id}", s.handleRevokeAgent)

	// The server's own pages: the home page at /, where people download the
	// apps and find this server's address, and the web player at /app/. Static
	// files compiled into the binary; see internal/web.
	web.New().Register(mux)

	mux.Handle("/", s.wrap(func(w http.ResponseWriter, r *http.Request) error {
		return apierr.NotFound("no route for %s %s", r.Method, r.URL.Path)
	}))

	return s.recoverPanics(s.logRequests(mux))
}

// wrap adapts a fallible handler to http.Handler.
func (s *Server) wrap(h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			apierr.Write(w, r, err)
		}
	})
}

// --- JSON helpers -----------------------------------------------------------

// maxBodyBytes caps request bodies. Nothing this API accepts is large, and an
// unbounded decode is a free denial of service.
const maxBodyBytes = 1 << 20

func writeJSON(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil {
		return nil
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// The status line is already written, so this can only be logged.
		return nil
	}
	return nil
}

// decodeJSON reads a JSON body, rejecting unknown fields so that a client typo
// is an error rather than a silently ignored setting.
func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return apierr.BadRequest("a JSON body is required")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apierr.BadRequest("malformed JSON body: %v", err)
	}
	// Exactly one JSON value, please.
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return apierr.BadRequest("body must contain a single JSON object")
	}
	return nil
}

// pathInt reads a {name} path parameter as a positive integer.
func pathInt(r *http.Request, name string) (int64, error) {
	raw := r.PathValue(name)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, apierr.BadRequest("%s must be a positive integer, got %q", name, raw)
	}
	return id, nil
}

// queryInt reads an optional integer query parameter.
func queryInt(r *http.Request, name string, def int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, apierr.BadRequest("%s must be an integer, got %q", name, raw)
	}
	return n, nil
}

// queryID reads an optional positive-integer query parameter as *int64.
func queryID(r *http.Request, name string) (*int64, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return nil, apierr.BadRequest("%s must be a positive integer, got %q", name, raw)
	}
	return &n, nil
}

// queryBool reads an optional boolean query parameter.
func queryBool(r *http.Request, name string) (bool, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, apierr.BadRequest("%s must be true or false, got %q", name, raw)
	}
	return b, nil
}

// page reads limit/offset with the contract's defaults and caps.
func page(r *http.Request) (store.Page, error) {
	limit, err := queryInt(r, "limit", 0)
	if err != nil {
		return store.Page{}, err
	}
	offset, err := queryInt(r, "offset", 0)
	if err != nil {
		return store.Page{}, err
	}
	if limit < 0 {
		return store.Page{}, apierr.BadRequest("limit must not be negative")
	}
	if offset < 0 {
		return store.Page{}, apierr.BadRequest("offset must not be negative")
	}
	return store.Page{Limit: limit, Offset: offset}, nil
}

// listResponse is the `{"items": [...], "total": n}` envelope of §5.
type listResponse struct {
	Items any `json:"items"`
	Total int `json:"total"`
}

// storeError maps store sentinels onto contract error codes so handlers do not
// each re-derive the mapping.
func storeError(err error, what string, args ...any) error {
	subject := fmt.Sprintf(what, args...)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return apierr.NotFound("%s does not exist", subject)
	case errors.Is(err, store.ErrConflict):
		return apierr.Conflict("%s", err.Error())
	case errors.Is(err, store.ErrBadInput):
		return apierr.BadRequest("%s", err.Error())
	default:
		return apierr.Internal(err, "loading %s failed", subject)
	}
}

// --- URL construction -------------------------------------------------------
//
// Media URLs are returned without a token: the client appends the stream token
// it holds. Embedding one would bake an expiry into cached JSON.

func trackStreamURL(id int64) string {
	return fmt.Sprintf("%s/tracks/%d/stream", APIPrefix, id)
}

func trackVideoURL(id int64) string {
	return fmt.Sprintf("%s/tracks/%d/video", APIPrefix, id)
}

func albumArtURL(id int64) string {
	return fmt.Sprintf("%s/albums/%d/art", APIPrefix, id)
}

func artistArtURL(id int64) string {
	return fmt.Sprintf("%s/artists/%d/art", APIPrefix, id)
}

func requestArtURL(id int64) string {
	return fmt.Sprintf("%s/requests/%d/art", APIPrefix, id)
}
