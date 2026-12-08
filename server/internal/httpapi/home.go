package httpapi

import (
	"errors"
	"net/http"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/recommend"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// The home screen, mixes and recommendations (docs/API.md §19). The work is
// in internal/recommend; these handlers decorate what it returns with this
// API's URLs and map its errors.

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	home, err := s.recs.Home(r.Context(), user)
	if err != nil {
		return apierr.Internal(err, "building the home screen failed")
	}
	s.decorateHome(home)
	out := s.similarHome(r.Context(), user, home.TopArtists)
	out.Home = home
	return writeJSON(w, http.StatusOK, out)
}

func (s *Server) decorateHome(h *recommend.Home) {
	for i := range h.RecentlyPlayed {
		h.RecentlyPlayed[i].ArtURL = albumArtURL(h.RecentlyPlayed[i].ID)
	}
	for i := range h.JumpBackIn {
		h.JumpBackIn[i].ArtURL = albumArtURL(h.JumpBackIn[i].ID)
	}
	for i := range h.RecentlyAdded {
		h.RecentlyAdded[i].ArtURL = albumArtURL(h.RecentlyAdded[i].ID)
	}
	for i := range h.Rediscover {
		h.Rediscover[i].ArtURL = albumArtURL(h.Rediscover[i].ID)
	}
	for i := range h.TopArtists {
		h.TopArtists[i].ArtURL = artistArtURL(h.TopArtists[i].ID)
	}
	if h.FansAlsoLike != nil {
		h.FansAlsoLike.Artist.ArtURL = artistArtURL(h.FansAlsoLike.Artist.ID)
		for i := range h.FansAlsoLike.Items {
			h.FansAlsoLike.Items[i].ArtURL = artistArtURL(h.FansAlsoLike.Items[i].ID)
		}
	}
	for i := range h.Wanted {
		h.Wanted[i] = s.decorateRequest(h.Wanted[i])
	}
}

func (s *Server) handleGetMix(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	mix, err := s.recs.Mix(r.Context(), user, r.PathValue("id"))
	if errors.Is(err, recommend.ErrNotFound) {
		return apierr.NotFound("mix %q does not exist", r.PathValue("id"))
	}
	if err != nil {
		return apierr.Internal(err, "building the mix failed")
	}
	decorateTracks(mix.Tracks)
	return writeJSON(w, http.StatusOK, mix)
}

func (s *Server) handleRelatedArtists(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if _, _, err := s.Store.GetArtist(r.Context(), user.ID, id); err != nil {
		return storeError(err, "artist %d", id)
	}
	limit, err := queryInt(r, "limit", 10)
	if err != nil {
		return err
	}
	if limit <= 0 || limit > 20 {
		limit = 20
	}
	artists, err := s.recs.Related(r.Context(), user, id, limit)
	if err != nil {
		return apierr.Internal(err, "finding related artists failed")
	}
	for i := range artists {
		artists[i].ArtURL = artistArtURL(artists[i].ID)
	}
	return writeJSON(w, http.StatusOK, listResponse{Items: artists, Total: len(artists)})
}

func (s *Server) handleRediscover(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	pg, err := page(r)
	if err != nil {
		return err
	}
	items, total, err := s.recs.Rediscover(r.Context(), user, pg)
	if err != nil {
		return apierr.Internal(err, "finding albums to rediscover failed")
	}
	for i := range items {
		items[i].ArtURL = albumArtURL(items[i].ID)
	}
	return writeJSON(w, http.StatusOK, listResponse{Items: items, Total: total})
}

type suggestionsResponse struct {
	Items  []recommend.Suggestion      `json:"items"`
	Total  int                         `json:"total"`
	Status recommend.SuggestionsStatus `json:"status"`
}

func (s *Server) handleSuggestions(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	pg, err := page(r)
	if err != nil {
		return err
	}
	items, total, status, err := s.recs.Suggestions(r.Context(), user, store.Page{Limit: pg.Limit, Offset: pg.Offset})
	if err != nil {
		return apierr.Internal(err, "finding suggestions failed")
	}
	return writeJSON(w, http.StatusOK, suggestionsResponse{Items: items, Total: total, Status: status})
}
