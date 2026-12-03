package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
)

type providersResponse struct {
	Providers []provider.Description `json:"providers"`
	// Videos is whether this account can ask for music videos. A server
	// without them, and a child account, say false; a video already in the
	// library plays for anyone who can see its song either way.
	Videos bool `json:"videos"`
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
	// A child account has no providers, and is told so in the same shape as a
	// server that has none. The client builds its Search and Requests tabs
	// from this list (docs/PLUGINS.md), so a child's app simply has no Search
	// tab — no client code knows about kids, which is the same rule that keeps
	// it from knowing about providers. The endpoints themselves refuse a child
	// as well; this is what keeps the UI from offering what would be refused.
	if u, ok := userFrom(r.Context()); ok && u.Role == model.RoleChild {
		return writeJSON(w, http.StatusOK, providersResponse{Providers: []provider.Description{}})
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	descriptions := s.Registry.Describe(ctx)
	if descriptions == nil {
		// A server with no providers answers with an empty list, never null:
		// the client's "no provider can search" path is reached by reading an
		// empty array, not by failing to decode one.
		descriptions = []provider.Description{}
	}
	return writeJSON(w, http.StatusOK, providersResponse{Providers: descriptions, Videos: s.Videos != nil})
}
