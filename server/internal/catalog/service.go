package catalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// MetaStore is where the enabled list is kept, so a choice made in Settings
// survives a restart. *store.Store satisfies it.
type MetaStore interface {
	GetMeta(ctx context.Context, key string) (string, error)
	SetMeta(ctx context.Context, key, value string) error
}

// metaKey holds the enabled catalogs, in order, comma-separated. A value of
// "-" means an admin turned every catalog off, which is different from never
// having chosen.
const metaKey = "catalogs.enabled"

const (
	searchTTL = time.Hour
	pageTTL   = 24 * time.Hour
)

// Service is every catalog this server knows, which of them are on, and the
// cache in front of them.
type Service struct {
	all   []Catalog
	byNm  map[string]Catalog
	meta  MetaStore
	log   *slog.Logger
	cache *cache

	mu      sync.RWMutex
	enabled []string
}

// NewService builds the service. defaults is the enabled list to use until an
// admin chooses one (MYTUNES_CATALOGS).
func NewService(ctx context.Context, meta MetaStore, log *slog.Logger, defaults []string, catalogs ...Catalog) (*Service, error) {
	if log == nil {
		log = slog.Default()
	}
	s := &Service{byNm: make(map[string]Catalog), meta: meta, log: log, cache: newCache(2000)}
	for _, c := range catalogs {
		if _, dup := s.byNm[c.Name()]; dup {
			return nil, fmt.Errorf("catalog %q registered twice", c.Name())
		}
		s.all = append(s.all, c)
		s.byNm[c.Name()] = c
	}
	chosen := defaults
	if meta != nil {
		v, err := meta.GetMeta(ctx, metaKey)
		if err != nil {
			return nil, fmt.Errorf("reading enabled catalogs: %w", err)
		}
		switch v {
		case "":
		case "-":
			chosen = nil
		default:
			chosen = strings.Split(v, ",")
		}
	}
	for _, name := range chosen {
		name = strings.TrimSpace(name)
		if _, ok := s.byNm[name]; !ok {
			log.Warn("ignoring unknown catalog", "catalog", name)
			continue
		}
		if !contains(s.enabled, name) {
			s.enabled = append(s.enabled, name)
		}
	}
	return s, nil
}

// Info is one catalog as GET /catalogs describes it to everyone.
type Info struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}

// AdminInfo is one catalog as an admin sees it in Settings.
type AdminInfo struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	// Setup is what is missing before it can be turned on, or "".
	Setup string `json:"setup,omitempty"`
}

// Enabled lists the catalogs that are on, first the one artist search uses.
func (s *Service) Enabled() []Info {
	out := []Info{}
	for _, c := range s.enabledCatalogs() {
		out = append(out, Info{Name: c.Name(), DisplayName: c.DisplayName()})
	}
	return out
}

// Any reports whether at least one catalog is on.
func (s *Service) Any() bool { return len(s.enabledCatalogs()) > 0 }

// Admin lists every catalog, on or off: the enabled ones first, in order.
func (s *Service) Admin() []AdminInfo {
	s.mu.RLock()
	enabled := append([]string(nil), s.enabled...)
	s.mu.RUnlock()
	out := []AdminInfo{}
	add := func(c Catalog, on bool) {
		out = append(out, AdminInfo{
			Name: c.Name(), DisplayName: c.DisplayName(), Description: c.Description(),
			Enabled: on, Setup: c.Configured(),
		})
	}
	for _, n := range enabled {
		add(s.byNm[n], true)
	}
	for _, c := range s.all {
		if !contains(enabled, c.Name()) {
			add(c, false)
		}
	}
	return out
}

// SetEnabled replaces the enabled list. Order matters: the first is the one
// artist search uses, and the rest fill in what it lacks.
func (s *Service) SetEnabled(ctx context.Context, names []string) error {
	var clean []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		c, ok := s.byNm[n]
		if !ok {
			return fmt.Errorf("unknown catalog %q", n)
		}
		if need := c.Configured(); need != "" {
			return fmt.Errorf("%s can't be turned on yet: %s", c.DisplayName(), need)
		}
		if !contains(clean, n) {
			clean = append(clean, n)
		}
	}
	if s.meta != nil {
		v := strings.Join(clean, ",")
		if v == "" {
			v = "-"
		}
		if err := s.meta.SetMeta(ctx, metaKey, v); err != nil {
			return fmt.Errorf("saving enabled catalogs: %w", err)
		}
	}
	s.mu.Lock()
	s.enabled = clean
	s.mu.Unlock()
	s.cache.clear()
	return nil
}

