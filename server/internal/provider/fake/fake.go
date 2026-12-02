// Package fake is an in-memory provider for tests and local development.
//
// It is scriptable: a test seeds a catalogue, then drives requests through the
// documented lifecycle by hand. Because it implements provider.Provider with no
// I/O at all, it also serves as a check that the interface says nothing about
// HTTP, Lidarr, or any particular acquisition mechanism.
package fake

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
)

// Name is the registry key and ref namespace for this provider.
const Name = "fake"

// Album is a catalogue entry.
type Album struct {
	ID     string
	Title  string
	Artist string
	Year   int
	MBID   string
	ArtURL string
}

// Provider is the in-memory provider.
type Provider struct {
	mu sync.Mutex

	name    string
	catalog []Album

	// requests maps an opaque handle to the state the provider reports.
	requests map[string]provider.Status
	nextID   int

	// Failure injection.
	searchErr  error
	requestErr error
	statusErr  error
	healthErr  error

	// Call counters, so tests can assert the HTTP layer talks to the provider
	// the expected number of times.
	SearchCalls  int
	RequestCalls int
	StatusCalls  int
	CancelCalls  int
}

var _ provider.Provider = (*Provider)(nil)

// New returns a fake provider registered under Name.
func New() *Provider { return NewNamed(Name) }

// NewNamed returns a fake provider under a custom name, so a test can register
// two of them and check that refs route to the right one.
func NewNamed(name string) *Provider {
	return &Provider{name: name, requests: make(map[string]provider.Status)}
}

// Seed replaces the catalogue.
func (p *Provider) Seed(albums ...Album) *Provider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.catalog = albums
	return p
}

// FailSearch makes Search return err.
func (p *Provider) FailSearch(err error) { p.mu.Lock(); p.searchErr = err; p.mu.Unlock() }

// FailRequest makes Request return err.
func (p *Provider) FailRequest(err error) { p.mu.Lock(); p.requestErr = err; p.mu.Unlock() }

// FailStatus makes Status return err.
func (p *Provider) FailStatus(err error) { p.mu.Lock(); p.statusErr = err; p.mu.Unlock() }

// FailHealth makes Healthy return err.
func (p *Provider) FailHealth(err error) { p.mu.Lock(); p.healthErr = err; p.mu.Unlock() }

// SetStatus overrides the state reported for a handle, so a test can walk a
// request through the lifecycle.
func (p *Provider) SetStatus(handle string, st provider.Status) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests[handle] = st
}

// Handles lists the handles this provider has issued.
func (p *Provider) Handles() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.requests))
	for h := range p.requests {
		out = append(out, h)
	}
	return out
}

// DemoCatalogue is a handful of real albums, used when the fake provider is
// selected for local development so that search returns something plausible.
func DemoCatalogue() []Album {
	return []Album{
		{ID: "radiohead-in-rainbows", Title: "In Rainbows", Artist: "Radiohead", Year: 2007, MBID: "f6c0b0ba-4b1a-4b2f-9c1e-000000000001"},
		{ID: "radiohead-kid-a", Title: "Kid A", Artist: "Radiohead", Year: 2000, MBID: "f6c0b0ba-4b1a-4b2f-9c1e-000000000002"},
		{ID: "radiohead-amnesiac", Title: "Amnesiac", Artist: "Radiohead", Year: 2001, MBID: "f6c0b0ba-4b1a-4b2f-9c1e-000000000003"},
		{ID: "boc-geogaddi", Title: "Geogaddi", Artist: "Boards of Canada", Year: 2002, MBID: "f6c0b0ba-4b1a-4b2f-9c1e-000000000004"},
		{ID: "aphex-drukqs", Title: "Drukqs", Artist: "Aphex Twin", Year: 2001, MBID: "f6c0b0ba-4b1a-4b2f-9c1e-000000000005"},
		{ID: "portishead-dummy", Title: "Dummy", Artist: "Portishead", Year: 1994, MBID: "f6c0b0ba-4b1a-4b2f-9c1e-000000000006"},
	}
}

// RefFor builds the opaque ref for a catalogue album id.
func (p *Provider) RefFor(albumID string) string {
	return provider.MakeRef(p.name, provider.KindAlbum, albumID)
}

// Name implements provider.Provider.
func (p *Provider) Name() string { return p.name }

// DisplayName implements provider.DisplayNamer.
func (p *Provider) DisplayName() string { return "Sample Catalogue" }

// Healthy implements provider.Provider.
func (p *Provider) Healthy(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.healthErr
}

// Search implements provider.Provider.
func (p *Provider) Search(ctx context.Context, q string, kind provider.Kind, limit int) ([]provider.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.SearchCalls++

	if p.searchErr != nil {
		return nil, p.searchErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if kind == provider.KindArtist {
		// This fake has an album catalogue only.
		return nil, nil
	}

	needle := strings.ToLower(q)
	var out []provider.Result
	for _, a := range p.catalog {
		hay := strings.ToLower(a.Title + " " + a.Artist + " " + a.ID)
		if needle != "" && !strings.Contains(hay, needle) {
			continue
		}
		year := a.Year
		var yp *int
		if year > 0 {
			yp = &year
		}
		out = append(out, provider.Result{
			Ref:    provider.MakeRef(p.name, provider.KindAlbum, a.ID),
			Type:   provider.KindAlbum,
			Title:  a.Title,
			Artist: a.Artist,
			Year:   yp,
			MBID:   a.MBID,
			ArtURL: a.ArtURL,
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Request implements provider.Provider.
func (p *Provider) Request(_ context.Context, ref string) (string, error) {
	parsed, err := provider.ParseRef(ref)
	if err != nil {
		return "", err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.RequestCalls++

	if p.requestErr != nil {
		return "", p.requestErr
	}
	if parsed.Provider != p.name {
		return "", fmt.Errorf("ref %q is not ours: %w", ref, provider.ErrNotFound)
	}

	known := false
	for _, a := range p.catalog {
		if a.ID == parsed.ID {
			known = true
			break
		}
	}
	if !known {
		return "", fmt.Errorf("%q: %w", parsed.ID, provider.ErrNotFound)
	}

	p.nextID++
	handle := "h" + strconv.Itoa(p.nextID)
	p.requests[handle] = provider.Status{
		State:  model.StateSearching,
		Detail: "looking for a release",
	}
	return handle, nil
}

// Status implements provider.Provider.
func (p *Provider) Status(_ context.Context, handle string) (provider.Status, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.StatusCalls++

	if p.statusErr != nil {
		return provider.Status{}, p.statusErr
	}
	st, ok := p.requests[handle]
	if !ok {
		return provider.Status{}, fmt.Errorf("handle %q: %w", handle, provider.ErrNotFound)
	}
	return st, nil
}

// Cancel implements provider.Provider.
func (p *Provider) Cancel(_ context.Context, handle string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.CancelCalls++
	delete(p.requests, handle)
	return nil
}

// ErrInjected is a convenient transient failure for tests. It wraps
// provider.ErrUnavailable so callers' errors.Is checks behave as in production.
var ErrInjected = fmt.Errorf("injected failure: %w", provider.ErrUnavailable)
