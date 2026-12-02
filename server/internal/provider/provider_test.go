package provider_test

import (
	"context"
	"errors"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/provider/fake"
	"github.com/austinarlint/mytunes/server/internal/provider/manual"
	"github.com/austinarlint/mytunes/server/internal/provider/youtube"
	"github.com/austinarlint/mytunes/server/internal/provider/youtube/ytdltest"
)

// youtubeVideoID is a well-formed YouTube id (11 characters of base64url) for
// the stub sidecar's single catalogue entry.
const youtubeVideoID = "dQw4w9WgXcQ"

func TestParseRef(t *testing.T) {
	tests := []struct {
		name     string
		ref      string
		wantErr  bool
		wantProv string
		wantKind provider.Kind
		wantID   string
	}{
		{
			name:     "album ref",
			ref:      "provider:lidarr:album:3f9c",
			wantProv: "lidarr",
			wantKind: provider.KindAlbum,
			wantID:   "3f9c",
		},
		{
			name:     "artist ref",
			ref:      "provider:fake:artist:a1",
			wantProv: "fake",
			wantKind: provider.KindArtist,
			wantID:   "a1",
		},
		{
			// An id may itself contain colons — a manual ref might be a path or
			// a free-text label — so only the first three separators count.
			name:     "id containing colons",
			ref:      "provider:manual:album:Radiohead: In Rainbows",
			wantProv: "manual",
			wantKind: provider.KindAlbum,
			wantID:   "Radiohead: In Rainbows",
		},
		{name: "empty", ref: "", wantErr: true},
		{name: "wrong prefix", ref: "lidarr:album:3f9c", wantErr: true},
		{name: "too few parts", ref: "provider:lidarr:album", wantErr: true},
		{name: "empty provider", ref: "provider::album:3f9c", wantErr: true},
		{name: "empty id", ref: "provider:lidarr:album:", wantErr: true},
		{name: "unknown kind", ref: "provider:lidarr:single:3f9c", wantErr: true},
		{name: "kind all is not requestable", ref: "provider:lidarr:all:3f9c", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := provider.ParseRef(tc.ref)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseRef(%q) succeeded, want an error", tc.ref)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseRef(%q): %v", tc.ref, err)
			}
			if got.Provider != tc.wantProv || got.Kind != tc.wantKind || got.ID != tc.wantID {
				t.Errorf("ParseRef(%q) = %+v, want {%s %s %s}",
					tc.ref, got, tc.wantProv, tc.wantKind, tc.wantID)
			}
		})
	}
}

func TestMakeRefRoundTrips(t *testing.T) {
	ref := provider.MakeRef("lidarr", provider.KindAlbum, "3f9c-dead-beef")
	if ref != "provider:lidarr:album:3f9c-dead-beef" {
		t.Fatalf("MakeRef = %q", ref)
	}
	parsed, err := provider.ParseRef(ref)
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	if parsed.Provider != "lidarr" || parsed.Kind != provider.KindAlbum || parsed.ID != "3f9c-dead-beef" {
		t.Errorf("round trip lost information: %+v", parsed)
	}
}

func TestParseKind(t *testing.T) {
	tests := map[string]struct {
		want    provider.Kind
		wantErr bool
	}{
		"":       {want: provider.KindAll},
		"all":    {want: provider.KindAll},
		"artist": {want: provider.KindArtist},
		"album":  {want: provider.KindAlbum},
		"track":  {wantErr: true},
		"Album":  {wantErr: true},
	}
	for in, tc := range tests {
		got, err := provider.ParseKind(in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseKind(%q) succeeded, want an error", in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseKind(%q): %v", in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseKind(%q) = %q, want %q", in, got, tc.want)
		}
	}
}

