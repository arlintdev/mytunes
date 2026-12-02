package provider

import (
	"context"
	"fmt"
	"sort"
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
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{byName: make(map[string]Provider)}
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
