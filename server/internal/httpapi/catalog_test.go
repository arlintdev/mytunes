package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/catalog"
	"github.com/austinarlint/mytunes/server/internal/config"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
)

// --- an in-memory catalog ----------------------------------------------------

type testCatalog struct {
	artists map[string]catalog.ArtistPage
	albums  map[string]catalog.AlbumPage
}

func ref(kind catalog.Kind, id string) string { return catalog.MakeRef("testcat", kind, id) }

func newTestCatalog() *testCatalog {
	rh := catalog.Artist{Ref: ref(catalog.KindArtist, "rh"), Name: "Radiohead", MBID: "mb-radiohead"}
	tr := func(title, album string) catalog.Track {
		return catalog.Track{Title: title, Artist: "Radiohead", Album: album}
	}
	al := func(id, title, mbid string) catalog.Album {
		return catalog.Album{Ref: ref(catalog.KindAlbum, id), Title: title, Artist: "Radiohead", ArtistRef: rh.Ref, Type: "album", MBID: mbid}
	}
	c := &testCatalog{
		artists: map[string]catalog.ArtistPage{
			"rh": {
				Artist:    rh,
				Bio:       "An English rock band.",
				TopTracks: []catalog.Track{tr("15 Step", "In Rainbows"), tr("Pyramid Song", "Amnesiac"), tr("Creep", "Pablo Honey")},
				Albums:    []catalog.Album{al("ir", "In Rainbows", "mbid-rainbows"), al("am", "Amnesiac", "mbid-amnesiac"), al("htt", "Hail to the Thief", "mbid-htt")},
				Related: []catalog.Artist{
					{Ref: ref(catalog.KindArtist, "at"), Name: "Aphex Twin"},
					{Ref: ref(catalog.KindArtist, "ph"), Name: "Portishead"},
				},
			},
		},
		albums: map[string]catalog.AlbumPage{
			"ir":  {Album: al("ir", "In Rainbows", "mbid-rainbows"), Tracks: []catalog.Track{tr("15 Step", "In Rainbows"), tr("Bodysnatchers", "In Rainbows")}},
			"am":  {Album: al("am", "Amnesiac", "mbid-amnesiac"), Tracks: []catalog.Track{tr("Pyramid Song", "Amnesiac"), tr("Knives Out", "Amnesiac"), tr("Amnesiac", "Amnesiac")}},
			"htt": {Album: al("htt", "Hail to the Thief", "mbid-htt"), Tracks: []catalog.Track{tr("There There", "Hail to the Thief"), tr("2 + 2 = 5", "Hail to the Thief"), tr("Bodysnatchers", "In Rainbows")}},
		},
	}
	return c
}

func (c *testCatalog) Name() string                      { return "testcat" }
func (c *testCatalog) DisplayName() string               { return "Test Catalog" }
func (c *testCatalog) Description() string               { return "For tests." }
func (c *testCatalog) Configured() string                { return "" }
func (c *testCatalog) Healthy(ctx context.Context) error { return nil }

func (c *testCatalog) SearchArtists(_ context.Context, q string, limit int) ([]catalog.Artist, error) {
	out := []catalog.Artist{}
	for _, p := range c.artists {
		if strings.Contains(strings.ToLower(p.Artist.Name), strings.ToLower(q)) {
			out = append(out, p.Artist)
		}
	}
	return out, nil
}

func (c *testCatalog) Artist(_ context.Context, id string) (catalog.ArtistPage, error) {
	if p, ok := c.artists[id]; ok {
		return p, nil
	}
	return catalog.ArtistPage{}, catalog.ErrNotFound
}

func (c *testCatalog) Album(_ context.Context, id string) (catalog.AlbumPage, error) {
	if p, ok := c.albums[id]; ok {
		return p, nil
	}
	return catalog.AlbumPage{}, catalog.ErrNotFound
}

// --- a provider that downloads single songs only, like the YouTube one -------

const songProviderName = "songs"

type song struct{ id, title, artist string }

type songProvider struct {
	mu       sync.Mutex
	songs    []song
	requests []string
}

func newSongProvider() *songProvider {
	return &songProvider{songs: []song{
		{"v1", "Radiohead - Pyramid Song (Official Video)", "Radiohead"},
		{"v2", "Pyramid Song (Live at Glastonbury)", "Radiohead"},
		{"v3", "There There", "RadioheadVEVO"},
		{"v4", "2 + 2 = 5", "Radiohead - Topic"},
		{"v5", "Creep (Karaoke Version)", "Karaoke Hits"},
		{"v6", "Knives Out", "Radiohead"},
	}}
}

