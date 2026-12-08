package catalog

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memMeta struct {
	mu sync.Mutex
	m  map[string]string
}

func (m *memMeta) GetMeta(_ context.Context, k string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m[k], nil
}

func (m *memMeta) SetMeta(_ context.Context, k, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[k] = v
	return nil
}

type stub struct {
	name     string
	needs    string
	artists  []Artist
	pages    map[string]ArtistPage
	fail     error
	searches atomic.Int32
	loads    atomic.Int32
	delay    time.Duration
}

func (s *stub) Name() string                  { return s.name }
func (s *stub) DisplayName() string           { return s.name }
func (s *stub) Description() string           { return "" }
func (s *stub) Configured() string            { return s.needs }
func (s *stub) Healthy(context.Context) error { return nil }
func (s *stub) SearchArtists(context.Context, string, int) ([]Artist, error) {
	s.searches.Add(1)
	if s.fail != nil {
		return nil, s.fail
	}
	return s.artists, nil
}
func (s *stub) Artist(_ context.Context, id string) (ArtistPage, error) {
	s.loads.Add(1)
	time.Sleep(s.delay)
	if p, ok := s.pages[id]; ok {
		return p, nil
	}
	return ArtistPage{}, ErrNotFound
}
func (s *stub) Album(context.Context, string) (AlbumPage, error) { return AlbumPage{}, ErrNotFound }

func TestEnabledListIsRememberedAndOrdered(t *testing.T) {
	ctx := context.Background()
	meta := &memMeta{m: map[string]string{}}
	a, b, c := &stub{name: "a"}, &stub{name: "b"}, &stub{name: "c", needs: "a key"}

	s, err := NewService(ctx, meta, nil, []string{"b", "nope"}, a, b, c)
	if err != nil {
		t.Fatal(err)
	}
	if on := s.Enabled(); len(on) != 1 || on[0].Name != "b" {
		t.Fatalf("defaults = %+v", on)
	}
	if err := s.SetEnabled(ctx, []string{"c"}); err == nil {
		t.Error("turned on a catalog that is not set up")
	}
	if err := s.SetEnabled(ctx, []string{"b", "a", "b"}); err != nil {
		t.Fatal(err)
	}
	admin := s.Admin()
	if len(admin) != 3 || admin[0].Name != "b" || admin[1].Name != "a" || !admin[1].Enabled || admin[2].Enabled || admin[2].Setup == "" {
		t.Errorf("admin = %+v", admin)
	}

	// A restart reads the stored choice, not the defaults.
	s2, _ := NewService(ctx, meta, nil, []string{"a"}, a, b, c)
	if on := s2.Enabled(); len(on) != 2 || on[0].Name != "b" {
		t.Errorf("after restart = %+v", on)
	}
	// And "all off" is a choice too.
	_ = s2.SetEnabled(ctx, nil)
	s3, _ := NewService(ctx, meta, nil, []string{"a"}, a, b, c)
	if s3.Any() {
		t.Errorf("all-off was forgotten: %+v", s3.Enabled())
	}
	if _, err := s3.SearchArtists(ctx, "x", 5); !errors.Is(err, ErrOff) {
		t.Errorf("search with none on = %v", err)
	}
}

func TestSearchFallsBackAndIsCached(t *testing.T) {
	ctx := context.Background()
	down := &stub{name: "down", fail: ErrUnavailable}
	up := &stub{name: "up", artists: []Artist{{Ref: MakeRef("up", KindArtist, "1"), Name: "Radiohead"}}}
	s, _ := NewService(ctx, nil, nil, []string{"down", "up"}, down, up)

	for i := 0; i < 3; i++ {
		got, err := s.SearchArtists(ctx, "Radiohead", 5)
		if err != nil || len(got) != 1 {
			t.Fatalf("search = %v, %v", got, err)
		}
	}
	if up.searches.Load() != 1 || down.searches.Load() != 1 {
		t.Errorf("searches: up %d, down %d (failures are cached for a minute too)", up.searches.Load(), down.searches.Load())
	}
}

