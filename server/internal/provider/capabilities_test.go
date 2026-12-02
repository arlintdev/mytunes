package provider_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/provider/fake"
	"github.com/austinarlint/mytunes/server/internal/provider/lidarr"
	"github.com/austinarlint/mytunes/server/internal/provider/manual"
	"github.com/austinarlint/mytunes/server/internal/provider/youtube"
)

// stub is a provider whose every answer is dictated by the test, so a
// capability probe can be checked against a provider that supports an
// arbitrary subset of the interface — including subsets none of the shipped
// providers happen to have.
type stub struct {
	name string
	// searchErr is keyed by kind; the zero Kind ("") stands for every kind not
	// named, so a test can make one kind unsupported and leave the rest alone.
	searchErr  map[provider.Kind]error
	requestErr map[provider.Kind]error
	statusErr  error
	cancelErr  error
	display    string

	// calls records what the probe actually did, so a test can assert that
	// probing never reaches a provider's real work.
	calls []string
}

func (s *stub) Name() string { return s.name }

func (s *stub) DisplayName() string { return s.display }

func (s *stub) Healthy(context.Context) error { return nil }

func (s *stub) Search(ctx context.Context, q string, kind provider.Kind, limit int) ([]provider.Result, error) {
	s.calls = append(s.calls, fmt.Sprintf("search(%q,%s)", q, kind))
	if err, ok := s.searchErr[kind]; ok {
		return nil, err
	}
	return nil, s.searchErr[""]
}

func (s *stub) Request(ctx context.Context, ref string) (string, error) {
	parsed, err := provider.ParseRef(ref)
	if err != nil {
		return "", err
	}
	s.calls = append(s.calls, fmt.Sprintf("request(%s)", parsed.Kind))
	if err, ok := s.requestErr[parsed.Kind]; ok {
		return "", err
	}
	return "", s.requestErr[""]
}

func (s *stub) Status(ctx context.Context, handle string) (provider.Status, error) {
	s.calls = append(s.calls, "status")
	return provider.Status{State: model.StatePending}, s.statusErr
}

func (s *stub) Cancel(ctx context.Context, handle string) error {
	s.calls = append(s.calls, "cancel")
	return s.cancelErr
}

var _ provider.Provider = (*stub)(nil)

func unsupported(what string) error {
	return fmt.Errorf("%s: %w", what, provider.ErrUnsupported)
}

