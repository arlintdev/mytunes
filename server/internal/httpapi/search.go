package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/provider"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Search limits from §4.
const (
	searchDefaultLimit = 25
	searchMaxLimit     = 100
)

type searchResponse struct {
	Results []provider.Result `json:"results"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) error {
	if err := forbidChild(r, "Searching for new music"); err != nil {
		return err
	}
	user := mustUser(r)

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return apierr.BadRequest("q is required")
	}
	kind, err := provider.ParseKind(r.URL.Query().Get("type"))
	if err != nil {
		return apierr.BadRequest("%s", err.Error())
	}
	limit, err := queryInt(r, "limit", searchDefaultLimit)
	if err != nil {
		return err
	}
	if limit <= 0 {
		limit = searchDefaultLimit
	}
	if limit > searchMaxLimit {
		limit = searchMaxLimit
	}

	prov, err := s.searchProvider(r)
	if err != nil {
		return err
	}

	results, err := prov.Search(r.Context(), q, kind, limit)
	if err != nil {
		return providerError(err, "searching")
	}
	if results == nil {
		results = []provider.Result{}
	}

	// Annotate with this user's own state. `in_library` and `requested` exist
	// so the UI can avoid offering a duplicate; both are computed here, never
	// by the provider.
	refs := make([]string, 0, len(results))
	for _, res := range results {
		refs = append(refs, res.Ref)
	}
	requested, err := s.Store.FindOpenRequestsByRef(r.Context(), user.ID, refs)
	if err != nil {
		return apierr.Internal(err, "checking existing requests failed")
	}

	for i := range results {
		if id, ok := requested[results[i].Ref]; ok {
			results[i].Requested = true
			results[i].RequestID = &id
		}
		// §4: album_id is non-null only when in_library is true, so the app
		// can open the record it already owns rather than showing a dead end.
		// Artist-type results have no single album and stay null. A video
		// result is checked the same way as an album: it lands in the library
		// as its own single-track album, so (artist, title) identifies it.
		if (results[i].Type == provider.KindAlbum || results[i].Type == provider.KindVideo) &&
			results[i].Title != "" && results[i].Artist != "" {
			if album, err := s.Store.FindAlbum(r.Context(), results[i].Artist, results[i].Title); err == nil {
				results[i].InLibrary = true
				id := album.ID
				results[i].AlbumID = &id
			}
		}
	}

	return writeJSON(w, http.StatusOK, searchResponse{Results: results})
}

// searchProvider picks which provider serves this search.
//
// `?provider=<name>` names one from GET /api/v1/providers; without it the
// active provider answers, which is what every client did before the parameter
// existed. The parameter is what makes the source selector that appears when
// more than one provider can search mean anything: the client passes back a
// name it was given and never invents one.
func (s *Server) searchProvider(r *http.Request) (provider.Provider, error) {
	return s.providerNamed(strings.TrimSpace(r.URL.Query().Get("provider")))
}

// providerNamed resolves a provider name from GET /providers, or the active
// provider when name is empty.
func (s *Server) providerNamed(name string) (provider.Provider, error) {
	if name != "" {
		prov, err := s.Registry.Get(name)
		if err != nil {
			// A client holding a list from before a provider was removed gets
			// a plain parameter error and re-reads /providers; it is not an
			// outage, and it must not look like one.
			return nil, apierr.BadRequest("unknown provider %q", name)
		}
		return prov, nil
	}
	prov, err := s.Registry.Active()
	if err != nil {
		return nil, apierr.ProviderUnavailable(err, "no acquisition provider is configured")
	}
	return prov, nil
}

type createRequestBody struct {
	Ref  string `json:"ref"`
	Note string `json:"note"`
	// ReplacesTrackID asks for this to displace a track already in the
	// library once it arrives. The original is deleted only after the
	// replacement is in and its playlist places and favourites have moved; see
	// library/replace.go.
	ReplacesTrackID *int64 `json:"replaces_track_id"`
}

func (s *Server) handleCreateRequest(w http.ResponseWriter, r *http.Request) error {
	if err := forbidChild(r, "Adding to Wanted"); err != nil {
		return err
	}
	user := mustUser(r)

	var body createRequestBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	created, err := s.createRequest(r.Context(), user, body.Ref, body.Note, body.ReplacesTrackID)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusCreated, s.decorateRequest(*created))
}

// createRequest is the one implementation of "request this", shared by the
// HTTP API and the MCP `request_music` tool so the two cannot drift apart.
// Errors are already apierr values with messages fit for a person — or an
// agent — to read.
func (s *Server) createRequest(ctx context.Context, user model.User, ref, note string, replaces *int64) (*model.Request, error) {
	return s.createRequestFrom(ctx, user, ref, note, replaces, nil)
}

// createRequestFrom is createRequest for a caller that already holds the
// search result the ref came from, as a want from a catalog page does. Its
// artist and title are used as they are, which saves asking the provider to
// describe a ref it has only just returned.
func (s *Server) createRequestFrom(ctx context.Context, user model.User, ref, note string, replaces *int64, known *provider.Result) (*model.Request, error) {
	if user.Role == model.RoleChild {
		return nil, apierr.Forbidden("Adding to Wanted is not available on a child account")
	}
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, apierr.BadRequest("ref is required")
	}
	if len(note) > 2000 {
		return nil, apierr.BadRequest("note must be at most 2000 characters")
	}
	// A replacement names a track the caller can see. Checked here rather than
	// at swap time so a typo is a 404 the user gets an answer to, instead of a
	// request that downloads successfully and then silently replaces nothing.
	if replaces != nil {
		if _, err := s.Store.GetTrack(ctx, user.ID, *replaces); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, apierr.NotFound("the track to replace does not exist")
			}
			return nil, apierr.Internal(err, "loading the track to replace failed")
		}
	}

	// The registry is the only thing that reads a ref, and it reads only the
	// provider name out of it.
	prov, parsed, err := s.Registry.For(ref)
	if err != nil {
		if errors.Is(err, provider.ErrNotFound) {
			return nil, apierr.BadRequest("no provider is configured for this ref")
		}
		return nil, apierr.BadRequest("%s", err.Error())
	}

	// Look the ref up so the request carries a human-readable artist and title.
	// Those two fields are what lets the library scanner complete the request
	// later without the provider's help, so it is worth a round trip.
	var artist, title, artURL string
	var year *int
	if known != nil && known.Ref == ref {
		artist, title, year, artURL = known.Artist, known.Title, known.Year, known.ArtURL
	} else {
		artist, title, year, artURL = s.describeRef(ctx, prov, parsed, ref)
	}

	created, err := s.Store.CreateRequest(ctx, store.NewRequest{
		UserID:          user.ID,
		Ref:             ref,
		Provider:        prov.Name(),
		Artist:          artist,
		Title:           title,
		Year:            year,
		RemoteArtURL:    artURL,
		Note:            note,
		Status:          model.StatePending,
		ReplacesTrackID: replaces,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil, apierr.Conflict("this is already on your Wanted list")
		}
		return nil, apierr.Internal(err, "adding it to Wanted failed")
	}

	// Hand it to the provider now. A provider that is down is not an error: the
	// request stays `pending` and the poller retries, so a request is never
	// lost to a transient outage.
	//
	// Claimed first, so the poller — which submits any pending request without
	// a handle — cannot submit this one too while it is in flight. See
	// store.ClaimSubmission; this was the source of duplicate songs.
	claimed, err := s.Store.ClaimSubmission(ctx, created.ID)
	if err != nil {
		s.log.ErrorContext(ctx, "claiming the request for submission failed", "request_id", created.ID, "err", err)
	}
	if !claimed {
		s.log.InfoContext(ctx, "request created; the poller will submit it", "request_id", created.ID)
		return created, nil
	}
	if handle, err := prov.Request(ctx, ref); err != nil {
		_ = s.Store.ReleaseSubmission(ctx, created.ID)
		switch {
		case errors.Is(err, provider.ErrUnsupported):
			s.log.InfoContext(ctx, "provider does not submit requests; left pending",
				"request_id", created.ID, "provider", prov.Name())
		default:
			s.log.WarnContext(ctx, "handing request to provider failed; will retry",
				"request_id", created.ID, "provider", prov.Name(), "err", err)
		}
	} else if handle == "" {
		// Nothing to poll (the manual provider); the claim has served its
		// purpose and is released so the row reads as it always did.
		_ = s.Store.ReleaseSubmission(ctx, created.ID)
	} else {
		if err := s.Store.SetProviderRequestID(ctx, created.ID, handle); err != nil {
			s.log.ErrorContext(ctx, "recording provider handle failed",
				"request_id", created.ID, "err", err)
		} else {
			_ = s.Store.UpdateRequestStatus(ctx, created.ID, store.StatusUpdate{
				Status: model.StateSearching,
				Detail: "looking for a release",
			})
			if refreshed, err := s.Store.GetRequest(ctx, created.ID); err == nil {
				created = refreshed
			}
		}
	}

	s.log.InfoContext(ctx, "request created",
		"request_id", created.ID, "user_id", user.ID, "provider", prov.Name())
	return created, nil
}

// describeRef asks the provider for a human-readable description of a ref. It
// is best-effort: a provider that cannot search still produces a usable request.
func (s *Server) describeRef(ctx context.Context, prov provider.Provider, parsed provider.Ref, ref string) (artist, title string, year *int, artURL string) {
	results, err := prov.Search(ctx, parsed.ID, parsed.Kind, 10)
	if err != nil {
		return "", "", nil, ""
	}
	for _, res := range results {
		if res.Ref == ref {
			return res.Artist, res.Title, res.Year, res.ArtURL
		}
	}
	return "", "", nil, ""
}

type requestListResponse struct {
	Requests []model.Request `json:"requests"`
	Total    int             `json:"total"`
}

func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	pg, err := page(r)
	if err != nil {
		return err
	}

	filter := store.RequestFilter{UserID: &user.ID}

	all, err := queryBool(r, "all")
	if err != nil {
		return err
	}
	otherUser, err := queryID(r, "user_id")
	if err != nil {
		return err
	}
	if all || otherUser != nil {
		if !user.IsAdmin {
			return apierr.Forbidden("only an administrator may list other people's Wanted items")
		}
		if all {
			filter.UserID = nil
		} else {
			filter.UserID = otherUser
		}
	}

	for _, raw := range splitCSV(r.URL.Query().Get("status")) {
		st := model.RequestState(raw)
		if !st.Valid() {
			return apierr.BadRequest("unknown status %q", raw)
		}
		filter.Statuses = append(filter.Statuses, st)
	}

	reqs, total, err := s.Store.ListRequests(r.Context(), filter, pg)
	if err != nil {
		return apierr.Internal(err, "listing Wanted failed")
	}

	out := make([]model.Request, 0, len(reqs))
	for _, req := range reqs {
		out = append(out, s.decorateRequest(req))
	}
	return writeJSON(w, http.StatusOK, requestListResponse{Requests: out, Total: total})
}

func (s *Server) handleCancelRequest(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if err := s.cancelRequest(r.Context(), mustUser(r), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// cancelRequest is the one implementation of cancelling, shared with MCP.
// Cancelling something already cancelled succeeds: the intent is satisfied.
func (s *Server) cancelRequest(ctx context.Context, user model.User, id int64) error {
	req, err := s.Store.GetRequest(ctx, id)
	if err != nil {
		return storeError(err, "Wanted item %d", id)
	}
	if req.UserID != user.ID && !user.IsAdmin {
		// Report 404 rather than 403 so request ids are not enumerable.
		return apierr.NotFound("Wanted item %d does not exist", id)
	}
	if req.Status == model.StateCancelled {
		return nil
	}

	// Tell the provider, but do not let its failure block the cancellation:
	// the user's intent is recorded either way.
	if prov, err := s.Registry.Get(req.Provider); err == nil && req.ProviderRequestID != "" {
		if err := prov.Cancel(ctx, req.ProviderRequestID); err != nil &&
			!errors.Is(err, provider.ErrUnsupported) && !errors.Is(err, provider.ErrNotFound) {
			s.log.WarnContext(ctx, "provider cancel failed", "request_id", id, "err", err)
		}
	}

	if err := s.Store.UpdateRequestStatus(ctx, id, store.StatusUpdate{
		Status: model.StateCancelled,
		Detail: "cancelled",
	}); err != nil {
		return apierr.Internal(err, "removing it from Wanted failed")
	}

	s.log.InfoContext(ctx, "request cancelled", "request_id", id, "user_id", user.ID)
	return nil
}

// decorateRequest fills in the response-only fields.
func (s *Server) decorateRequest(req model.Request) model.Request {
	req.ArtURL = requestArtURL(req.ID)
	// Defend the contract's promise that progress is non-null only while
	// downloading, even for rows written before that rule existed.
	if req.Status != model.StateDownloading {
		req.Progress = nil
	}
	return req
}

// providerError maps provider failures onto contract error codes. Both an
// unsupported operation and an outage surface as `provider_unavailable`, which
// §7 defines precisely so the app can say "search is down" without implying the
// library is broken.
func providerError(err error, what string) error {
	switch {
	case errors.Is(err, provider.ErrUnsupported):
		return apierr.ProviderUnavailable(err, "this provider does not support %s", what)
	case errors.Is(err, provider.ErrNotFound):
		return apierr.NotFound("the provider has no record of this")
	default:
		return apierr.ProviderUnavailable(err, "%s failed: the acquisition provider is unavailable", what)
	}
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
