package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/austinarlint/mytunes/server/internal/provider"
)

type providersResponse struct {
	Providers []provider.Description `json:"providers"`
}

// handleProviders implements GET /api/v1/providers (docs/PLUGINS.md).
//
// This is the endpoint that makes the client generic: it is the only thing that
// tells the app a provider exists, what it is called in a human's language, and
// which parts of the UI are worth drawing. Everything in the answer comes from
// the provider implementations themselves — the display name from the provider
// or its configuration, health from a live probe, capabilities from asking each
// operation whether it is supported. Nothing here is keyed on a provider's
// name, so a provider that exists only on one person's server is described as
// well as a built-in one.
//
// Authenticated, like the rest of the JSON API. It must not fail when a
// provider is down: an unreachable provider is reported as `healthy: false`,
// which is a fact about that provider and says nothing about the library.
func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) error {
	// Cap the health probes, for the same reason /healthz does: this endpoint
	// is on the app's launch path and must answer promptly even when a
	// provider is a black hole.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	descriptions := s.Registry.Describe(ctx)
	if descriptions == nil {
		// A server with no providers answers with an empty list, never null:
		// the client's "no provider can search" path is reached by reading an
		// empty array, not by failing to decode one.
		descriptions = []provider.Description{}
	}
	return writeJSON(w, http.StatusOK, providersResponse{Providers: descriptions})
}