func (s *Service) enabledCatalogs() []Catalog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Catalog, 0, len(s.enabled))
	for _, n := range s.enabled {
		if c := s.byNm[n]; c != nil && c.Configured() == "" {
			out = append(out, c)
		}
	}
	return out
}

// ErrOff is returned when no catalog is on, or the one a ref names is off.
var ErrOff = errors.New("no catalog is turned on for this")

func (s *Service) enabledNamed(name string) (Catalog, error) {
	for _, c := range s.enabledCatalogs() {
		if c.Name() == name {
			return c, nil
		}
	}
	return nil, ErrOff
}

// SearchArtists searches the first enabled catalog, falling back to the next
// one if it is down.
func (s *Service) SearchArtists(ctx context.Context, q string, limit int) ([]Artist, error) {
	q = strings.TrimSpace(q)
	cats := s.enabledCatalogs()
	if len(cats) == 0 {
		return nil, ErrOff
	}
	var lastErr error
	for _, c := range cats {
		v, err := s.cache.get(fmt.Sprintf("s|%s|%d|%s", c.Name(), limit, strings.ToLower(q)), searchTTL, func() (any, error) {
			fctx, cancel := detached(ctx)
			defer cancel()
			return c.SearchArtists(fctx, q, limit)
		})
		if err == nil {
			return v.([]Artist), nil
		}
		lastErr = err
		s.log.WarnContext(ctx, "catalog search failed", "catalog", c.Name(), "err", err)
	}
	return nil, lastErr
}

// Artist loads an artist page from the catalog that minted ref, then fills
// what it lacks (a photo, popular songs, similar artists, a bio) from the
// other enabled catalogs, matched by MusicBrainz id or by exact name.
func (s *Service) Artist(ctx context.Context, ref string) (ArtistPage, error) {
	r, err := ParseRef(ref)
	if err != nil || r.Kind != KindArtist {
		return ArtistPage{}, fmt.Errorf("%w: not an artist ref", ErrNotFound)
	}
	c, err := s.enabledNamed(r.Catalog)
	if err != nil {
		return ArtistPage{}, err
	}
	page, err := s.page(ctx, c, r.ID)
	if err != nil {
		return ArtistPage{}, err
	}
	for _, other := range s.enabledCatalogs() {
		if other.Name() == c.Name() || !canFill(other, page) {
			continue
		}
		extra, ok := s.counterpart(ctx, other, page.Artist)
		if !ok {
			continue
		}
		merge(&page, extra)
	}
	return page, nil
}

func (s *Service) page(ctx context.Context, c Catalog, id string) (ArtistPage, error) {
	v, err := s.cache.get("a|"+c.Name()+"|"+id, pageTTL, func() (any, error) {
		fctx, cancel := detached(ctx)
		defer cancel()
		return c.Artist(fctx, id)
	})
	if err != nil {
		return ArtistPage{}, err
	}
	return clonePage(v.(ArtistPage)), nil
}

// counterpart finds the same artist in another catalog and loads their page.
func (s *Service) counterpart(ctx context.Context, c Catalog, a Artist) (ArtistPage, bool) {
	v, err := s.cache.get("s|"+c.Name()+"|5|"+strings.ToLower(a.Name), searchTTL, func() (any, error) {
		fctx, cancel := detached(ctx)
		defer cancel()
		return c.SearchArtists(fctx, a.Name, 5)
	})
	if err != nil {
		return ArtistPage{}, false
	}
	var match *Artist
	for _, cand := range v.([]Artist) {
		cand := cand
		if a.MBID != "" && cand.MBID == a.MBID {
			match = &cand
			break
		}
		if match == nil && SameName(cand.Name, a.Name) {
			match = &cand
		}
	}
	if match == nil {
		return ArtistPage{}, false
	}
	r, err := ParseRef(match.Ref)
	if err != nil {
		return ArtistPage{}, false
	}
	page, err := s.page(ctx, c, r.ID)
	if err != nil {
		return ArtistPage{}, false
	}
	return page, true
}

// Filler is implemented by a catalog that knows which parts of an artist page
// it can ever supply, so a page is not looked up in a catalog that cannot
// fill any of its gaps. MusicBrainz, for one, has no photos, popular songs,
// similar artists or bios, and asking it costs seconds.
type Filler interface {
	Fills() Parts
}

// Parts are the parts of an artist page another catalog may fill in.
type Parts struct {
	Image, TopTracks, Related, Bio, Albums bool
}

