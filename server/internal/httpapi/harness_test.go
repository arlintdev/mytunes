package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	_ "image/jpeg"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/austinarlint/mytunes/server/internal/artwork"
	"github.com/austinarlint/mytunes/server/internal/auth"
	"github.com/austinarlint/mytunes/server/internal/catalog"
	"github.com/austinarlint/mytunes/server/internal/config"
	"github.com/austinarlint/mytunes/server/internal/httpapi"
	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/oidc"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/provider/fake"
	"github.com/austinarlint/mytunes/server/internal/provider/manual"
	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/testaudio"
	"github.com/austinarlint/mytunes/server/internal/trash"
	"github.com/austinarlint/mytunes/server/internal/video"
)

const (
	testPassword      = "a-good-test-password"
	adminUser         = "austin"
	otherUser         = "bob"
	otherUserPassword = "bobs-test-password"
)

// env is a fully wired server under test.
type env struct {
	t        *testing.T
	srv      *httptest.Server
	api      *httpapi.Server
	store    *store.Store
	scanner  *library.Scanner
	fake     *fake.Provider
	songs    *songProvider
	testCat  *testCatalog
	limiter  *auth.LoginLimiter
	remover  *library.Remover
	videos   *video.Fetcher
	musicDir string
	trashDir string
	cfg      *config.Config

	// Track ids from the fixture library, in album order.
	trackIDs []int64
	albumID  int64
	artistID int64
}

// newEnv builds a server with a fake provider over a scanned fixture library.
//
// Options adjust the config before the router is built, which is the only
// point some settings can be changed at: routes that exist conditionally — the
// loudness analyser's, for instance — are registered once in Handler(), so
// setting the field afterwards would leave the route unregistered and the test
// asserting on a 404 it caused itself.
func newEnv(t *testing.T, opts ...func(*config.Config)) *env {
	t.Helper()
	ctx := context.Background()

	musicDir := t.TempDir()
	dataDir := t.TempDir()
	writeFixtureLibrary(t, musicDir)

	st, err := store.Open(ctx, filepath.Join(dataDir, "mytunes.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, err := st.CreateUser(ctx, adminUser, cachedHash(t, testPassword), "Austin", true); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st.CreateUser(ctx, otherUser, cachedHash(t, otherUserPassword), "Bob", false); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	cfg := &config.Config{
		MusicRoot:       musicDir,
		DataDir:         dataDir,
		ArtworkCache:    filepath.Join(dataDir, "artwork"),
		AccessTokenTTL:  time.Hour,
		RefreshTokenTTL: 30 * 24 * time.Hour,
		StreamTokenTTL:  time.Hour,
		RefreshGrace:    10 * time.Second,
		ProviderName:    fake.Name,
		TrashDir:        filepath.Join(dataDir, "trash"),
		TrashRetention:  30 * 24 * time.Hour,
	}

	for _, opt := range opts {
		opt(cfg)
	}
	st.SetLoudnessTarget(cfg.LoudnessTargetLUFS)

	signer, err := auth.NewSigner([]byte("a-sufficiently-long-test-jwt-secret"), cfg.AccessTokenTTL)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	streamSigner, err := auth.NewStreamSigner([]byte("a-test-stream-secret"), cfg.StreamTokenTTL)
	if err != nil {
		t.Fatalf("NewStreamSigner: %v", err)
	}

	fakeProv := fake.New().Seed(
		fake.Album{ID: "a1", Title: "Amnesiac", Artist: "Radiohead", Year: 2001, MBID: "mbid-amnesiac", ArtURL: "https://example.test/amnesiac.jpg"},
		fake.Album{ID: "a2", Title: "In Rainbows", Artist: "Radiohead", Year: 2007, MBID: "mbid-rainbows"},
		fake.Album{ID: "a3", Title: "Geogaddi", Artist: "Boards of Canada", Year: 2002, MBID: "mbid-geogaddi"},
	)
	registry := provider.NewRegistry()
	if err := registry.Register(fakeProv); err != nil {
		t.Fatalf("Register(fake): %v", err)
	}
	if err := registry.Register(manual.New()); err != nil {
		t.Fatalf("Register(manual): %v", err)
	}
	// A songs-only provider, for wants that fall back to single songs.
	var songs *songProvider
	for _, n := range cfg.ProviderNames {
		if n == songProviderName {
			songs = newSongProvider()
			if err := registry.Register(songs); err != nil {
				t.Fatalf("Register(songs): %v", err)
			}
		}
	}
	if err := registry.SetActive(fake.Name); err != nil {
		t.Fatalf("SetActive: %v", err)
	}

	artCache, err := artwork.NewCache(cfg.ArtworkCache)
	if err != nil {
		t.Fatalf("artwork.NewCache: %v", err)
	}

	quiet := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))

	// Deleting moves audio out of the music root and into this bin, which the
	// scan tick sweeps once the retention is up.
	bin := trash.New(cfg.TrashDir, musicDir, cfg.TrashRetention, quiet)
	remover := library.NewRemover(st, bin, musicDir, quiet)

	scanner := library.NewScanner(st, musicDir, quiet).WithSweeper(remover).WithTrackDeleter(remover)
	if _, err := scanner.Scan(ctx); err != nil {
		t.Fatalf("initial scan: %v", err)
	}

	oidcRegistry, err := oidc.NewRegistry(cfg.PublicURL, cfg.OIDCProviders)
	if err != nil {
		t.Fatalf("oidc.NewRegistry: %v", err)
	}

	var videos *video.Fetcher
	if cfg.Videos {
		videos = video.New(st, cfg.YTDLURL, cfg.YTDLToken, musicDir, cfg.VideoMaxHeight, quiet)
	}

	// An in-memory catalog, off unless the test's config turns it on.
	testCat := newTestCatalog()
	catalogs, err := catalog.NewService(ctx, st, quiet, cfg.Catalogs, testCat)
	if err != nil {
		t.Fatalf("catalog.NewService: %v", err)
	}

	limiter := auth.NewLoginLimiter()
	apiServer, err := httpapi.New(httpapi.Deps{
		Catalogs:     catalogs,
		Store:        st,
		Signer:       signer,
		StreamSigner: streamSigner,
		Limiter:      limiter,
		Registry:     registry,
		Scanner:      scanner,
		Remover:      remover,
		Artwork:      artCache,
		OIDC:         oidcRegistry,
		Videos:       videos,
		Config:       cfg,
		Logger:       quiet,
	})
	if err != nil {
		t.Fatalf("httpapi.New: %v", err)
	}

	srv := httptest.NewServer(apiServer.Handler())
	t.Cleanup(srv.Close)
	// Before the store closes: background work still writes to it.
	t.Cleanup(apiServer.Wait)

	e := &env{
		t: t, srv: srv, api: apiServer, store: st, scanner: scanner, fake: fakeProv, songs: songs, testCat: testCat,
		limiter: limiter, remover: remover, videos: videos,
		musicDir: musicDir, trashDir: cfg.TrashDir, cfg: cfg,
	}

	album, err := st.FindAlbum(ctx, "Radiohead", "In Rainbows")
	if err != nil {
		t.Fatalf("FindAlbum: %v", err)
	}
	e.albumID = album.ID
	e.artistID = album.ArtistID

	tracks, err := st.AlbumTracks(ctx, 1, album.ID)
	if err != nil {
		t.Fatalf("AlbumTracks: %v", err)
	}
	for _, tr := range tracks {
		e.trackIDs = append(e.trackIDs, tr.ID)
	}
	return e
}

