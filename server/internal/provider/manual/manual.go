// Package manual implements a provider that acquires nothing by itself.
//
// It exists for two reasons. Practically, it lets a deployment run with no
// acquisition backend at all: a user can still record that they want something
// ("manual" requests sit at pending), and the library scanner will flip the
// request to available the moment matching audio appears on disk — dropped
// there by hand, by rsync, by anything. Structurally, it is the second
// implementation that proves provider.Provider is a real abstraction rather
// than a Lidarr-shaped hole: this file is ~80 lines and mentions no HTTP.
package manual

import (
	"context"
	"fmt"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
)

// Name is the registry key and the ref namespace for this provider.
const Name = "manual"

// Provider is the no-op acquisition provider.
type Provider struct{}

// New returns the manual provider.
func New() *Provider { return &Provider{} }

// Name implements provider.Provider.
func (p *Provider) Name() string { return Name }

// DisplayName implements provider.DisplayNamer: what a client puts on screen
// for this source.
func (p *Provider) DisplayName() string { return "Added by Hand" }

// Healthy implements provider.Provider. A provider that does nothing can never
// be unreachable.
func (p *Provider) Healthy(context.Context) error { return nil }

// Search implements provider.Provider. There is no catalogue to search, which
// the API surfaces as `provider_unavailable` rather than as a server error.
func (p *Provider) Search(context.Context, string, provider.Kind, int) ([]provider.Result, error) {
	return nil, fmt.Errorf("manual provider cannot search: %w", provider.ErrUnsupported)
}

// Request implements provider.Provider. It accepts any well-formed ref in its
// own namespace and returns an empty handle: there is nothing to poll, so the
// request waits at pending until the scanner finds the audio.
//
// Refs are minted by hand, e.g. `provider:manual:album:Radiohead - In Rainbows`.
func (p *Provider) Request(_ context.Context, ref string) (string, error) {
	parsed, err := provider.ParseRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Provider != Name {
		return "", fmt.Errorf("ref %q does not belong to the manual provider: %w", ref, provider.ErrNotFound)
	}
	return "", nil
}

// Status implements provider.Provider. Nothing is ever in flight here, so the
// state never advances on its own; only the library scanner can complete a
// manual request.
func (p *Provider) Status(context.Context, string) (provider.Status, error) {
	return provider.Status{
		State:  model.StatePending,
		Detail: "waiting for files to appear in the library",
	}, nil
}

// Cancel implements provider.Provider. There is nothing to stop.
func (p *Provider) Cancel(context.Context, string) error { return nil }
