package recommend

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// "You might like": music by artists you play that is not in the library.
//
// Found by asking the provider's search for each of your top artists — the
// same search a person would type — and keeping what is by that artist, not
// already in the library and not already Wanted. A provider search can take
// seconds and can fail, so it never happens on a request: a lookup that is
// missing or stale is started in the background and the request answers with
// whatever is cached, saying "pending" until the lookups have finished.
// Results are cached per (provider, artist) for a day and shared between
// accounts, so a household that likes the same band searches for it once.

const (
	suggestSeeds       = 6
	suggestPerArtist   = 15
	suggestTTL         = 24 * time.Hour
	suggestErrTTL      = time.Hour
	suggestTimeout     = 30 * time.Second
	suggestConcurrency = 2
	suggestMaxEntries  = 500
	suggestMax         = 60
)

type suggestEntry struct {
	results []provider.Result
	at      time.Time
	err     error
	loading bool
}

type suggester struct {
	log *slog.Logger
	now func() time.Time
	sem chan struct{}

	mu      sync.Mutex
	entries map[string]*suggestEntry
	// wg tracks lookups in flight, so tests can wait for them.
	wg sync.WaitGroup
}

func newSuggester(log *slog.Logger) *suggester {
	return &suggester{
		log:     log,
		now:     time.Now,
		sem:     make(chan struct{}, suggestConcurrency),
		entries: map[string]*suggestEntry{},
	}
}

// lookup returns what is cached for an artist and whether it is settled
// (fresh, rather than missing or being fetched). A missing or stale entry
// starts a background search.
func (s *suggester) lookup(prov provider.Provider, artist string) ([]provider.Result, bool) {
	key := prov.Name() + "\x00" + strings.ToLower(artist)
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[key]
	if e != nil {
		ttl := suggestTTL
		if e.err != nil {
			ttl = suggestErrTTL
		}
		fresh := !e.at.IsZero() && now.Sub(e.at) < ttl
		if fresh || e.loading {
			return e.results, fresh && !e.loading
		}
	} else {
		if len(s.entries) >= suggestMaxEntries {
			s.evictOldestLocked()
		}
		e = &suggestEntry{}
		s.entries[key] = e
	}
	e.loading = true
	s.wg.Add(1)
	go s.fetch(prov, artist, e)
	return e.results, false
}

func (s *suggester) fetch(prov provider.Provider, artist string, e *suggestEntry) {
	defer s.wg.Done()
	s.sem <- struct{}{}
	defer func() { <-s.sem }()

	ctx, cancel := context.WithTimeout(context.Background(), suggestTimeout)
	defer cancel()
	results, err := prov.Search(ctx, artist, provider.KindAlbum, suggestPerArtist)
	if err != nil {
		s.log.Info("suggestion search failed", "provider", prov.Name(), "err", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	e.loading = false
	e.at = s.now()
	e.err = err
	if err == nil {
		e.results = results
	}
}

func (s *suggester) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	for k, e := range s.entries {
		if e.loading {
			continue
		}
		if oldestKey == "" || e.at.Before(oldest) {
			oldestKey, oldest = k, e.at
		}
	}
	if oldestKey != "" {
		delete(s.entries, oldestKey)
	}
}

// Wait blocks until every background lookup started so far has finished.
// For tests.
func (e *Engine) Wait() { e.sugg.wg.Wait() }

// suggestProvider is the provider suggestions come from: the active one if it
// can search, otherwise the first that can. Nil when none can.
func (e *Engine) suggestProvider() provider.Provider {
	if e.registry == nil {
		return nil
	}
	if p, err := e.registry.Active(); err == nil && e.registry.CapabilitiesFor(p).Search {
		return p
	}
	for _, name := range e.registry.Names() {
		if p, err := e.registry.Get(name); err == nil && e.registry.CapabilitiesFor(p).Search {
			return p
		}
	}
	return nil
}

// Suggestions returns a page of things not in the library the user might
// want, and whether the list is complete yet.
func (e *Engine) Suggestions(ctx context.Context, user model.User, pg store.Page) ([]Suggestion, int, SuggestionsStatus, error) {
	if user.Role == model.RoleChild {
		return []Suggestion{}, 0, SuggestionsUnavailable, nil
	}
	prov := e.suggestProvider()
	if prov == nil {
		return []Suggestion{}, 0, SuggestionsUnavailable, nil
	}
	p, err := e.profileFor(ctx, user)
	if err != nil {
		return nil, 0, "", err
	}
	// Only from real listening: suggesting more of a band picked at random
	// for a cold start would be noise.
	if len(p.trackPlays) == 0 && len(p.favTracks) == 0 {
		return []Suggestion{}, 0, SuggestionsReady, nil
	}
	seeds, err := e.store.ArtistsByIDs(ctx, user.ID, take(p.topArtists, suggestSeeds))
	if err != nil {
		return nil, 0, "", err
	}

	status := SuggestionsReady
	perSeed := make([][]Suggestion, len(seeds))
	var refs []string
	for i, a := range seeds {
		results, settled := e.sugg.lookup(prov, a.Name)
		if !settled {
			status = SuggestionsPending
		}
		for _, r := range results {
			if r.Type != provider.KindAlbum && r.Type != provider.KindVideo {
				continue
			}
			if !sameArtist(r.Artist, a.Name) || strings.TrimSpace(r.Title) == "" {
				continue
			}
			perSeed[i] = append(perSeed[i], Suggestion{Result: r, Because: a.Name})
			refs = append(refs, r.Ref)
		}
	}

	wanted, err := e.store.FindOpenRequestsByRef(ctx, user.ID, refs)
	if err != nil {
		return nil, 0, "", err
	}

	// Round-robin over the seeds, so the row is not six songs by one band.
	var all []Suggestion
	seenRef := map[string]bool{}
	seenTitle := map[string]bool{}
	for i := 0; len(all) < suggestMax; i++ {
		more := false
		for _, list := range perSeed {
			if i >= len(list) {
				continue
			}
			more = true
			sg := list[i]
			tkey := normalize(sg.Artist) + "\x00" + normalize(sg.Title)
			if seenRef[sg.Ref] || seenTitle[tkey] {
				continue
			}
			seenRef[sg.Ref], seenTitle[tkey] = true, true
			if _, ok := wanted[sg.Ref]; ok {
				continue
			}
			if have, err := e.inLibrary(ctx, sg.Result); err != nil {
				return nil, 0, "", err
			} else if have {
				continue
			}
			all = append(all, sg)
		}
		if !more {
			break
		}
	}
	page := pageOf(all, pg)
	if page == nil {
		page = []Suggestion{}
	}
	return page, len(all), status, nil
}

// inLibrary reports whether a result is already here: as an album of that
// name, or as a song of that name on any album by the artist.
func (e *Engine) inLibrary(ctx context.Context, r provider.Result) (bool, error) {
	if _, err := e.store.FindAlbum(ctx, r.Artist, r.Title); err == nil {
		return true, nil
	}
	return e.store.HasSong(ctx, r.Artist, r.Title)
}

// sameArtist is a loose match: a provider's "Radiohead - Topic" or "The
// Beatles" against a library's "Radiohead" or "Beatles".
func sameArtist(a, b string) bool {
	na, nb := normalize(a), normalize(b)
	na = strings.TrimPrefix(na, "the ")
	nb = strings.TrimPrefix(nb, "the ")
	if na == "" || nb == "" {
		return false
	}
	return na == nb || strings.HasPrefix(na, nb+" ") || strings.HasPrefix(nb, na+" ")
}

func normalize(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			space = false
		case !space && b.Len() > 0:
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}