// fixtureTrackBytes is the exact content of the first fixture track, so range
// tests can assert on real bytes.
var fixtureTrackBytes []byte

func writeFixtureLibrary(t *testing.T, root string) {
	t.Helper()

	write := func(rel string, data []byte) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	// A FLAC large enough that byte ranges are interesting: the STREAMINFO is
	// real, and the padding block pushes it past 64 KiB.
	first := testaudio.FLAC(44100, 44100*238, 2, testaudio.Tags{
		Title: "15 Step", Artist: "Radiohead", AlbumArtist: "Radiohead",
		Album: "In Rainbows", Track: 1, Disc: 1, Year: 2007,
	})
	first = append(first, bytes.Repeat([]byte{0xa5}, 100_000)...)
	fixtureTrackBytes = first

	write("Radiohead/In Rainbows/01 - 15 Step.flac", first)
	write("Radiohead/In Rainbows/02 - Bodysnatchers.flac", testaudio.FLAC(44100, 44100*242, 2, testaudio.Tags{
		Title: "Bodysnatchers", Artist: "Radiohead", AlbumArtist: "Radiohead",
		Album: "In Rainbows", Track: 2, Disc: 1, Year: 2007,
	}))
	write("Radiohead/In Rainbows/cover.jpg", testaudio.JPEG(900, 900, color.RGBA{R: 180, G: 40, B: 40, A: 255}))

	write("Radiohead/Kid A/01 - Everything.mp3", testaudio.MP3(testaudio.MP3Options{
		Frames: 400, BitrateKbps: 192, SampleRate: 44100, Xing: true,
		Tags: testaudio.Tags{Title: "Everything In Its Right Place", Artist: "Radiohead",
			AlbumArtist: "Radiohead", Album: "Kid A", Track: 1, Year: 2000},
	}))

	write("Aphex Twin/Drukqs/01 - Jynweythek.flac", testaudio.FLAC(44100, 44100*90, 2, testaudio.Tags{
		Title: "Jynweythek", Artist: "Aphex Twin", AlbumArtist: "Aphex Twin",
		Album: "Drukqs", Track: 1, Year: 2001,
	}))
}

