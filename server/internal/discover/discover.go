// Package discover finds music like what someone plays: artists similar to
// theirs, and those artists' most played songs, looked up in the music
// catalogs (internal/catalog).
//
// A lookup asks a catalog for one artist's similar artists and then for each
// of their popular songs: a dozen calls to an outside service, which can take
// seconds. So it never happens on a request. Finder.For answers with what is
// cached and starts a lookup in the background when nothing is, or what is
// there is a day old; the caller says "pending" until it settles. Results are
// cached per artist name and shared between accounts, so a household that
// plays the same band looks it up once a day.
package discover

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

const (
	// SimilarArtists is how many similar artists are kept per artist.
	SimilarArtists = 12
	// songArtists is how many of them have their popular songs looked up.
	songArtists = 10
	// songsPerArtist is how many of each one's popular songs are kept.
	songsPerArtist = 4

	ttl         = 24 * time.Hour
	errTTL      = time.Hour
	timeout     = 3 * time.Minute
	concurrency = 1
	maxEntries  = 300
)

// Source is where similar artists and popular songs come from: the catalog
// service.
type Source interface {
	Similar(ctx context.Context, name string) ([]catalog.Artist, error)
	Popular(ctx context.Context, name string) ([]catalog.Track, error)
}

// Result is what was found for one artist.
type Result struct {
	// Artists are similar artists, best first.
	Artists []catalog.Artist
	// Songs are their popular songs, taken in turns: each artist's most
	// played, then each one's second, and so on, so no one artist fills the
	// front of the list.
	Songs []catalog.Track
}

type entry struct {
	res     Result
	at      time.Time
	err     error
	loading bool
}

// Finder looks artists up in the background and caches what it finds.
type Finder struct {
	src Source
	log *slog.Logger
	now func() time.Time
	sem chan struct{}

	mu      sync.Mutex
	entries map[string]*entry
	wg      sync.WaitGroup
}

// New returns a Finder that looks things up in src.
func New(src Source, log *slog.Logger) *Finder {
	if log == nil {
		log = slog.Default()
	}
	return &Finder{
		src:     src,
		log:     log,
		now:     time.Now,
		sem:     make(chan struct{}, concurrency),
		entries: map[string]*entry{},
	}
}

// For returns what is cached for the artist with this name, and whether it is
// settled: looked up within the day, rather than missing or being looked up.
// A missing or stale entry starts a lookup in the background.
func (f *Finder) For(name string) (Result, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return Result{}, true
	}
	now := f.now()

	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.entries[key]
	if e != nil {
		age := ttl
		if e.err != nil {
			age = errTTL
		}
		fresh := !e.at.IsZero() && now.Sub(e.at) < age
		if fresh || e.loading {
			return e.res, fresh && !e.loading
		}
	} else {
		if len(f.entries) >= maxEntries {
			f.evictOldestLocked()
		}
		e = &entry{}
		f.entries[key] = e
	}
	e.loading = true
	f.wg.Add(1)
	go f.fetch(name, e)
	return e.res, false
}

// Forget drops everything cached, for when the catalogs turned on change.
func (f *Finder) Forget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, e := range f.entries {
		if !e.loading {
			delete(f.entries, k)
		}
	}
}

// Wait blocks until every lookup started so far has finished. For tests.
func (f *Finder) Wait() { f.wg.Wait() }

func (f *Finder) fetch(name string, e *entry) {
	defer f.wg.Done()
	f.sem <- struct{}{}
	defer func() { <-f.sem }()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	res, err := f.look(ctx, name)
	if err != nil && !errors.Is(err, catalog.ErrNotFound) {
		f.log.Info("finding similar music failed", "artist", name, "err", err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	e.loading = false
	e.at = f.now()
	e.err = err
	if err == nil || errors.Is(err, catalog.ErrNotFound) {
		// Not found is an answer: this artist has no similar artists in
		// any catalog. It is cached like one.
		e.res, e.err = res, nil
	}
}

func (f *Finder) look(ctx context.Context, name string) (Result, error) {
	similar, err := f.src.Similar(ctx, name)
	if err != nil {
		return Result{}, err
	}
	res := Result{Artists: []catalog.Artist{}, Songs: []catalog.Track{}}
	for _, a := range similar {
		if catalog.SameName(a.Name, name) {
			continue
		}
		res.Artists = append(res.Artists, a)
		if len(res.Artists) == SimilarArtists {
			break
		}
	}

	var lists [][]catalog.Track
	for _, a := range res.Artists[:min(songArtists, len(res.Artists))] {
		songs, err := f.src.Popular(ctx, a.Name)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			continue // one artist missing is not a failed lookup
		}
		var kept []catalog.Track
		for _, t := range songs {
			if strings.TrimSpace(t.Title) == "" {
				continue
			}
			if t.Artist == "" {
				t.Artist = a.Name
			}
			kept = append(kept, t)
			if len(kept) == songsPerArtist {
				break
			}
		}
		lists = append(lists, kept)
	}
	res.Songs = interleave(lists)
	return res, nil
}

// interleave takes the first of every list, then the second of every list,
// and so on.
func interleave(lists [][]catalog.Track) []catalog.Track {
	out := []catalog.Track{}
	for i := 0; ; i++ {
		took := false
		for _, l := range lists {
			if i < len(l) {
				out = append(out, l[i])
				took = true
			}
		}
		if !took {
			return out
		}
	}
}

func (f *Finder) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	for k, e := range f.entries {
		if e.loading {
			continue
		}
		if oldestKey == "" || e.at.Before(oldest) {
			oldestKey, oldest = k, e.at
		}
	}
	if oldestKey != "" {
		delete(f.entries, oldestKey)
	}
}
