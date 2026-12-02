package httpapi

import (
	"context"
	"errors"
	"github.com/austinarlint/mytunes/server/internal/model"
	"net/http"
	"strings"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Alternatives for a track the user already has (docs/API.md §13).
//
// The case this exists for: the copy in the library is a bad rip, the wrong
// mix, mono, clipped, eight seconds short, or has an intro someone talked
// over. The user holds the row, asks for something better, and either takes a
// copy alongside or swaps it out.
//
// The endpoint takes a *track id*, not a query, and that is the whole design
// decision. The client could build "title artist" itself and call /search —
// but then the client would own what "an alternative" means, and would have to
// grow a second opinion about it for every provider. Asking the server for
// alternatives to track 412 keeps the rule that the client contains no
// provider knowledge (docs/PLUGINS.md): it names a thing it is looking at and
// renders what comes back.

const (
	alternativesDefaultLimit = 15
	alternativesMaxLimit     = 50
)

// handleTrackAlternatives searches a provider for other copies of a track.
func (s *Server) handleTrackAlternatives(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	limit, err := queryInt(r, "limit", alternativesDefaultLimit)
	if err != nil {
		return err
	}
	alt, err := s.findAlternatives(r.Context(), user, id, limit, strings.TrimSpace(r.URL.Query().Get("provider")))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, alt)
}

// alternativesResult is the alternatives response, shared with MCP.
type alternativesResult struct {
	// The track being replaced, echoed back so the client can title the
	// sheet from the response rather than trusting what it had on screen.
	Track *model.Track `json:"track"`
	// What was actually searched for. Shown to the user, because a search
	// that returns nothing useful is much easier to understand when you can
	// see the words it used.
	Query    string            `json:"query"`
	Provider string            `json:"provider,omitempty"`
	Results  []provider.Result `json:"results"`
}

// findAlternatives is the one implementation of "other copies of this",
// shared by the HTTP API and the MCP `find_alternatives` tool.
func (s *Server) findAlternatives(ctx context.Context, user model.User, id int64, limit int, providerName string) (*alternativesResult, error) {
	if user.Role == model.RoleChild {
		return nil, apierr.Forbidden("Finding other copies is not available on a child account")
	}
	if limit <= 0 {
		limit = alternativesDefaultLimit
	}
	if limit > alternativesMaxLimit {
		limit = alternativesMaxLimit
	}

	track, err := s.Store.GetTrack(ctx, user.ID, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, apierr.NotFound("no such track")
		}
		return nil, apierr.Internal(err, "loading the track failed")
	}

	prov, err := s.providerNamed(providerName)
	if err != nil {
		return nil, err
	}

	query := alternativesQuery(track.Title, track.Artist, track.Album)
	if query == "" {
		// A track with no title and no artist cannot be searched for. Not an
		// error: an empty result is the honest answer, and the client shows
		// "nothing found" rather than a failure.
		return &alternativesResult{Track: track, Results: []provider.Result{}}, nil
	}

	// KindAll, not a narrower kind. There is no track kind in the provider
	// contract — a catalogue is artists, albums and videos (provider.Kind) —
	// and a single song arrives as whichever of those its provider models it
	// as: an album for a release, a video for a YouTube result. Asking for all
	// of them and letting the client offer what came back is the only answer
	// that works across providers, which is the point of the contract.
	results, err := prov.Search(ctx, query, provider.KindAll, limit)
	if err != nil {
		if errors.Is(err, provider.ErrUnsupported) {
			return nil, apierr.BadRequest("this provider cannot search")
		}
		return nil, providerError(err, "searching for alternatives")
	}
	if results == nil {
		results = []provider.Result{}
	}

	// The same annotation /search does, for the same reason: the UI must be
	// able to avoid offering something already requested. Computed here, never
	// by the provider.
	refs := make([]string, 0, len(results))
	for _, res := range results {
		refs = append(refs, res.Ref)
	}
	requested, err := s.Store.FindOpenRequestsByRef(ctx, user.ID, refs)
	if err != nil {
		return nil, apierr.Internal(err, "checking existing requests failed")
	}
	for i := range results {
		if rid, ok := requested[results[i].Ref]; ok {
			results[i].Requested = true
			results[i].RequestID = &rid
		}
	}
	return &alternativesResult{Track: track, Query: query, Provider: prov.Name(), Results: results}, nil
}

// alternativesQuery builds the search text for a track.
//
// Title and artist, in that order, and nothing else. Specifically not the
// album: an alternative to a song is the song, and pinning the search to the
// release it happens to sit in is what stops a provider finding the better
// copy that exists on a different one — which is the usual reason for looking.
//
// The album is used only when there is no artist at all, where it is the best
// remaining hint about what the track is.
func alternativesQuery(title, artist, album string) string {
	title = strings.TrimSpace(title)
	artist = strings.TrimSpace(artist)
	album = strings.TrimSpace(album)

	parts := make([]string, 0, 2)
	if title != "" {
		parts = append(parts, title)
	}
	switch {
	case artist != "":
		parts = append(parts, artist)
	case title != "" && album != "":
		parts = append(parts, album)
	}
	return strings.Join(parts, " ")
}