// cachedHash returns a real bcrypt hash of password, computed once per test
// binary. The hashes must be genuine — the login tests verify against them —
// but cost 12 is deliberately slow, and recomputing the same two hashes for
// every test environment dominated the suite's runtime.
func cachedHash(t *testing.T, password string) string {
	t.Helper()
	hashCacheMu.Lock()
	defer hashCacheMu.Unlock()

	if h, ok := hashCache[password]; ok {
		return h
	}
	h, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	hashCache[password] = h
	return h
}

var (
	hashCacheMu sync.Mutex
	hashCache   = map[string]string{}
)

// --- request helpers --------------------------------------------------------

type response struct {
	t      *testing.T
	Status int
	Header http.Header
	Body   []byte
}

// JSON decodes the body into v.
func (r *response) JSON(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		r.t.Fatalf("decoding response body %q: %v", truncate(r.Body), err)
	}
}

// expect asserts the status code, printing the error envelope when it differs.
func (r *response) expect(status int) *response {
	r.t.Helper()
	if r.Status != status {
		r.t.Fatalf("status = %d, want %d (body: %s)", r.Status, status, truncate(r.Body))
	}
	return r
}

// expectError asserts both the status and the contract error code (§7).
func (r *response) expectError(status int, code string) *response {
	r.t.Helper()
	r.expect(status)

	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	r.JSON(&env)
	if env.Error.Code != code {
		r.t.Errorf("error code = %q, want %q (message: %q)",
			env.Error.Code, code, env.Error.Message)
	}
	if env.Error.Message == "" {
		r.t.Error("the error envelope carries no message")
	}
	return r
}

func truncate(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 500 {
		return s[:500] + "..."
	}
	return s
}

// do issues a request against the test server.
//
// token, when non-empty, is sent as a Bearer access token.
func (e *env) do(method, path, token string, body any, headers ...[2]string) *response {
	e.t.Helper()

	var rdr io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rdr = strings.NewReader(b)
		case []byte:
			rdr = bytes.NewReader(b)
		default:
			buf, err := json.Marshal(b)
			if err != nil {
				e.t.Fatalf("encoding request body: %v", err)
			}
			rdr = bytes.NewReader(buf)
		}
	}

	req, err := http.NewRequest(method, e.srv.URL+path, rdr)
	if err != nil {
		e.t.Fatalf("building request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, h := range headers {
		req.Header.Set(h[0], h[1])
	}

	// Do not follow redirects: some tests assert on the 302 itself.
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("reading response body: %v", err)
	}
	return &response{t: e.t, Status: resp.StatusCode, Header: resp.Header, Body: data}
}

// session is the shape of a login or refresh response.
type session struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	User         struct {
		ID          int64  `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		IsAdmin     bool   `json:"is_admin"`
	} `json:"user"`
}

// login authenticates and returns the session.
func (e *env) login(username, password string) session {
	e.t.Helper()
	resp := e.do("POST", "/api/v1/auth/login", "", map[string]string{
		"username": username, "password": password,
	}).expect(http.StatusOK)

	var s session
	resp.JSON(&s)
	if s.AccessToken == "" || s.RefreshToken == "" {
		e.t.Fatalf("login returned an incomplete session: %+v", s)
	}
	return s
}

// admin logs in as the admin user.
func (e *env) admin() session { return e.login(adminUser, testPassword) }

// streamToken fetches a signed media token.
func (e *env) streamToken(accessToken string) string {
	e.t.Helper()
	resp := e.do("POST", "/api/v1/stream-token", accessToken, nil).expect(http.StatusOK)
	var body struct {
		Token     string `json:"token"`
		ExpiresIn int    `json:"expires_in"`
	}
	resp.JSON(&body)
	if body.Token == "" {
		e.t.Fatal("stream-token returned an empty token")
	}
	return body.Token
}

// sub returns a view of the harness bound to a subtest's *testing.T, so a
// failed assertion is attributed to the subtest and FailNow stops that subtest
// rather than its parent.
func (e *env) sub(t *testing.T) *env {
	clone := *e
	clone.t = t
	return &clone
}

// srvCtx is a background context for direct store access in tests.
func (e *env) srvCtx() context.Context { return context.Background() }

// removeFile deletes a file from the fixture library.
func removeFile(path string) error { return os.Remove(path) }

// jpegSize decodes just enough of an image to report its dimensions.
func jpegSize(data []byte) (w, h int, err error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, err
	}
	return cfg.Width, cfg.Height, nil
}

// countFiles counts regular files under dir, recursively.
func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", dir, err)
	}
	return n
}

// addTrack drops a new album into the fixture library mid-test.
func addTrack(t *testing.T, root string) {
	t.Helper()
	path := filepath.Join(root, "Thom Yorke", "Tomorrow's Modern Boxes", "01 - Tomorrow's Modern Boxes.flac")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	data := testaudio.FLAC(44100, 44100*180, 2, testaudio.Tags{
		Title: "Tomorrow's Modern Boxes", Artist: "Thom Yorke",
		AlbumArtist: "Thom Yorke", Album: "Tomorrow's Modern Boxes",
		Track: 1, Year: 2014,
	})
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}