func TestRegistryRoutesRefsToTheirOwner(t *testing.T) {
	reg := provider.NewRegistry()
	one := fake.NewNamed("one")
	two := fake.NewNamed("two")

	if err := reg.Register(one); err != nil {
		t.Fatalf("Register(one): %v", err)
	}
	if err := reg.Register(two); err != nil {
		t.Fatalf("Register(two): %v", err)
	}

	// The first registration becomes active by default.
	active, err := reg.Active()
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if active.Name() != "one" {
		t.Errorf("Active = %q, want one", active.Name())
	}

	if err := reg.SetActive("two"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	if active, _ = reg.Active(); active.Name() != "two" {
		t.Errorf("after SetActive, Active = %q, want two", active.Name())
	}

	// A ref routes to its minting provider regardless of which is active.
	got, parsed, err := reg.For("provider:one:album:x1")
	if err != nil {
		t.Fatalf("For: %v", err)
	}
	if got.Name() != "one" {
		t.Errorf("ref routed to %q, want one", got.Name())
	}
	if parsed.ID != "x1" {
		t.Errorf("parsed id = %q, want x1", parsed.ID)
	}

	if _, _, err := reg.For("provider:nope:album:x1"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("For(unknown provider) = %v, want ErrNotFound", err)
	}
	if _, _, err := reg.For("garbage"); err == nil {
		t.Error("For(garbage) succeeded")
	}
}

func TestRegistryRejectsDuplicatesAndUnknowns(t *testing.T) {
	reg := provider.NewRegistry()
	if err := reg.Register(fake.NewNamed("dup")); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := reg.Register(fake.NewNamed("dup")); err == nil {
		t.Error("registering a duplicate name succeeded")
	}
	if err := reg.SetActive("missing"); err == nil {
		t.Error("SetActive on an unregistered provider succeeded")
	}
	if _, err := reg.Get("missing"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("Get(missing) = %v, want ErrNotFound", err)
	}
}

func TestRegistryHealthReportsEachProvider(t *testing.T) {
	reg := provider.NewRegistry()
	healthy := fake.NewNamed("healthy")
	sick := fake.NewNamed("sick")
	sick.FailHealth(errors.New("connection refused"))

	for _, p := range []provider.Provider{healthy, sick} {
		if err := reg.Register(p); err != nil {
			t.Fatalf("Register: %v", err)
		}
	}

	got := reg.Health(context.Background())
	if len(got) != 2 {
		t.Fatalf("Health returned %d entries, want 2", len(got))
	}
	// Sorted by name, so "healthy" comes first.
	if got[0].Name != "healthy" || !got[0].Healthy {
		t.Errorf("entry 0 = %+v, want healthy", got[0])
	}
	if got[1].Name != "sick" || got[1].Healthy || got[1].Error == "" {
		t.Errorf("entry 1 = %+v, want unhealthy with a reason", got[1])
	}
}

// --- conformance suite ------------------------------------------------------

// TestProviderConformance runs the same expectations against every
// implementation. This is what keeps the interface honest: a second provider
// that cannot pass these is evidence the abstraction is wrong, not that the
// provider is unusual.
func TestProviderConformance(t *testing.T) {
	impls := []struct {
		name string
		// make builds the implementation. It takes *testing.T so an
		// implementation that needs a stub backend can register its cleanup.
		make func(*testing.T) provider.Provider
		// canSearch is false for providers that legitimately return
		// ErrUnsupported from Search.
		canSearch bool
		// requestRef is a ref this provider should accept.
		requestRef func(provider.Provider) string
	}{
		{
			name: "fake",
			make: func(*testing.T) provider.Provider {
				return fake.New().Seed(fake.Album{ID: "a1", Title: "In Rainbows", Artist: "Radiohead", Year: 2007})
			},
			canSearch: true,
			requestRef: func(p provider.Provider) string {
				return provider.MakeRef(p.Name(), provider.KindAlbum, "a1")
			},
		},
		{
			name:      "manual",
			make:      func(*testing.T) provider.Provider { return manual.New() },
			canSearch: false,
			requestRef: func(p provider.Provider) string {
				return provider.MakeRef(p.Name(), provider.KindAlbum, "Radiohead - In Rainbows")
			},
		},
		{
			// The YouTube provider runs against a fake sidecar on localhost,
			// never the real YouTube: a conformance run must not depend on a
			// video still existing, or on there being a network at all.
			name: "youtube",
			make: func(t *testing.T) provider.Provider {
				sidecar := ytdltest.New(ytdltest.Video{
					ID:      youtubeVideoID,
					Title:   "Radiohead - In Rainbows (Official Audio)",
					Channel: "Radiohead - Topic",
				})
				t.Cleanup(sidecar.Close)
				p, err := youtube.New(youtube.Options{BaseURL: sidecar.URL})
				if err != nil {
					t.Fatalf("youtube.New: %v", err)
				}
				return p
			},
			canSearch: true,
			requestRef: func(p provider.Provider) string {
				return provider.MakeRef(p.Name(), provider.KindVideo, youtubeVideoID)
			},
		},
	}

	for _, impl := range impls {
		t.Run(impl.name, func(t *testing.T) {
			ctx := context.Background()
			p := impl.make(t)

			if p.Name() == "" {
				t.Fatal("Name() is empty; refs would be unroutable")
			}

			t.Run("search", func(t *testing.T) {
				results, err := p.Search(ctx, "rainbows", provider.KindAlbum, 10)
				if !impl.canSearch {
					// §9: an unsupported operation is ErrUnsupported, which the
					// API maps to provider_unavailable rather than a 500.
					if !errors.Is(err, provider.ErrUnsupported) {
						t.Fatalf("Search = %v, want ErrUnsupported", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("Search: %v", err)
				}
				if len(results) == 0 {
					t.Fatal("Search found nothing")
				}
				for _, r := range results {
					parsed, err := provider.ParseRef(r.Ref)
					if err != nil {
						t.Errorf("Search returned an unparseable ref %q: %v", r.Ref, err)
						continue
					}
					if parsed.Provider != p.Name() {
						t.Errorf("ref %q claims provider %q, but was minted by %q",
							r.Ref, parsed.Provider, p.Name())
					}
					// The API, not the provider, decides these.
					if r.InLibrary || r.Requested || r.RequestID != nil {
						t.Errorf("provider set a client-state field on %q: %+v", r.Ref, r)
					}
				}
			})

			t.Run("request and status", func(t *testing.T) {
				handle, err := p.Request(ctx, impl.requestRef(p))
				if errors.Is(err, provider.ErrUnsupported) {
					return
				}
				if err != nil {
					t.Fatalf("Request: %v", err)
				}

				st, err := p.Status(ctx, handle)
				if err != nil {
					t.Fatalf("Status(%q): %v", handle, err)
				}
				if !st.State.Valid() {
					t.Errorf("Status reported %q, which is not one of the documented states",
						st.State)
				}
				// §4: progress is non-nil only while downloading.
				if st.State != "downloading" && st.Progress != nil {
					t.Errorf("Status reported progress %v in state %q; progress is "+
						"null for every state except downloading", *st.Progress, st.State)
				}
			})

			t.Run("request rejects a foreign ref", func(t *testing.T) {
				foreign := provider.MakeRef("someone-else", provider.KindAlbum, "x")
				if _, err := p.Request(ctx, foreign); err == nil {
					t.Error("Request accepted a ref belonging to another provider")
				}
			})

			t.Run("request rejects a malformed ref", func(t *testing.T) {
				if _, err := p.Request(ctx, "not-a-ref"); err == nil {
					t.Error("Request accepted a malformed ref")
				}
			})

			t.Run("cancel is forgiving", func(t *testing.T) {
				// Cancelling something unknown or already finished is not an
				// error: the user's intent is recorded either way.
				if err := p.Cancel(ctx, "definitely-not-a-handle"); err != nil &&
					!errors.Is(err, provider.ErrNotFound) {
					t.Errorf("Cancel on an unknown handle = %v", err)
				}
				if err := p.Cancel(ctx, ""); err != nil {
					t.Errorf("Cancel on an empty handle = %v", err)
				}
			})
		})
	}
}

func TestManualProviderIsPurelyPassive(t *testing.T) {
	// The manual provider's whole purpose: accept the wish, then wait for the
	// scanner. It must never advance a request on its own.
	ctx := context.Background()
	p := manual.New()

	handle, err := p.Request(ctx, "provider:manual:album:Boards of Canada - Geogaddi")
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if handle != "" {
		t.Errorf("handle = %q, want empty: there is nothing to poll", handle)
	}

	st, err := p.Status(ctx, handle)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.State != "pending" {
		t.Errorf("state = %q, want pending", st.State)
	}

	if err := p.Healthy(ctx); err != nil {
		t.Errorf("Healthy = %v, want nil: a provider that does nothing cannot be down", err)
	}
}

func TestFakeProviderPropagatesInjectedFailures(t *testing.T) {
	p := fake.New().Seed(fake.Album{ID: "a1", Title: "T", Artist: "A"})
	p.FailSearch(fake.ErrInjected)

	_, err := p.Search(context.Background(), "t", provider.KindAlbum, 10)
	if !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Search = %v, want it to wrap ErrUnavailable", err)
	}
}
