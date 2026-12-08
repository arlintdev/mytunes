package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/catalog"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Catalog routes (docs/API.md §20): artist search, artist and album pages for
// music not in the library, and wanting a song, album or artist from them.
//
// The catalog only describes music. A want is turned into ordinary Wanted
// items by searching the configured providers for the exact thing, so the
// rest of acquisition — progress, the library scan that completes it — is the
// same as for anything wanted from Search.

// catalogsResponse is GET /catalogs.
type catalogsResponse struct {
	Catalogs []catalog.Info `json:"catalogs"`
	// CanWant is whether this user can add what they find to Wanted: a
	// provider that downloads music is configured, and they are not a child.
	CanWant bool `json:"can_want"`
}

func (s *Server) handleListCatalogs(w http.ResponseWriter, r *http.Request) error {
	user, _ := userFrom(r.Context())
	out := catalogsResponse{Catalogs: []catalog.Info{}}
	if s.Catalogs != nil && user.Role != model.RoleChild {
		out.Catalogs = s.Catalogs.Enabled()
		out.CanWant = len(s.wantSources()) > 0
	}
	return writeJSON(w, http.StatusOK, out)
}

// catalogFor checks the caller may browse catalogs at all.
func (s *Server) catalogFor(r *http.Request) (model.User, error) {
	user, _ := userFrom(r.Context())
	if user.Role == model.RoleChild {
		return user, apierr.Forbidden("finding new music is not available on a child account")
	}
	if s.Catalogs == nil || !s.Catalogs.Any() {
		return user, apierr.NotFound("no music catalog is turned on (an admin can turn one on in Settings)")
	}
	return user, nil
}

func catalogError(err error, what string) error {
	switch {
	case errors.Is(err, catalog.ErrNotFound):
		return apierr.NotFound("%s was not found", what)
	case errors.Is(err, catalog.ErrOff):
		return apierr.NotFound("the catalog this came from is turned off")
	case errors.Is(err, catalog.ErrUnavailable), errors.Is(err, catalog.ErrNotConfigured),
		errors.Is(err, context.DeadlineExceeded):
		return apierr.ProviderUnavailable(err, "the music catalog is not answering right now; try again in a minute")
	}
	return apierr.Internal(err, "loading %s failed", what)
}

// --- decorated shapes --------------------------------------------------------

type wantedState struct {
	ID     int64              `json:"id"`
	Status model.RequestState `json:"status"`
}

type catalogArtistOut struct {
	catalog.Artist
	// LibraryArtistID is set when the library has this artist, so the app can
	// offer "open in your library".
	LibraryArtistID *int64       `json:"library_artist_id"`
	Wanted          *wantedState `json:"wanted"`
}

type catalogAlbumOut struct {
	catalog.Album
	LibraryAlbumID *int64       `json:"library_album_id"`
	Wanted         *wantedState `json:"wanted"`
}

type catalogTrackOut struct {
	catalog.Track
	LibraryTrackID *int64       `json:"library_track_id"`
	LibraryAlbumID *int64       `json:"library_album_id"`
	Wanted         *wantedState `json:"wanted"`
}

type artistPageOut struct {
	Artist    catalogArtistOut   `json:"artist"`
	Bio       string             `json:"bio"`
	TopTracks []catalogTrackOut  `json:"top_tracks"`
	Albums    []catalogAlbumOut  `json:"albums"`
	Related   []catalogArtistOut `json:"related"`
	CanWant   bool               `json:"can_want"`
}

type albumPageOut struct {
	Album   catalogAlbumOut   `json:"album"`
	Tracks  []catalogTrackOut `json:"tracks"`
	CanWant bool              `json:"can_want"`
}

// decorator marks catalog items the library has or the user already wants.
type decorator struct {
	s      *Server
	ctx    context.Context
	wanted []model.Request
}

func (s *Server) decorator(ctx context.Context, user model.User) *decorator {
	d := &decorator{s: s, ctx: ctx}
	uid := user.ID
	for off := 0; off < 600; off += store.MaxPageLimit {
		page, total, err := s.Store.ListRequests(ctx, store.RequestFilter{UserID: &uid},
			store.Page{Limit: store.MaxPageLimit, Offset: off})
		if err != nil {
			break
		}
		for _, req := range page {
			if req.Status == model.StateCancelled {
				continue
			}
			d.wanted = append(d.wanted, req)
		}
		if off+store.MaxPageLimit >= total {
			break
		}
	}
	return d
}