func canFill(c Catalog, p ArtistPage) bool {
	can := Parts{true, true, true, true, true}
	if f, ok := c.(Filler); ok {
		can = f.Fills()
	}
	return (can.Image && p.Artist.ImageURL == "") ||
		(can.TopTracks && len(p.TopTracks) == 0) ||
		(can.Related && len(p.Related) == 0) ||
		(can.Bio && p.Bio == "") ||
		(can.Albums && len(p.Albums) == 0)
}

// merge fills what dst lacks from src. Discographies are never mixed: two
// databases list the same releases differently, and a page that shows both is
// a page full of near-duplicates.
func merge(dst *ArtistPage, src ArtistPage) {
	if dst.Artist.ImageURL == "" {
		dst.Artist.ImageURL = src.Artist.ImageURL
	}
	if dst.Artist.MBID == "" {
		dst.Artist.MBID = src.Artist.MBID
	}
	if dst.Artist.Fans == 0 {
		dst.Artist.Fans = src.Artist.Fans
	}
	if dst.Bio == "" {
		dst.Bio = src.Bio
	}
	if len(dst.TopTracks) == 0 {
		dst.TopTracks = src.TopTracks
	}
	if len(dst.Related) == 0 {
		dst.Related = src.Related
	}
	if len(dst.Albums) == 0 {
		dst.Albums = src.Albums
	}
}

func clonePage(p ArtistPage) ArtistPage {
	p.TopTracks = append([]Track(nil), p.TopTracks...)
	p.Albums = append([]Album(nil), p.Albums...)
	p.Related = append([]Artist(nil), p.Related...)
	return p
}

// Album loads an album page from the catalog that minted ref.
func (s *Service) Album(ctx context.Context, ref string) (AlbumPage, error) {
	r, err := ParseRef(ref)
	if err != nil || r.Kind != KindAlbum {
		return AlbumPage{}, fmt.Errorf("%w: not an album ref", ErrNotFound)
	}
	c, err := s.enabledNamed(r.Catalog)
	if err != nil {
		return AlbumPage{}, err
	}
	v, err := s.cache.get("l|"+c.Name()+"|"+r.ID, pageTTL, func() (any, error) {
		fctx, cancel := detached(ctx)
		defer cancel()
		return c.Album(fctx, r.ID)
	})
	if err != nil {
		return AlbumPage{}, err
	}
	p := v.(AlbumPage)
	p.Tracks = append([]Track(nil), p.Tracks...)
	return p, nil
}

// Lookup finds the catalog artist with exactly this name, for "see the whole
// discography" from a library artist's page.
func (s *Service) Lookup(ctx context.Context, name string) (Artist, error) {
	found, err := s.SearchArtists(ctx, name, 10)
	if err != nil {
		return Artist{}, err
	}
	for _, a := range found {
		if SameName(a.Name, name) {
			return a, nil
		}
	}
	return Artist{}, ErrNotFound
}

// Similar returns artists like the one with this name, best first, from the
// first enabled catalog that knows similar artists and has this artist.
func (s *Service) Similar(ctx context.Context, name string) ([]Artist, error) {
	p, err := s.pageByName(ctx, name, func(f Parts) bool { return f.Related }, func(p ArtistPage) bool { return len(p.Related) > 0 })
	if err != nil {
		return nil, err
	}
	return p.Related, nil
}

// Popular returns the most played songs of the artist with this name, from
// the first enabled catalog that knows popular songs and has this artist.
func (s *Service) Popular(ctx context.Context, name string) ([]Track, error) {
	p, err := s.pageByName(ctx, name, func(f Parts) bool { return f.TopTracks }, func(p ArtistPage) bool { return len(p.TopTracks) > 0 })
	if err != nil {
		return nil, err
	}
	return p.TopTracks, nil
}

// pageByName loads the page of the artist with exactly this name from each
// enabled catalog that can supply the wanted part, in order, until one has it.
func (s *Service) pageByName(ctx context.Context, name string, can func(Parts) bool, has func(ArtistPage) bool) (ArtistPage, error) {
	name = strings.TrimSpace(name)
	cats := s.enabledCatalogs()
	if len(cats) == 0 {
		return ArtistPage{}, ErrOff
	}
	for _, c := range cats {
		if f, ok := c.(Filler); ok && !can(f.Fills()) {
			continue
		}
		p, ok := s.counterpart(ctx, c, Artist{Name: name})
		if ok && has(p) {
			return p, nil
		}
	}
	return ArtistPage{}, ErrNotFound
}

// detached is the context a cached fetch runs under. Other callers may be
// waiting on the same fetch, so the first caller giving up must not cancel it.
func detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 45*time.Second)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