// TestProbeDerivesCapabilities is the point of the whole mechanism: what
// GET /api/v1/providers reports comes from the implementation, not from a table
// of provider names kept in the server.
func TestProbeDerivesCapabilities(t *testing.T) {
	tests := []struct {
		name     string
		provider provider.Provider
		want     provider.Capabilities
	}{
		{
			// A provider that can do everything, for every kind.
			name:     "everything",
			provider: &stub{name: "everything"},
			want: provider.Capabilities{
				Search:   true,
				Kinds:    []provider.Kind{provider.KindArtist, provider.KindAlbum, provider.KindVideo},
				Request:  true,
				Cancel:   true,
				Progress: true,
			},
		},
		{
			// A provider that cannot search must report search: false, and
			// must offer no kinds — there is nothing to pick between.
			name: "no search",
			provider: &stub{
				name:      "catalogueless",
				searchErr: map[provider.Kind]error{"": unsupported("no catalogue")},
			},
			want: provider.Capabilities{
				Search:   false,
				Kinds:    []provider.Kind{},
				Request:  true,
				Cancel:   true,
				Progress: true,
			},
		},
		{
			// Searchable but acquires nothing: a read-only catalogue.
			name: "no request",
			provider: &stub{
				name:       "browseonly",
				requestErr: map[provider.Kind]error{"": unsupported("cannot acquire")},
			},
			want: provider.Capabilities{
				Search:   true,
				Kinds:    []provider.Kind{},
				Request:  false,
				Cancel:   true,
				Progress: true,
			},
		},
		{
			// One kind only. The other two are reported neither as searchable
			// nor as requestable, so a client offers exactly one.
			name: "one kind",
			provider: &stub{
				name: "videosonly",
				requestErr: map[provider.Kind]error{
					provider.KindArtist: unsupported("no artists"),
					provider.KindAlbum:  unsupported("no albums"),
				},
			},
			want: provider.Capabilities{
				Search:   true,
				Kinds:    []provider.Kind{provider.KindVideo},
				Request:  true,
				Cancel:   true,
				Progress: true,
			},
		},
		{
			// A kind it can fetch but not search is not offered: a result the
			// user cannot find is not a source of anything.
			name: "requestable but unsearchable kind",
			provider: &stub{
				name: "mixed",
				searchErr: map[provider.Kind]error{
					provider.KindVideo: unsupported("no video search"),
				},
			},
			want: provider.Capabilities{
				Search:   true,
				Kinds:    []provider.Kind{provider.KindArtist, provider.KindAlbum},
				Request:  true,
				Cancel:   true,
				Progress: true,
			},
		},
		{
			name: "no cancel and no progress",
			provider: &stub{
				name:      "fireandforget",
				statusErr: unsupported("no status"),
				cancelErr: unsupported("cannot cancel"),
			},
			want: provider.Capabilities{
				Search:   true,
				Kinds:    []provider.Kind{provider.KindArtist, provider.KindAlbum, provider.KindVideo},
				Request:  true,
				Cancel:   false,
				Progress: false,
			},
		},
		{
			// Nothing at all: a client offers no search UI for it.
			name: "nothing",
			provider: &stub{
				name:       "inert",
				searchErr:  map[provider.Kind]error{"": unsupported("x")},
				requestErr: map[provider.Kind]error{"": unsupported("x")},
				statusErr:  unsupported("x"),
				cancelErr:  unsupported("x"),
			},
			want: provider.Capabilities{Kinds: []provider.Kind{}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := provider.Probe(tc.provider)
			if !sameCapabilities(got, tc.want) {
				t.Errorf("Probe() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestProbeIsNotATransientFailure checks the distinction ErrUnsupported exists
// for: a provider that is merely down still reports what it can do, so an
// outage does not make the app hide its search UI.
func TestProbeIsNotATransientFailure(t *testing.T) {
	down := &stub{
		name: "down",
		searchErr: map[provider.Kind]error{
			"": fmt.Errorf("dial tcp: %w", provider.ErrUnavailable),
		},
		requestErr: map[provider.Kind]error{
			"": fmt.Errorf("dial tcp: %w", provider.ErrUnavailable),
		},
		statusErr: provider.ErrUnavailable,
		cancelErr: provider.ErrUnavailable,
	}
	got := provider.Probe(down)
	if !got.Search || !got.Request || !got.Cancel || !got.Progress {
		t.Errorf("an unreachable provider lost capabilities: %+v", got)
	}
	if len(got.Kinds) != 3 {
		t.Errorf("kinds = %v, want all three", got.Kinds)
	}
}

// TestProbeUsesACancelledContext documents the probe's safety property: every
// call is made with a dead context, so an implementation that respects ctx (as
// the package requires) performs no I/O and has no side effect.
func TestProbeUsesACancelledContext(t *testing.T) {
	var seen []context.Context
	p := &ctxRecorder{stub: stub{name: "recorder"}, seen: &seen}
	provider.Probe(p)

	if len(seen) == 0 {
		t.Fatal("probe made no calls")
	}
	for i, ctx := range seen {
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Errorf("call %d got a live context (err = %v), want a cancelled one", i, ctx.Err())
		}
	}
}

type ctxRecorder struct {
	stub
	seen *[]context.Context
}

func (c *ctxRecorder) Search(ctx context.Context, q string, kind provider.Kind, limit int) ([]provider.Result, error) {
	*c.seen = append(*c.seen, ctx)
	return c.stub.Search(ctx, q, kind, limit)
}

func (c *ctxRecorder) Request(ctx context.Context, ref string) (string, error) {
	*c.seen = append(*c.seen, ctx)
	return c.stub.Request(ctx, ref)
}

func (c *ctxRecorder) Status(ctx context.Context, handle string) (provider.Status, error) {
	*c.seen = append(*c.seen, ctx)
	return c.stub.Status(ctx, handle)
}

func (c *ctxRecorder) Cancel(ctx context.Context, handle string) error {
	*c.seen = append(*c.seen, ctx)
	return c.stub.Cancel(ctx, handle)
}

// TestProbeShippedProviders pins the capabilities of the providers that are
// actually in the tree, through the same probe the endpoint uses.
func TestProbeShippedProviders(t *testing.T) {
	t.Run("manual", func(t *testing.T) {
		got := provider.Probe(manual.New())
		// The no-op provider has no catalogue, so it can never be a search
		// source — which is exactly the case the app has to render as "no
		// search tabs at all".
		if got.Search {
			t.Error("the manual provider reported search: true")
		}
		if len(got.Kinds) != 0 {
			t.Errorf("kinds = %v, want none", got.Kinds)
		}
		if !got.Request {
			t.Error("the manual provider should still accept requests")
		}
	})

	t.Run("fake", func(t *testing.T) {
		got := provider.Probe(fake.New().Seed(fake.Album{ID: "a1", Title: "T", Artist: "A"}))
		if !got.Search || !got.Request {
			t.Errorf("the fake provider lost a capability: %+v", got)
		}
		// The development provider accepts a request for anything in its own
		// namespace, so it honestly reports every kind. A probe reports what
		// an implementation does, not what its documentation says.
		if len(got.Kinds) != 3 {
			t.Errorf("kinds = %v, want all three", got.Kinds)
		}
	})

	// The two acquisition providers, probed exactly as the endpoint probes
	// them. Neither New performs I/O, and the probe's context is dead, so this
	// reaches no Lidarr and no sidecar.
	t.Run("lidarr", func(t *testing.T) {
		p, err := lidarr.New(lidarr.Options{BaseURL: "http://lidarr.invalid", APIKey: "k"})
		if err != nil {
			t.Fatalf("lidarr.New: %v", err)
		}
		got := provider.Probe(p)
		if !got.Search || !got.Request || !got.Cancel || !got.Progress {
			t.Errorf("capabilities = %+v, want all four", got)
		}
		// Releases and artists, not single pieces of audio.
		want := []provider.Kind{provider.KindArtist, provider.KindAlbum}
		if !sameCapabilities(provider.Capabilities{Kinds: got.Kinds}, provider.Capabilities{Kinds: want}) {
			t.Errorf("kinds = %v, want %v", got.Kinds, want)
		}
		if provider.DefaultDisplayName(p.Name()) == "" || p.DisplayName() == "" {
			t.Error("no display name")
		}
	})

	t.Run("youtube", func(t *testing.T) {
		p, err := youtube.New(youtube.Options{BaseURL: "http://ytdl.invalid"})
		if err != nil {
			t.Fatalf("youtube.New: %v", err)
		}
		got := provider.Probe(p)
		if !got.Search || !got.Request {
			t.Errorf("capabilities = %+v, want search and request", got)
		}
		// A catalogue of single pieces of audio: no releases, no artists.
		if len(got.Kinds) != 1 || got.Kinds[0] != provider.KindVideo {
			t.Errorf("kinds = %v, want [video]", got.Kinds)
		}
	})
}

func TestDefaultDisplayName(t *testing.T) {
	tests := map[string]string{
		"lidarr":        "Lidarr",
		"my-provider":   "My Provider",
		"my_provider":   "My Provider",
		"some.provider": "Some Provider",
		"YouTube":       "YouTube",
		"":              "",
		"-":             "-",
	}
	for in, want := range tests {
		if got := provider.DefaultDisplayName(in); got != want {
			t.Errorf("DefaultDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestDescribeEmptyRegistry is the zero-provider case the whole design turns
// on: the endpoint answers with an empty list, and nothing errors.
func TestDescribeEmptyRegistry(t *testing.T) {
	reg := provider.NewRegistry()
	got := reg.Describe(context.Background())
	if len(got) != 0 {
		t.Fatalf("Describe() = %+v, want nothing", got)
	}
}

func TestDescribe(t *testing.T) {
	reg := provider.NewRegistry()
	catalogue := fake.New().Seed(fake.Album{ID: "a1", Title: "T", Artist: "A"})
	if err := reg.Register(catalogue); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := reg.Register(manual.New()); err != nil {
		t.Fatalf("Register: %v", err)
	}
	// A provider with no DisplayName of its own, to prove the fallback.
	if err := reg.Register(&stub{name: "third-party"}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	got := reg.Describe(context.Background())
	if len(got) != 3 {
		t.Fatalf("got %d descriptions, want 3", len(got))
	}

	// The active provider leads, then registration order. That is how the
	// client knows which source to default to without a field saying so.
	if got[0].Name != catalogue.Name() || got[1].Name != "manual" || got[2].Name != "third-party" {
		t.Errorf("order = %q, %q, %q; want the active provider then registration order",
			got[0].Name, got[1].Name, got[2].Name)
	}

	// Making a later-registered provider active moves it to the front: the
	// client's default source and the server's default provider have to be
	// the same thing, and providers are not registered in configured order.
	if err := reg.SetActive("third-party"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	reordered := reg.Describe(context.Background())
	if reordered[0].Name != "third-party" {
		t.Errorf("after SetActive, providers[0] = %q, want the active provider",
			reordered[0].Name)
	}
	if len(reordered) != 3 {
		t.Errorf("got %d providers after SetActive, want 3", len(reordered))
	}
	if err := reg.SetActive(catalogue.Name()); err != nil {
		t.Fatalf("SetActive: %v", err)
	}

	// Every provider has a display name, which is the client's only renderable
	// provider string.
	for _, d := range got {
		if d.DisplayName == "" {
			t.Errorf("provider %q has no display name", d.Name)
		}
		if !d.Healthy {
			t.Errorf("provider %q reported unhealthy", d.Name)
		}
	}
	if got[2].DisplayName != "Third Party" {
		t.Errorf("fallback display name = %q, want %q", got[2].DisplayName, "Third Party")
	}

	// Capabilities differ per provider, derived rather than configured.
	if !got[0].Capabilities.Search {
		t.Error("the catalogue provider should be searchable")
	}
	if got[1].Capabilities.Search {
		t.Error("the manual provider should not be searchable")
	}
}

func TestDescribeReportsHealth(t *testing.T) {
	reg := provider.NewRegistry()
	p := fake.New().Seed(fake.Album{ID: "a1", Title: "T", Artist: "A"})
	if err := reg.Register(p); err != nil {
		t.Fatalf("Register: %v", err)
	}
	p.FailHealth(fake.ErrInjected)

	got := reg.Describe(context.Background())
	if len(got) != 1 {
		t.Fatalf("got %d descriptions, want 1", len(got))
	}
	if got[0].Healthy {
		t.Error("an unreachable provider reported healthy: true")
	}
	// An outage does not change what the provider can do: the app shows that
	// source as unavailable, it does not take the search UI away.
	if !got[0].Capabilities.Search {
		t.Error("an unreachable provider lost its search capability")
	}
}

func TestSetDisplayName(t *testing.T) {
	reg := provider.NewRegistry()
	p := fake.New()
	if err := reg.Register(p); err != nil {
		t.Fatalf("Register: %v", err)
	}

	if err := reg.SetDisplayName(p.Name(), "Austin's Catalogue"); err != nil {
		t.Fatalf("SetDisplayName: %v", err)
	}
	if got := reg.DisplayNameFor(p); got != "Austin's Catalogue" {
		t.Errorf("DisplayNameFor = %q, want the override", got)
	}

	// Clearing it falls back to the provider's own name.
	if err := reg.SetDisplayName(p.Name(), "  "); err != nil {
		t.Fatalf("SetDisplayName(empty): %v", err)
	}
	if got := reg.DisplayNameFor(p); got == "" || got == "Austin's Catalogue" {
		t.Errorf("DisplayNameFor = %q, want the provider's own name", got)
	}

	if err := reg.SetDisplayName("nobody", "Nope"); err == nil {
		t.Error("SetDisplayName accepted an unregistered provider")
	}
}

func sameCapabilities(a, b provider.Capabilities) bool {
	if a.Search != b.Search || a.Request != b.Request ||
		a.Cancel != b.Cancel || a.Progress != b.Progress {
		return false
	}
	if len(a.Kinds) != len(b.Kinds) {
		return false
	}
	for i := range a.Kinds {
		if a.Kinds[i] != b.Kinds[i] {
			return false
		}
	}
	return true
}