// wantedMatching finds a wanted request of the given kind for this artist and
// title, so a song called "Kid A" isn't shown as wanted because the album is.
func (d *decorator) wantedMatching(kind provider.Kind, artist, title string) *wantedState {
	for _, req := range d.wanted {
		if !requestIs(req, kind) {
			continue
		}
		if catalog.ArtistMatches(artist, req.Artist) && catalog.TitleScore(title, req.Title) > 0 {
			return &wantedState{ID: req.ID, Status: req.Status}
		}
	}
	return nil
}

// requestIs reports whether a request is for the given kind of thing. A ref
// that can't be read counts as any kind.
func requestIs(req model.Request, kind provider.Kind) bool {
	ref, err := provider.ParseRef(req.Ref)
	return err != nil || ref.Kind == kind
}

func (d *decorator) artist(a catalog.Artist) catalogArtistOut {
	out := catalogArtistOut{Artist: a}
	if id, err := d.s.Store.FindArtistID(d.ctx, a.Name); err == nil {
		out.LibraryArtistID = &id
	}
	for _, req := range d.wanted {
		if requestIs(req, provider.KindArtist) && catalog.SameName(req.Artist, a.Name) && catalog.SameName(req.Title, a.Name) {
			out.Wanted = &wantedState{ID: req.ID, Status: req.Status}
			break
		}
	}
	return out
}

func (d *decorator) album(a catalog.Album) catalogAlbumOut {
	out := catalogAlbumOut{Album: a}
	if al, err := d.s.Store.FindAlbum(d.ctx, a.Artist, a.Title); err == nil {
		out.LibraryAlbumID = &al.ID
	} else {
		out.Wanted = d.wantedMatching(provider.KindAlbum, a.Artist, a.Title)
	}
	return out
}

func (d *decorator) track(t catalog.Track) catalogTrackOut {
	out := catalogTrackOut{Track: t}
	if tid, aid, err := d.s.Store.FindSong(d.ctx, t.Artist, t.Title); err == nil {
		out.LibraryTrackID, out.LibraryAlbumID = &tid, &aid
	} else {
		out.Wanted = d.wantedMatching(provider.KindVideo, t.Artist, t.Title)
	}
	return out
}

// --- browsing ---------------------------------------------------------------

func (s *Server) handleCatalogSearch(w http.ResponseWriter, r *http.Request) error {
	user, err := s.catalogFor(r)
	if err != nil {
		return err
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return apierr.BadRequest("q is required")
	}
	limit := 12
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = min(v, 30)
	}
	found, err := s.Catalogs.SearchArtists(r.Context(), q, limit)
	if err != nil {
		return catalogError(err, "the search")
	}
	d := s.decorator(r.Context(), user)
	out := make([]catalogArtistOut, 0, len(found))
	for _, a := range found {
		out = append(out, d.artist(a))
	}
	return writeJSON(w, http.StatusOK, map[string]any{"artists": out})
}