func (p *songProvider) Name() string                         { return songProviderName }
func (p *songProvider) Healthy(context.Context) error        { return nil }
func (p *songProvider) Cancel(context.Context, string) error { return nil }
func (p *songProvider) Status(context.Context, string) (provider.Status, error) {
	return provider.Status{State: model.StateSearching}, nil
}

func (p *songProvider) Search(ctx context.Context, q string, kind provider.Kind, limit int) ([]provider.Result, error) {
	if kind != provider.KindVideo && kind != provider.KindAll {
		return nil, provider.ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	words := strings.Fields(strings.ToLower(q))
	var out []provider.Result
	for _, s := range p.songs {
		hay := strings.ToLower(s.artist + " " + s.title)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok || s.id == q {
			out = append(out, provider.Result{
				Ref: provider.MakeRef(songProviderName, provider.KindVideo, s.id), Type: provider.KindVideo,
				Title: s.title, Artist: s.artist,
			})
		}
	}
	return out, nil
}

func (p *songProvider) Request(ctx context.Context, ref string) (string, error) {
	r, err := provider.ParseRef(ref)
	if err != nil {
		return "", err
	}
	if r.Kind != provider.KindVideo {
		return "", provider.ErrUnsupported
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, r.ID)
	return "s-" + r.ID, nil
}

func (p *songProvider) requested() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.requests...)
}

// --- shapes ------------------------------------------------------------------

type catWanted struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

type catArtist struct {
	Ref             string     `json:"ref"`
	Name            string     `json:"name"`
	LibraryArtistID *int64     `json:"library_artist_id"`
	Wanted          *catWanted `json:"wanted"`
}

type catAlbum struct {
	Ref            string     `json:"ref"`
	Title          string     `json:"title"`
	LibraryAlbumID *int64     `json:"library_album_id"`
	Wanted         *catWanted `json:"wanted"`
}

type catTrack struct {
	Title          string     `json:"title"`
	Artist         string     `json:"artist"`
	LibraryTrackID *int64     `json:"library_track_id"`
	Wanted         *catWanted `json:"wanted"`
}

type catArtistPage struct {
	Artist    catArtist   `json:"artist"`
	Bio       string      `json:"bio"`
	TopTracks []catTrack  `json:"top_tracks"`
	Albums    []catAlbum  `json:"albums"`
	Related   []catArtist `json:"related"`
	CanWant   bool        `json:"can_want"`
}

type catWantResult struct {
	Added []struct {
		ID    int64  `json:"id"`
		Title string `json:"title"`
		Ref   string `json:"ref"`
	} `json:"added"`
	Skipped []struct {
		Title  string `json:"title"`
		Reason string `json:"reason"`
	} `json:"skipped"`
	Message string `json:"message"`
}

func catalogsOn(names ...string) func(*config.Config) {
	return func(c *config.Config) {
		c.Catalogs = []string{"testcat"}
		c.ProviderNames = append(c.ProviderNames, names...)
	}
}

func (e *env) want(token string, body map[string]any, status int) catWantResult {
	e.t.Helper()
	var out catWantResult
	e.do("POST", "/api/v1/catalog/want", token, body).expect(status).JSON(&out)
	return out
}

func (e *env) catalogArtist(token string) catArtistPage {
	e.t.Helper()
	var p catArtistPage
	e.do("GET", "/api/v1/catalog/artist?ref="+ref(catalog.KindArtist, "rh"), token, nil).expect(http.StatusOK).JSON(&p)
	return p
}

// --- tests -------------------------------------------------------------------

