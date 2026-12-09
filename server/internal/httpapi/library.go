package httpapi

import (
	"net/http"
	"strings"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
)

func (s *Server) handleListArtists(w http.ResponseWriter, r *http.Request) error {
	pg, err := page(r)
	if err != nil {
		return err
	}
	artists, total, err := s.Store.ListArtists(r.Context(), mustUser(r).ID, pg)
	if err != nil {
		return apierr.Internal(err, "listing artists failed")
	}
	for i := range artists {
		artists[i].ArtURL = artistArtURL(artists[i].ID)
	}
	return writeJSON(w, http.StatusOK, listResponse{Items: artists, Total: total})
}

func (s *Server) handleGetArtist(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	viewer := mustUser(r).ID
	artist, _, err := s.Store.GetArtist(r.Context(), viewer, id)
	if err != nil {
		return storeError(err, "artist %d", id)
	}
	artist.ArtURL = artistArtURL(artist.ID)

	// §5: "album objects, newest first".
	albums, _, err := s.Store.ListAlbums(r.Context(), viewer, &id, store.SortAdded,
		store.Page{Limit: store.MaxPageLimit, Offset: 0})
	if err != nil {
		return apierr.Internal(err, "listing albums for artist %d failed", id)
	}
	for i := range albums {
		albums[i].ArtURL = albumArtURL(albums[i].ID)
	}
	if albums == nil {
		albums = []model.Album{}
	}

	return writeJSON(w, http.StatusOK, model.ArtistDetail{Artist: *artist, Albums: albums})
}

func (s *Server) handleListAlbums(w http.ResponseWriter, r *http.Request) error {
	pg, err := page(r)
	if err != nil {
		return err
	}
	artistID, err := queryID(r, "artist_id")
	if err != nil {
		return err
	}
	sort, err := store.ParseAlbumSort(strings.TrimSpace(r.URL.Query().Get("sort")))
	if err != nil {
		return apierr.BadRequest("%s", err.Error())
	}

	albums, total, err := s.Store.ListAlbums(r.Context(), mustUser(r).ID, artistID, sort, pg)
	if err != nil {
		return apierr.Internal(err, "listing albums failed")
	}
	for i := range albums {
		albums[i].ArtURL = albumArtURL(albums[i].ID)
	}
	return writeJSON(w, http.StatusOK, listResponse{Items: albums, Total: total})
}

func (s *Server) handleGetAlbum(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	album, _, err := s.Store.GetAlbum(r.Context(), user.ID, id)
	if err != nil {
		return storeError(err, "album %d", id)
	}
	album.ArtURL = albumArtURL(album.ID)

	tracks, err := s.Store.AlbumTracks(r.Context(), user.ID, id)
	if err != nil {
		return apierr.Internal(err, "listing tracks for album %d failed", id)
	}
	decorateTracks(tracks)

	return writeJSON(w, http.StatusOK, model.AlbumDetail{Album: *album, Tracks: tracks})
}

func (s *Server) handleListTracks(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	pg, err := page(r)
	if err != nil {
		return err
	}
	albumID, err := queryID(r, "album_id")
	if err != nil {
		return err
	}
	artistID, err := queryID(r, "artist_id")
	if err != nil {
		return err
	}

	tracks, total, err := s.Store.ListTracks(r.Context(), user.ID, store.TrackFilter{
		AlbumID:  albumID,
		ArtistID: artistID,
		Query:    r.URL.Query().Get("q"),
	}, pg)
	if err != nil {
		return apierr.Internal(err, "listing tracks failed")
	}
	decorateTracks(tracks)
	return writeJSON(w, http.StatusOK, listResponse{Items: tracks, Total: total})
}

func (s *Server) handleListFavorites(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	pg, err := page(r)
	if err != nil {
		return err
	}
	tracks, total, err := s.Store.ListFavorites(r.Context(), user.ID, pg)
	if err != nil {
		return apierr.Internal(err, "listing favourites failed")
	}
	decorateTracks(tracks)
	return writeJSON(w, http.StatusOK, listResponse{Items: tracks, Total: total})
}

type favoriteBody struct {
	Favorite bool `json:"favorite"`
}

func (s *Server) handleSetFavorite(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	var body favoriteBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}

	if _, err := s.Store.GetTrack(r.Context(), user.ID, id); err != nil {
		return storeError(err, "track %d", id)
	}
	if err := s.Store.SetFavorite(r.Context(), user.ID, id, body.Favorite); err != nil {
		return apierr.Internal(err, "updating the favourite failed")
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type historyBody struct {
	TrackID  int64  `json:"track_id"`
	PlayedAt string `json:"played_at"`
	MsPlayed int64  `json:"ms_played"`
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	var body historyBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.TrackID <= 0 {
		return apierr.BadRequest("track_id is required")
	}
	if body.MsPlayed < 0 {
		return apierr.BadRequest("ms_played must not be negative")
	}

	playedAt, err := parseOptionalTime(body.PlayedAt)
	if err != nil {
		return apierr.BadRequest("played_at must be an RFC3339 timestamp: %v", err)
	}

	if _, err := s.Store.GetTrack(r.Context(), user.ID, body.TrackID); err != nil {
		return storeError(err, "track %d", body.TrackID)
	}
	if err := s.Store.AddHistory(r.Context(), user.ID, body.TrackID, playedAt, body.MsPlayed); err != nil {
		return apierr.Internal(err, "recording play history failed")
	}

	// 202: fire and forget, per §6.
	w.WriteHeader(http.StatusAccepted)
	return nil
}

type signalBody struct {
	TrackID  int64  `json:"track_id"`
	Kind     string `json:"kind"`
	At       string `json:"at"`
	MsPlayed int64  `json:"ms_played"`
}

// handleSignal records a skip or a pick (§22.4). Fire and forget, like
// history.
func (s *Server) handleSignal(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	var body signalBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.TrackID <= 0 {
		return apierr.BadRequest("track_id is required")
	}
	if body.Kind != store.SignalSkip && body.Kind != store.SignalPick {
		return apierr.BadRequest("kind must be %q or %q", store.SignalSkip, store.SignalPick)
	}
	if body.MsPlayed < 0 {
		return apierr.BadRequest("ms_played must not be negative")
	}
	at, err := parseOptionalTime(body.At)
	if err != nil {
		return apierr.BadRequest("at must be an RFC3339 timestamp: %v", err)
	}
	if _, err := s.Store.GetTrack(r.Context(), user.ID, body.TrackID); err != nil {
		return storeError(err, "track %d", body.TrackID)
	}
	if err := s.Store.AddSignal(r.Context(), user.ID, body.TrackID, body.Kind, at, body.MsPlayed); err != nil {
		return apierr.Internal(err, "recording the %s failed", body.Kind)
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}

// decorateTracks fills in the response-only stream_url, and the video's.
func decorateTracks(tracks []model.Track) {
	for i := range tracks {
		withStreamURL(&tracks[i])
	}
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) error {
	state, err := s.Store.SyncState(r.Context(), mustUser(r).ID)
	if err != nil {
		return apierr.Internal(err, "reading the sync state failed")
	}
	// Never cached: the whole point is a fresh answer every time it is asked.
	w.Header().Set("Cache-Control", "no-store")
	return writeJSON(w, http.StatusOK, state)
}
