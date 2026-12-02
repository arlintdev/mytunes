package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Registry holds the configured providers and routes refs to their owner.
//
// Adding a provider to a deployment is: construct it and Register it. Nothing
// else in the service changes.
type Registry struct {
	mu       sync.RWMutex
	byName   map[string]Provider
	order    []string
	activeNm string

	// display holds configured display-name overrides, keyed by provider name.
	display map[string]string
	// caps caches the capability probe, which is structural and so worth
	// doing once. It is filled on first use rather than at registration so
	// that registering a provider never calls into it.
	caps map[string]Capabilities
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		byName:  make(map[string]Provider),
		display: make(map[string]string),
		caps:    make(map[string]Capabilities),
	}
}

// Register adds p. The first provider registered becomes the active one unless
// SetActive says otherwise.
func (r *Registry) Register(p Provider) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := p.Name()
	if name == "" {
		return fmt.Errorf("provider has an empty name")
	}
	if _, dup := r.byName[name]; dup {
		return fmt.Errorf("provider %q already registered", name)
	}
	r.byName[name] = p
	r.order = append(r.order, name)
	if r.activeNm == "" {
		r.activeNm = name
	}
	return nil
}

// SetActive chooses the provider used for new searches and requests.
func (r *Registry) SetActive(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byName[name]; !ok {
		return fmt.Errorf("provider %q is not registered", name)
	}
	r.activeNm = name
	return nil
}

// Active is the provider that serves new searches and requests.
func (r *Registry) Active() (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byName[r.activeNm]
	if !ok {
		return nil, fmt.Errorf("no active provider configured")
	}
	return p, nil
}

// Get returns a provider by name.
func (r *Registry) Get(name string) (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byName[name]
	if !ok {
		return nil, fmt.Errorf("provider %q is not registered: %w", name, ErrNotFound)
	}
	return p, nil
}

// For routes an opaque ref to the provider that minted it.
//
// This is the only place in the service that interprets a ref, and it reads
// nothing but the provider name.
func (r *Registry) For(ref string) (Provider, Ref, error) {
	parsed, err := ParseRef(ref)
	if err != nil {
		return nil, Ref{}, err
	}
	p, err := r.Get(parsed.Provider)
	if err != nil {
		return nil, parsed, err
	}
	return p, parsed, nil
}

// Names lists registered providers in registration order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// SetDisplayName overrides what GET /api/v1/providers reports as a provider's
// display name, for a deployment that would rather call it something else
// (MYTUNES_PROVIDER_<NAME>_DISPLAY_NAME). An empty override is ignored.
func (r *Registry) SetDisplayName(name, display string) error {
	display = strings.TrimSpace(display)
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byName[name]; !ok {
		return fmt.Errorf("provider %q is not registered", name)
	}
	if display == "" {
		delete(r.display, name)
		return nil
	}
	r.display[name] = display
	return nil
}

// DisplayNameFor is what a client renders for p, and the only provider string
// it ever renders.
//
// In order: a configured override, then the provider's own DisplayName, then a
// presentable form of its registry key. The last of those is why this can never
// come back empty, whatever the provider is.
func (r *Registry) DisplayNameFor(p Provider) string {
	name := p.Name()
	r.mu.RLock()
	override := r.display[name]
	r.mu.RUnlock()
	if override != "" {
		return override
	}
	if dn, ok := p.(DisplayNamer); ok {
		if s := strings.TrimSpace(dn.DisplayName()); s != "" {
			return s
		}
	}
	return DefaultDisplayName(name)
}

// CapabilitiesFor returns p's capabilities, probing it once and caching the
// answer. Capabilities are structural (ErrUnsupported is permanent), so there
// is nothing to invalidate.
func (r *Registry) CapabilitiesFor(p Provider) Capabilities {
	name := p.Name()
	r.mu.RLock()
	caps, ok := r.caps[name]
	r.mu.RUnlock()
	if ok {
		return caps
	}

	// Probed without the registry lock held: a probe calls into the provider,
	// and nothing the registry owns is needed to answer it.
	caps = Probe(p)

	r.mu.Lock()
	if cached, ok := r.caps[name]; ok {
		caps = cached // a concurrent probe got there first; agree with it
	} else {
		r.caps[name] = caps
	}
	r.mu.Unlock()
	return caps
}

// Describe answers GET /api/v1/providers: every registered provider, its
// display name, whether it is reachable right now, and what it can do.
//
// The active provider is first, and the rest follow in registration order.
// That ordering is load-bearing: the response has no "active" field, so a
// client with more than one source to choose between takes the first as its
// default, and it must get the same provider a search with no `provider=`
// parameter would reach. Registration order alone does not give that —
// providers are constructed in a fixed order that has nothing to do with
// which one is active.
//
// Health is probed concurrently; capabilities are cached after the first call.
func (r *Registry) Describe(ctx context.Context) []Description {
	r.mu.RLock()
	active := r.activeNm
	provs := make([]Provider, 0, len(r.order))
	for _, name := range r.order {
		if name == active {
			continue
		}
		provs = append(provs, r.byName[name])
	}
	if p, ok := r.byName[active]; ok {
		provs = append([]Provider{p}, provs...)
	}
	r.mu.RUnlock()

	out := make([]Description, len(provs))
	var wg sync.WaitGroup
	for i, p := range provs {
		wg.Add(1)
		go func(i int, p Provider) {
			defer wg.Done()
			out[i] = Description{
				Name:         p.Name(),
				DisplayName:  r.DisplayNameFor(p),
				Healthy:      p.Healthy(ctx) == nil,
				Capabilities: r.CapabilitiesFor(p),
			}
		}(i, p)
	}
	wg.Wait()
	return out
}

// Health is one provider's reachability, for GET /healthz.
type Health struct {
	Name    string `json:"name"`
	Healthy bool   `json:"healthy"`
	Error   string `json:"error,omitempty"`
}

// Health probes every registered provider concurrently. Results are sorted by
// name so /healthz output is stable.
func (r *Registry) Health(ctx context.Context) []Health {
	r.mu.RLock()
	provs := make([]Provider, 0, len(r.byName))
	for _, p := range r.byName {
		provs = append(provs, p)
	}
	r.mu.RUnlock()

	out := make([]Health, len(provs))
	var wg sync.WaitGroup
	for i, p := range provs {
		wg.Add(1)
		go func(i int, p Provider) {
			defer wg.Done()
			h := Health{Name: p.Name(), Healthy: true}
			if err := p.Healthy(ctx); err != nil {
				h.Healthy = false
				h.Error = err.Error()
			}
			out[i] = h
		}(i, p)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