func TestArtistPageIsFilledInFromOtherCatalogs(t *testing.T) {
	ctx := context.Background()
	mb := &stub{name: "mb", pages: map[string]ArtistPage{
		"x": {Artist: Artist{Ref: MakeRef("mb", KindArtist, "x"), Name: "The Beatles", MBID: "m1"},
			Albums: []Album{{Title: "Abbey Road"}}},
	}}
	photos := &stub{name: "photos",
		artists: []Artist{
			{Ref: MakeRef("photos", KindArtist, "wrong"), Name: "Beatles Tribute"},
			{Ref: MakeRef("photos", KindArtist, "9"), Name: "Beatles"},
		},
		pages: map[string]ArtistPage{"9": {
			Artist:    Artist{Name: "Beatles", ImageURL: "https://img/beatles.jpg"},
			TopTracks: []Track{{Title: "Let It Be"}},
			Albums:    []Album{{Title: "Abbey Road (Remastered)"}, {Title: "Help!"}},
			Related:   []Artist{{Name: "The Kinks"}},
		}},
	}
	s, _ := NewService(ctx, nil, nil, []string{"mb", "photos"}, mb, photos)
	p, err := s.Artist(ctx, MakeRef("mb", KindArtist, "x"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Artist.ImageURL == "" || len(p.TopTracks) != 1 || len(p.Related) != 1 {
		t.Errorf("not filled in: %+v", p)
	}
	if len(p.Albums) != 1 || p.Albums[0].Title != "Abbey Road" {
		t.Errorf("discographies were mixed: %+v", p.Albums)
	}

	// A catalog that is turned off cannot be read through a ref.
	_ = s.SetEnabled(ctx, []string{"photos"})
	if _, err := s.Artist(ctx, MakeRef("mb", KindArtist, "x")); !errors.Is(err, ErrOff) {
		t.Errorf("off catalog = %v", err)
	}
}

func TestConcurrentLoadsShareOneFetch(t *testing.T) {
	ctx := context.Background()
	c := &stub{name: "c", delay: 50 * time.Millisecond, pages: map[string]ArtistPage{"1": {Artist: Artist{Name: "A"}}}}
	s, _ := NewService(ctx, nil, nil, []string{"c"}, c)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Artist(ctx, MakeRef("c", KindArtist, "1")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := c.loads.Load(); n != 1 {
		t.Errorf("loaded %d times", n)
	}
}

func TestRefs(t *testing.T) {
	r, err := ParseRef("catalog:lastfm:album:artist=A%3AB&album=C")
	if err != nil || r.Catalog != "lastfm" || r.Kind != KindAlbum || r.ID != "artist=A%3AB&album=C" {
		t.Errorf("parse = %+v %v", r, err)
	}
	for _, bad := range []string{"", "catalog:x:song:1", "provider:x:album:1", "catalog::album:1", "catalog:x:album:"} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestMatching(t *testing.T) {
	if !SameName("The Beatles", "beatles") || SameName("Beatles", "Beatles Tribute") {
		t.Error("SameName")
	}
	for _, got := range []string{"Radiohead - Topic", "RadioheadVEVO", "Radiohead", "radiohead feat. Someone"} {
		if !ArtistMatches("Radiohead", got) {
			t.Errorf("ArtistMatches(Radiohead, %q) = false", got)
		}
	}
	if ArtistMatches("Radiohead", "Karaoke Hits") || ArtistMatches("Air", "Airbag Fans") {
		t.Error("ArtistMatches too loose")
	}
	if TitleScore("Creep", "Creepin'") != 0 {
		t.Error("partial word matched")
	}
	studio := TitleScore("Pyramid Song", "Radiohead - Pyramid Song (Official Video)")
	live := TitleScore("Pyramid Song", "Pyramid Song (Live at Glastonbury)")
	if studio <= live || live == 0 {
		t.Errorf("studio %d, live %d", studio, live)
	}
	if TitleScore("Live Forever", "Oasis - Live Forever") <= TitleScore("Live Forever", "Live Forever (Live)")-80 {
		t.Error("a title containing 'live' was penalised for it")
	}
	if Normalize("Simon & Garfunkel") != "simon and garfunkel" {
		t.Error("ampersand")
	}
}

type albumsOnly struct{ *stub }

func (albumsOnly) Fills() Parts { return Parts{Albums: true} }

func TestNoLookupInACatalogThatCannotFillTheGaps(t *testing.T) {
	ctx := context.Background()
	photos := &stub{name: "photos", pages: map[string]ArtistPage{"1": {
		Artist: Artist{Ref: MakeRef("photos", KindArtist, "1"), Name: "Air", ImageURL: "https://img"},
		Albums: []Album{{Title: "Moon Safari"}},
	}}}
	mb := albumsOnly{&stub{name: "mb", artists: []Artist{{Ref: MakeRef("mb", KindArtist, "m"), Name: "Air"}}}}
	s, _ := NewService(ctx, nil, nil, []string{"photos", "mb"}, photos, mb)
	if _, err := s.Artist(ctx, MakeRef("photos", KindArtist, "1")); err != nil {
		t.Fatal(err)
	}
	if mb.searches.Load() != 0 {
		t.Errorf("looked the artist up in a catalog that only has albums, when the page has albums")
	}
}