func TestCatalogsAreOffUntilAnAdminTurnsOneOn(t *testing.T) {
	e := newEnv(t)
	tok := e.admin().AccessToken

	var list struct {
		Catalogs []struct{ Name string } `json:"catalogs"`
	}
	e.do("GET", "/api/v1/catalogs", tok, nil).expect(http.StatusOK).JSON(&list)
	if len(list.Catalogs) != 0 {
		t.Fatalf("catalogs on by default: %+v", list.Catalogs)
	}
	e.do("GET", "/api/v1/catalog/search?q=radio", tok, nil).expectError(http.StatusNotFound, "not_found")

	var admin struct {
		Catalogs []struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"catalogs"`
	}
	e.do("GET", "/api/v1/admin/catalogs", tok, nil).expect(http.StatusOK).JSON(&admin)
	if len(admin.Catalogs) != 1 || admin.Catalogs[0].Name != "testcat" || admin.Catalogs[0].Enabled {
		t.Fatalf("admin list = %+v", admin.Catalogs)
	}

	other := e.login(otherUser, otherUserPassword).AccessToken
	e.do("PUT", "/api/v1/admin/catalogs", other, map[string]any{"enabled": []string{"testcat"}}).expectError(http.StatusForbidden, "forbidden")
	e.do("PUT", "/api/v1/admin/catalogs", tok, map[string]any{"enabled": []string{"nope"}}).expectError(http.StatusBadRequest, "bad_request")

	e.do("PUT", "/api/v1/admin/catalogs", tok, map[string]any{"enabled": []string{"testcat"}}).expect(http.StatusOK).JSON(&admin)
	if !admin.Catalogs[0].Enabled {
		t.Fatalf("not enabled: %+v", admin.Catalogs)
	}
	e.do("GET", "/api/v1/catalogs", other, nil).expect(http.StatusOK).JSON(&list)
	if len(list.Catalogs) != 1 {
		t.Fatalf("a listener doesn't see the enabled catalog: %+v", list.Catalogs)
	}
	if v, _ := e.store.GetMeta(context.Background(), "catalogs.enabled"); v != "testcat" {
		t.Errorf("stored choice = %q", v)
	}

	// Turning every catalog off is remembered as a choice.
	e.do("PUT", "/api/v1/admin/catalogs", tok, map[string]any{"enabled": []string{}}).expect(http.StatusOK)
	if v, _ := e.store.GetMeta(context.Background(), "catalogs.enabled"); v != "-" {
		t.Errorf("stored choice after turning all off = %q", v)
	}
	e.do("GET", "/api/v1/catalog/search?q=radio", tok, nil).expectError(http.StatusNotFound, "not_found")
}

func TestCatalogPagesShowWhatTheLibraryHas(t *testing.T) {
	e := newEnv(t, catalogsOn())
	tok := e.login(otherUser, otherUserPassword).AccessToken

	var found struct {
		Artists []catArtist `json:"artists"`
	}
	e.do("GET", "/api/v1/catalog/search?q=radio", tok, nil).expect(http.StatusOK).JSON(&found)
	if len(found.Artists) != 1 || found.Artists[0].Name != "Radiohead" || found.Artists[0].LibraryArtistID == nil {
		t.Fatalf("search = %+v", found.Artists)
	}

	p := e.catalogArtist(tok)
	if p.Bio == "" || !p.CanWant {
		t.Errorf("page = %+v", p)
	}
	byTitle := map[string]catAlbum{}
	for _, a := range p.Albums {
		byTitle[a.Title] = a
	}
	if byTitle["In Rainbows"].LibraryAlbumID == nil || *byTitle["In Rainbows"].LibraryAlbumID != e.albumID {
		t.Errorf("In Rainbows not linked to the library: %+v", byTitle["In Rainbows"])
	}
	if byTitle["Amnesiac"].LibraryAlbumID != nil {
		t.Errorf("Amnesiac shown as in the library")
	}
	if p.TopTracks[0].LibraryTrackID == nil || p.TopTracks[1].LibraryTrackID != nil {
		t.Errorf("top tracks = %+v", p.TopTracks)
	}
	if p.Related[0].Name != "Aphex Twin" || p.Related[0].LibraryArtistID == nil || p.Related[1].LibraryArtistID != nil {
		t.Errorf("related = %+v", p.Related)
	}

	var lookup struct {
		Artist catArtist `json:"artist"`
	}
	e.do("GET", "/api/v1/catalog/lookup?artist=radiohead", tok, nil).expect(http.StatusOK).JSON(&lookup)
	if lookup.Artist.Ref != ref(catalog.KindArtist, "rh") {
		t.Errorf("lookup = %+v", lookup.Artist)
	}
	nobody := e.do("GET", "/api/v1/catalog/lookup?artist=Nobody", tok, nil).expectError(http.StatusNotFound, "not_found")
	if !strings.Contains(string(nobody.Body), "Couldn't find Nobody in ") {
		t.Errorf("lookup 404 = %s", nobody.Body)
	}
	e.do("GET", "/api/v1/catalog/artist?ref="+ref(catalog.KindArtist, "zz"), tok, nil).expectError(http.StatusNotFound, "not_found")
	e.do("GET", "/api/v1/catalog/album?ref=garbage", tok, nil).expectError(http.StatusNotFound, "not_found")
}

func TestWantingAnAlbumGoesToAnAlbumProviderByMusicBrainzID(t *testing.T) {
	e := newEnv(t, catalogsOn())
	tok := e.login(otherUser, otherUserPassword).AccessToken

	res := e.want(tok, map[string]any{"ref": ref(catalog.KindAlbum, "am")}, http.StatusCreated)
	if len(res.Added) != 1 || res.Added[0].Ref != e.fake.RefFor("a1") || res.Message != "Added Amnesiac to Wanted." {
		t.Fatalf("want = %+v", res)
	}
	again := e.want(tok, map[string]any{"ref": ref(catalog.KindAlbum, "am")}, http.StatusOK)
	if len(again.Added) != 0 || again.Message != "Amnesiac is already on your Wanted list." {
		t.Errorf("wanting twice = %+v", again)
	}

	p := e.catalogArtist(tok)
	for _, a := range p.Albums {
		if a.Title == "Amnesiac" && (a.Wanted == nil || a.Wanted.ID != res.Added[0].ID) {
			t.Errorf("Amnesiac not shown as wanted: %+v", a)
		}
	}
	// The album is wanted, not its title song.
	var ap struct {
		Album  catAlbum   `json:"album"`
		Tracks []catTrack `json:"tracks"`
	}
	e.do("GET", "/api/v1/catalog/album?ref="+ref(catalog.KindAlbum, "am"), tok, nil).expect(http.StatusOK).JSON(&ap)
	if ap.Album.Wanted == nil {
		t.Errorf("album page doesn't show Amnesiac as wanted: %+v", ap.Album)
	}
	for _, tr := range ap.Tracks {
		if tr.Wanted != nil {
			t.Errorf("song %q shown as wanted because the album is", tr.Title)
		}
	}
	// An album already in the library is not wanted again.
	in := e.want(tok, map[string]any{"ref": ref(catalog.KindAlbum, "ir")}, http.StatusOK)
	if len(in.Added) != 0 {
		t.Errorf("wanted an album the library has: %+v", in)
	}
}

func TestWantingFallsBackToSongs(t *testing.T) {
	e := newEnv(t, catalogsOn(songProviderName))
	tok := e.login(otherUser, otherUserPassword).AccessToken

	// One song: the studio upload, not the live one.
	res := e.want(tok, map[string]any{"track": map[string]any{
		"title": "Pyramid Song", "artist": "Radiohead", "library_track_id": nil, "wanted": nil,
	}}, http.StatusCreated)
	if len(res.Added) != 1 || !strings.HasSuffix(res.Added[0].Ref, ":v1") {
		t.Fatalf("want song = %+v", res)
	}

	// An album no album provider has: its songs, one by one, skipping the one
	// the library already has.
	res = e.want(tok, map[string]any{"ref": ref(catalog.KindAlbum, "htt")}, http.StatusCreated)
	if len(res.Added) != 2 {
		t.Fatalf("want album by songs = %+v", res)
	}
	if len(res.Skipped) != 1 || res.Skipped[0].Reason != "in_library" {
		t.Errorf("skipped = %+v", res.Skipped)
	}
	if !strings.Contains(res.Message, "Added 2 songs from Hail to the Thief") {
		t.Errorf("message = %q", res.Message)
	}

	// An artist, with no provider that follows artists: their popular songs.
	// 15 Step is in the library, Pyramid Song is already wanted, and nobody
	// has uploaded Creep except as karaoke.
	res = e.want(tok, map[string]any{"ref": ref(catalog.KindArtist, "rh")}, http.StatusOK)
	reasons := map[string]string{}
	for _, s := range res.Skipped {
		reasons[s.Title] = s.Reason
	}
	if len(res.Added) != 0 || reasons["15 Step"] != "in_library" || reasons["Pyramid Song"] != "already_wanted" || reasons["Creep"] != "not_found" {
		t.Errorf("want artist = %+v", res)
	}
	got := e.songs.requested()
	if strings.Join(got, ",") == "" || len(got) != 3 {
		t.Errorf("songs requested from the provider = %v", got)
	}
	for _, id := range got {
		if id == "v2" || id == "v5" {
			t.Errorf("picked a live or karaoke upload: %v", got)
		}
	}
}

func TestChildrenDoNotGetCatalogs(t *testing.T) {
	e := newEnv(t, catalogsOn(songProviderName))
	admin := e.admin()
	e.createAccount(admin, map[string]any{"username": "kiddo", "password": kidPassword, "role": "child"})
	kid := e.login("kiddo", kidPassword).AccessToken

	var list struct {
		Catalogs []any `json:"catalogs"`
		CanWant  bool  `json:"can_want"`
	}
	e.do("GET", "/api/v1/catalogs", kid, nil).expect(http.StatusOK).JSON(&list)
	if len(list.Catalogs) != 0 || list.CanWant {
		t.Errorf("a child sees catalogs: %+v", list)
	}
	e.do("GET", "/api/v1/catalog/search?q=radio", kid, nil).expectError(http.StatusForbidden, "forbidden")
	e.do("POST", "/api/v1/catalog/want", kid, map[string]any{"ref": ref(catalog.KindAlbum, "am")}).expectError(http.StatusForbidden, "forbidden")
}
