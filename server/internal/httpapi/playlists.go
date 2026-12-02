package httpapi

import (
	"net/http"
	"strings"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/model"
)

const maxPlaylistName = 200

func (s *Server) handleListPlaylists(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	pg, err := page(r)
	if err != nil {
		return err
	}
	playlists, total, err := s.Store.ListPlaylists(r.Context(), user.ID, pg)
	if err != nil {
		return apierr.Internal(err, "listing playlists failed")
	}
	return writeJSON(w, http.StatusOK, listResponse{Items: playlists, Total: total})
}

type playlistNameBody struct {
	Name string `json:"name"`
}

func (s *Server) handleCreatePlaylist(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	var body playlistNameBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	name, err := validPlaylistName(body.Name)
	if err != nil {
		return err
	}

	pl, err := s.Store.CreatePlaylist(r.Context(), user.ID, name)
	if err != nil {
		return apierr.Internal(err, "creating the playlist failed")
	}
	return writeJSON(w, http.StatusCreated, model.PlaylistDetail{
		Playlist: *pl,
		Tracks:   []model.Track{},
	})
}

func (s *Server) handleGetPlaylist(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	pl, err := s.Store.GetPlaylist(r.Context(), user.ID, id)
	if err != nil {
		return storeError(err, "playlist %d", id)
	}
	tracks, err := s.Store.PlaylistTracks(r.Context(), user.ID, id)
	if err != nil {
		return apierr.Internal(err, "listing playlist %d tracks failed", id)
	}
	decorateTracks(tracks)
	return writeJSON(w, http.StatusOK, model.PlaylistDetail{Playlist: *pl, Tracks: tracks})
}

func (s *Server) handlePatchPlaylist(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	var body playlistNameBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	name, err := validPlaylistName(body.Name)
	if err != nil {
		return err
	}

	if err := s.Store.RenamePlaylist(r.Context(), user.ID, id, name); err != nil {
		return storeError(err, "playlist %d", id)
	}
	pl, err := s.Store.GetPlaylist(r.Context(), user.ID, id)
	if err != nil {
		return storeError(err, "playlist %d", id)
	}
	tracks, err := s.Store.PlaylistTracks(r.Context(), user.ID, id)
	if err != nil {
		return apierr.Internal(err, "listing playlist %d tracks failed", id)
	}
	decorateTracks(tracks)
	return writeJSON(w, http.StatusOK, model.PlaylistDetail{Playlist: *pl, Tracks: tracks})
}

func (s *Server) handleDeletePlaylist(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if err := s.Store.DeletePlaylist(r.Context(), user.ID, id); err != nil {
		return storeError(err, "playlist %d", id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type addTracksBody struct {
	TrackIDs []int64 `json:"track_ids"`
	Position *int    `json:"position"`
}

func (s *Server) handleAddPlaylistTracks(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	var body addTracksBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if len(body.TrackIDs) == 0 {
		return apierr.BadRequest("track_ids must contain at least one track")
	}
	if len(body.TrackIDs) > 1000 {
		return apierr.BadRequest("track_ids must contain at most 1000 tracks")
	}
	for _, tid := range body.TrackIDs {
		if tid <= 0 {
			return apierr.BadRequest("track_ids must be positive integers")
		}
	}
	if body.Position != nil && *body.Position < 0 {
		return apierr.BadRequest("position must not be negative")
	}

	if err := s.Store.AddPlaylistTracks(r.Context(), user.ID, id, body.TrackIDs, body.Position); err != nil {
		return storeError(err, "playlist %d", id)
	}
	return s.handleGetPlaylist(w, r)
}

func (s *Server) handleRemovePlaylistTrack(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	trackID, err := pathInt(r, "track_id")
	if err != nil {
		return err
	}
	if err := s.Store.RemovePlaylistTrack(r.Context(), user.ID, id, trackID); err != nil {
		return storeError(err, "track %d in playlist %d", trackID, id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type orderBody struct {
	TrackIDs []int64 `json:"track_ids"`
}

func (s *Server) handleReorderPlaylist(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	var body orderBody
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.TrackIDs == nil {
		return apierr.BadRequest("track_ids is required")
	}

	if err := s.Store.ReorderPlaylist(r.Context(), user.ID, id, body.TrackIDs); err != nil {
		return storeError(err, "playlist %d", id)
	}
	return s.handleGetPlaylist(w, r)
}

func validPlaylistName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", apierr.BadRequest("name is required")
	}
	if len(name) > maxPlaylistName {
		return "", apierr.BadRequest("name must be at most %d characters", maxPlaylistName)
	}
	return name, nil
}
