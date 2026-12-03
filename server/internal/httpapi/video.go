package httpapi

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/model"
	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/trash"
)

// Music videos (docs/API.md §18).
//
// The server finds and fetches them; the apps decide when to play one. That
// split is deliberate: whether a video is worth its data — Wi-Fi or cellular,
// Low Data Mode, the person's own setting — is something only the device
// knows, so the API offers the video beside the song and never chooses for
// the client.

type videoResponse struct {
	Video *model.TrackVideo `json:"video"`
}

// handleRequestVideo implements POST /library/tracks/{id}/video: find this
// song's music video. 202 when a search started, 200 when the video was
// already available or under way; either way the body is where it has got to.
func (s *Server) handleRequestVideo(w http.ResponseWriter, r *http.Request) error {
	if err := forbidChild(r, "Finding music videos"); err != nil {
		return err
	}
	if s.Videos == nil {
		return apierr.NotFound("music videos are not available on this server")
	}
	user := mustUser(r)
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.Store.GetTrack(r.Context(), user.ID, id); err != nil {
		return storeError(err, "track %d", id)
	}
	started, err := s.Videos.Request(r.Context(), id, user.ID)
	if err != nil {
		return apierr.Internal(err, "asking for the video of track %d failed", id)
	}
	track, err := s.Store.GetTrack(r.Context(), user.ID, id)
	if err != nil {
		return storeError(err, "track %d", id)
	}
	withStreamURL(track)
	status := http.StatusOK
	if started {
		status = http.StatusAccepted
	}
	return writeJSON(w, status, videoResponse{Video: track.Video})
}

// handleRequestAlbumVideos implements POST /library/albums/{id}/videos: find
// the music video of every song on the album that has none yet.
func (s *Server) handleRequestAlbumVideos(w http.ResponseWriter, r *http.Request) error {
	if err := forbidChild(r, "Finding music videos"); err != nil {
		return err
	}
	if s.Videos == nil {
		return apierr.NotFound("music videos are not available on this server")
	}
	user := mustUser(r)
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if _, _, err := s.Store.GetAlbum(r.Context(), user.ID, id); err != nil {
		return storeError(err, "album %d", id)
	}
	tracks, err := s.Store.AlbumTracks(r.Context(), user.ID, id)
	if err != nil {
		return apierr.Internal(err, "listing album %d failed", id)
	}
	requested := 0
	for _, t := range tracks {
		started, err := s.Videos.Request(r.Context(), t.ID, user.ID)
		if err != nil {
			return apierr.Internal(err, "asking for the video of track %d failed", t.ID)
		}
		if started {
			requested++
		}
	}
	return writeJSON(w, http.StatusAccepted, map[string]int{"requested": requested, "tracks": len(tracks)})
}

// handleDeleteVideo implements DELETE /library/tracks/{id}/video: take the
// video away and keep the song. Asking again afterwards searches afresh.
func (s *Server) handleDeleteVideo(w http.ResponseWriter, r *http.Request) error {
	if err := forbidChild(r, "Removing music videos"); err != nil {
		return err
	}
	user := mustUser(r)
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if _, err := s.Store.GetTrack(r.Context(), user.ID, id); err != nil {
		return storeError(err, "track %d", id)
	}
	remover, err := s.remover()
	if err != nil {
		return err
	}
	if err := remover.RemoveVideo(r.Context(), id, s.actor(r)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return apierr.NotFound("track %d has no music video", id)
		}
		if errors.Is(err, trash.ErrOutsideRoot) {
			return apierr.Internal(err, "refusing to delete a file outside the music root")
		}
		return apierr.Internal(err, "removing the video of track %d failed", id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handleVideo implements GET and HEAD /tracks/{id}/video: the video, with
// Range support, exactly as /stream serves the audio. The file is a
// fast-start MP4 (the index first), so a player starts on the first few
// hundred kilobytes and seeks with a Range request.
func (s *Server) handleVideo(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	track, err := s.Store.GetTrack(r.Context(), user.ID, id)
	if err != nil {
		return storeError(err, "track %d", id)
	}
	if track.Video == nil || track.Video.Status != model.VideoAvailable || track.Video.Path == "" {
		return apierr.NotFound("track %d has no music video", id)
	}

	f, err := os.Open(track.Video.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.log.WarnContext(r.Context(), "music video file is missing", "track_id", id, "path", track.Video.Path)
			return apierr.NotFound("the video for track %d is no longer on disk", id)
		}
		return apierr.Internal(err, "opening the video of track %d failed", id)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return apierr.Internal(err, "reading the video of track %d failed", id)
	}

	// Stated rather than inferred: the server image has no MIME table, and
	// a player handed application/octet-stream may refuse to try.
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etagFor(fi))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	dropUnknownRangeUnit(r)
	http.ServeContent(w, r, filepath.Base(track.Video.Path), fi.ModTime(), f)
	return nil
}
