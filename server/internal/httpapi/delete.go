package httpapi

import (
	"errors"
	"net/http"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/library"
	"github.com/austinarlint/mytunes/server/internal/trash"
)

// DELETE /library/tracks/{id} and DELETE /library/albums/{id}.
//
// Who may delete: any authenticated user, like the rest of the library API.
// The library is shared and so is a delete, which is an argument for making it
// admin-only — but playlists and favourites are the per-user layer and the
// library deliberately is not, and a household server whose second account
// cannot tidy up is a worse product than one where it can. What makes that
// safe is not a permission check: it is that a delete is a move to the trash
// with a thirty-day retention, that it names the track before it happens, and
// that the manifest records who asked. A permission check would only move the
// mistake, and would not make it recoverable.
//
// 204 on success. The contract gives DELETE /playlists/{id} and
// DELETE /requests/{id} the same shape, and a body describing what cascaded
// would be a body no client reads — the app updates its list from what it
// already knows. What cascaded goes to the log instead, where it can be
// audited.

func (s *Server) handleDeleteTrack(w http.ResponseWriter, r *http.Request) error {
	if err := forbidChild(r, "Deleting songs"); err != nil {
		return err
	}
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	remover, err := s.remover()
	if err != nil {
		return err
	}
	if _, err := remover.DeleteTrack(r.Context(), id, s.actor(r)); err != nil {
		return deleteError(err, "track %d", id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleDeleteAlbum(w http.ResponseWriter, r *http.Request) error {
	if err := forbidChild(r, "Deleting albums"); err != nil {
		return err
	}
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	remover, err := s.remover()
	if err != nil {
		return err
	}
	if _, err := remover.DeleteAlbum(r.Context(), id, s.actor(r)); err != nil {
		return deleteError(err, "album %d", id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// actor is who asked, for the trash manifest and the audit line.
func (s *Server) actor(r *http.Request) library.Actor {
	user := mustUser(r)
	return library.Actor{ID: user.ID, Username: user.Username}
}

// remover reports a server built without one as an internal error rather than
// panicking. Deps.Remover is optional only so that the many tests which build
// a read-only API surface do not all have to construct a trash bin.
func (s *Server) remover() (*library.Remover, error) {
	if s.Remover == nil {
		return nil, apierr.Internal(errors.New("httpapi: no remover configured"),
			"deleting from the library is not available on this server")
	}
	return s.Remover, nil
}

// deleteError maps the delete path's failures onto contract codes.
//
// trash.ErrOutsideRoot is the interesting one. It means a library row's path
// did not resolve to a regular file inside the music root — a symlink out, a
// path that climbs out, or a music root that moved under the server. None of
// those are the client's fault and none of them are retryable, so it is a 500
// with a generic message; the loud log line is written where the refusal
// happens, in trash.Discard, with the path that caused it.
func deleteError(err error, what string, args ...any) error {
	if errors.Is(err, trash.ErrOutsideRoot) {
		return apierr.Internal(err, "refusing to delete a file outside the music root")
	}
	return storeError(err, what, args...)
}