func (s *Server) handleCatalogArtist(w http.ResponseWriter, r *http.Request) error {
	user, err := s.catalogFor(r)
	if err != nil {
		return err
	}
	page, err := s.Catalogs.Artist(r.Context(), r.URL.Query().Get("ref"))
	if err != nil {
		return catalogError(err, "the artist")
	}
	d := s.decorator(r.Context(), user)
	out := artistPageOut{
		Artist: d.artist(page.Artist), Bio: page.Bio, CanWant: len(s.wantSources()) > 0,
		TopTracks: []catalogTrackOut{}, Albums: []catalogAlbumOut{}, Related: []catalogArtistOut{},
	}
	for _, t := range page.TopTracks {
		out.TopTracks = append(out.TopTracks, d.track(t))
	}
	for _, a := range page.Albums {
		out.Albums = append(out.Albums, d.album(a))
	}
	for _, a := range page.Related {
		out.Related = append(out.Related, d.artist(a))
	}
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCatalogAlbum(w http.ResponseWriter, r *http.Request) error {
	user, err := s.catalogFor(r)
	if err != nil {
		return err
	}
	page, err := s.Catalogs.Album(r.Context(), r.URL.Query().Get("ref"))
	if err != nil {
		return catalogError(err, "the album")
	}
	d := s.decorator(r.Context(), user)
	out := albumPageOut{Album: d.album(page.Album), Tracks: []catalogTrackOut{}, CanWant: len(s.wantSources()) > 0}
	for _, t := range page.Tracks {
		out.Tracks = append(out.Tracks, d.track(t))
	}
	return writeJSON(w, http.StatusOK, out)
}

// handleCatalogLookup finds the catalog page for a library artist, for "See
// the whole discography" on the library's artist page.
func (s *Server) handleCatalogLookup(w http.ResponseWriter, r *http.Request) error {
	user, err := s.catalogFor(r)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(r.URL.Query().Get("artist"))
	if name == "" {
		return apierr.BadRequest("artist is required")
	}
	a, err := s.Catalogs.Lookup(r.Context(), name)
	if err != nil {
		if errors.Is(err, catalog.ErrNotFound) {
			where := "the music catalogs"
			if on := s.Catalogs.Enabled(); len(on) == 1 {
				where = on[0].DisplayName
			}
			return apierr.NotFound("Couldn't find %s in %s.", name, where)
		}
		return catalogError(err, "the artist")
	}
	return writeJSON(w, http.StatusOK, map[string]any{"artist": s.decorator(r.Context(), user).artist(a)})
}

// --- wanting ----------------------------------------------------------------

// wantSource is a provider that can turn a want into a download.
type wantSource struct {
	p     provider.Provider
	kinds map[provider.Kind]bool
}

// wantSources lists the providers that search and accept requests, the
// active one first.
func (s *Server) wantSources() []wantSource {
	var out []wantSource
	add := func(p provider.Provider) {
		caps := s.Registry.CapabilitiesFor(p)
		if !caps.Search || !caps.Request || len(caps.Kinds) == 0 {
			return
		}
		ws := wantSource{p: p, kinds: map[provider.Kind]bool{}}
		for _, k := range caps.Kinds {
			ws.kinds[k] = true
		}
		out = append(out, ws)
	}
	active, err := s.Registry.Active()
	if err == nil {
		add(active)
	}
	for _, name := range s.Registry.Names() {
		if active != nil && name == active.Name() {
			continue
		}
		if p, err := s.Registry.Get(name); err == nil {
			add(p)
		}
	}
	return out
}

type wantBody struct {
	Ref   string          `json:"ref"`
	Track json.RawMessage `json:"track"`
	// Mix is a §21 mix id: every song in it the library doesn't have.
	Mix string `json:"mix"`
}

type skipped struct {
	Title  string `json:"title"`
	Reason string `json:"reason"` // in_library, already_wanted, not_found, failed
}

type wantResult struct {
	Added   []model.Request `json:"added"`
	Skipped []skipped       `json:"skipped"`
	// Message says what happened, for the app to show as it is.
	Message string `json:"message"`

	mu sync.Mutex
}

func (wr *wantResult) add(req *model.Request) {
	wr.mu.Lock()
	defer wr.mu.Unlock()
	wr.Added = append(wr.Added, *req)
}

func (wr *wantResult) skip(title, reason string) {
	wr.mu.Lock()
	defer wr.mu.Unlock()
	wr.Skipped = append(wr.Skipped, skipped{Title: title, Reason: reason})
}

func (s *Server) handleCatalogWant(w http.ResponseWriter, r *http.Request) error {
	user, err := s.catalogFor(r)
	if err != nil {
		return err
	}
	var body wantBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	sources := s.wantSources()
	if len(sources) == 0 {
		return apierr.New(apierr.CodeProviderUnavailable, "no download source is configured, so nothing can be added to Wanted")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	res := &wantResult{Added: []model.Request{}, Skipped: []skipped{}}

	switch {
	case body.Mix != "":
		title, err := s.wantMix(ctx, user, sources, body.Mix, res)
		if err != nil {
			return err
		}
		res.Message = describeMixWant(res, title)
	case len(body.Track) > 0 && string(body.Track) != "null":
		// The song is sent as the page showed it; only what a search needs
		// is read, and the decorations the page added are ignored.
		var t catalog.Track
		if err := json.Unmarshal(body.Track, &t); err != nil || strings.TrimSpace(t.Title) == "" || strings.TrimSpace(t.Artist) == "" {
			return apierr.BadRequest("track needs a title and an artist")
		}
		s.wantTrack(ctx, user, sources, t, res)
		res.Message = describeWant(res, t.Title, "")
	case body.Ref != "":
		ref, err := catalog.ParseRef(body.Ref)
		if err != nil {
			return apierr.BadRequest("%s", err.Error())
		}
		switch ref.Kind {
		case catalog.KindAlbum:
			page, err := s.Catalogs.Album(ctx, body.Ref)
			if err != nil {
				return catalogError(err, "the album")
			}
			s.wantAlbum(ctx, user, sources, page, res)
			res.Message = describeWant(res, page.Album.Title, page.Album.Title)
		case catalog.KindArtist:
			page, err := s.Catalogs.Artist(ctx, body.Ref)
			if err != nil {
				return catalogError(err, "the artist")
			}
			s.wantArtist(ctx, user, sources, page, res)
			res.Message = describeWant(res, page.Artist.Name, page.Artist.Name)
		default:
			return apierr.BadRequest("send a song as track, or the ref of an album or artist")
		}
	default:
		return apierr.BadRequest("ref, track or mix is required")
	}

	status := http.StatusOK
	if len(res.Added) > 0 {
		status = http.StatusCreated
	}
	for i := range res.Added {
		res.Added[i] = s.decorateRequest(res.Added[i])
	}
	return writeJSON(w, status, res)
}

// describeWant puts the outcome into one sentence the app shows as it is.
func describeWant(res *wantResult, what, group string) string {
	count := func(reason string) int {
		n := 0
		for _, sk := range res.Skipped {
			if sk.Reason == reason {
				n++
			}
		}
		return n
	}
	have, already, missing := count("in_library"), count("already_wanted"), count("not_found")+count("failed")
	switch {
	case len(res.Added) == 1 && len(res.Skipped) == 0:
		return fmt.Sprintf("Added %s to Wanted.", what)
	case len(res.Added) > 1:
		msg := fmt.Sprintf("Added %d songs from %s to Wanted.", len(res.Added), group)
		if have > 0 {
			msg += fmt.Sprintf(" %d already in your library.", have)
		}
		if missing > 0 {
			msg += fmt.Sprintf(" %d couldn't be found.", missing)
		}
		return msg
	case len(res.Added) == 1:
		return fmt.Sprintf("Added 1 song from %s to Wanted.", group)
	case have > 0 && already == 0 && missing == 0:
		return fmt.Sprintf("%s is already in your library.", what)
	case already > 0 && missing == 0:
		return fmt.Sprintf("%s is already on your Wanted list.", what)
	}
	return fmt.Sprintf("Couldn't find %s to download.", what)
}

// best runs a provider search and returns the highest-scoring result.
func best(ctx context.Context, p provider.Provider, q string, kind provider.Kind, score func(provider.Result) int) (*provider.Result, bool) {
	results, err := p.Search(ctx, q, kind, 10)
	if err != nil {
		return nil, false
	}
	var top *provider.Result
	topScore := 0
	for i := range results {
		if results[i].Type != kind {
			continue
		}
		if sc := score(results[i]); sc > topScore {
			top, topScore = &results[i], sc
		}
	}
	return top, top != nil
}

// request adds one found result to Wanted and records what happened.
func (s *Server) request(ctx context.Context, user model.User, found *provider.Result, title string, res *wantResult) {
	req, err := s.createRequestFrom(ctx, user, found.Ref, "", nil, found)
	if err != nil {
		var ae *apierr.Error
		if errors.As(err, &ae) && ae.Code == apierr.CodeConflict {
			res.skip(title, "already_wanted")
			return
		}
		s.log.WarnContext(ctx, "wanting from catalog failed", "title", title, "err", err)
		res.skip(title, "failed")
		return
	}
	res.add(req)
}

// wantTrack finds one song through a provider that downloads single songs.
func (s *Server) wantTrack(ctx context.Context, user model.User, sources []wantSource, t catalog.Track, res *wantResult) {
	if ok, _ := s.Store.HasSong(ctx, t.Artist, t.Title); ok {
		res.skip(t.Title, "in_library")
		return
	}
	for _, src := range sources {
		if !src.kinds[provider.KindVideo] {
			continue
		}
		found, ok := best(ctx, src.p, t.Artist+" "+t.Title, provider.KindVideo, func(r provider.Result) int {
			sc := catalog.TitleScore(t.Title, r.Title)
			if sc == 0 {
				return 0
			}
			switch {
			case catalog.ArtistMatches(t.Artist, r.Artist):
				return sc + 60
			case catalog.TitleScore(t.Artist, r.Title) > 0:
				// "Artist - Title" uploaded by someone else's channel.
				return sc + 20
			}
			return 0
		})
		if ok {
			s.request(ctx, user, found, t.Title, res)
			return
		}
	}
	res.skip(t.Title, "not_found")
}

// wantAlbum asks a provider that downloads whole albums for it, matching the
// MusicBrainz id when the catalog has one. With no such provider, or none that
// has the album, the album's songs are wanted one by one instead.
func (s *Server) wantAlbum(ctx context.Context, user model.User, sources []wantSource, page catalog.AlbumPage, res *wantResult) {
	al := page.Album
	if _, err := s.Store.FindAlbum(ctx, al.Artist, al.Title); err == nil {
		res.skip(al.Title, "in_library")
		return
	}
	for _, src := range sources {
		if !src.kinds[provider.KindAlbum] {
			continue
		}
		score := func(r provider.Result) int {
			if al.MBID != "" && r.MBID == al.MBID {
				return 1000
			}
			if !catalog.ArtistMatches(al.Artist, r.Artist) {
				return 0
			}
			return catalog.TitleScore(al.Title, r.Title)
		}
		// "Artist Album" first; then the title alone, for a source whose
		// search reads its query as one phrase. The artist must match either
		// way.
		for _, q := range []string{al.Artist + " " + al.Title, al.Title} {
			if found, ok := best(ctx, src.p, q, provider.KindAlbum, score); ok {
				s.request(ctx, user, found, al.Title, res)
				return
			}
		}
	}
	s.wantSongs(ctx, user, sources, page.Tracks, res)
}

// wantArtist asks a provider that follows whole artists for them. Without one,
// the artist's popular songs are wanted instead.
func (s *Server) wantArtist(ctx context.Context, user model.User, sources []wantSource, page catalog.ArtistPage, res *wantResult) {
	a := page.Artist
	for _, src := range sources {
		if !src.kinds[provider.KindArtist] {
			continue
		}
		found, ok := best(ctx, src.p, a.Name, provider.KindArtist, func(r provider.Result) int {
			if a.MBID != "" && r.MBID == a.MBID {
				return 1000
			}
			if catalog.SameName(a.Name, r.Artist) || catalog.SameName(a.Name, r.Title) {
				return 100
			}
			return 0
		})
		if ok {
			s.request(ctx, user, found, a.Name, res)
			return
		}
	}
	s.wantSongs(ctx, user, sources, page.TopTracks, res)
}

// wantSongs wants each song, three searches at a time.
func (s *Server) wantSongs(ctx context.Context, user model.User, sources []wantSource, tracks []catalog.Track, res *wantResult) {
	if len(tracks) > 40 {
		tracks = tracks[:40]
	}
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for _, t := range tracks {
		wg.Add(1)
		sem <- struct{}{}
		go func(t catalog.Track) {
			defer wg.Done()
			defer func() { <-sem }()
			s.wantTrack(ctx, user, sources, t, res)
		}(t)
	}
	wg.Wait()
}

// --- admin -------------------------------------------------------------------

func (s *Server) handleAdminCatalogs(w http.ResponseWriter, r *http.Request) error {
	out := []catalog.AdminInfo{}
	if s.Catalogs != nil {
		out = s.Catalogs.Admin()
	}
	return writeJSON(w, http.StatusOK, map[string]any{"catalogs": out})
}

func (s *Server) handleAdminSetCatalogs(w http.ResponseWriter, r *http.Request) error {
	if s.Catalogs == nil {
		return apierr.NotFound("this server has no catalogs")
	}
	var body struct {
		Enabled []string `json:"enabled"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Enabled == nil {
		return apierr.BadRequest("enabled is required (an empty list turns every catalog off)")
	}
	if err := s.Catalogs.SetEnabled(r.Context(), body.Enabled); err != nil {
		return apierr.BadRequest("%s", err.Error())
	}
	if s.similar != nil {
		s.similar.Forget()
	}
	s.log.InfoContext(r.Context(), "catalogs changed", "enabled", body.Enabled)
	return writeJSON(w, http.StatusOK, map[string]any{"catalogs": s.Catalogs.Admin()})
}
