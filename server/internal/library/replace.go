package library

import (
	"context"
	"errors"
	"fmt"

	"github.com/austinarlint/mytunes/server/internal/store"
)

// Completing a replacement: swap the new track in, then delete the old one.
//
// The ordering is the safety property and it is not negotiable. The
// replacement is identified first, its per-user state is transplanted second,
// and only then is the original deleted. Every failure before the last step
// leaves the library exactly as it was, so the worst outcome of a replacement
// going wrong is a duplicate the user can see and remove — never a library
// that lost a track in exchange for nothing.
//
// This runs on the scan tick rather than at the moment a request completes,
// because a replacement can be completed by either route (the library scanner
// matching audio on disk, or the provider poller reporting `available`) and
// neither one knows which track the new audio became. The tick does: by then
// the file has been scanned and has a row.

// TrackDeleter deletes a track, moving its audio to the trash.
//
// An interface rather than a *Remover so the scanner keeps owning the tick and
// not the deletion policy, the same way Sweeper does.
type TrackDeleter interface {
	DeleteTrack(ctx context.Context, id int64, by Actor) (*Removal, error)
}

// WithTrackDeleter attaches the deleter used to retire a replaced track.
//
// Optional: without one, replacements still download and still appear in the
// library, and the original is simply left alone. That degrades to "you now
// have both copies", which is a sane thing for a deployment without a trash
// bin to do.
func (s *Scanner) WithTrackDeleter(d TrackDeleter) *Scanner {
	s.deleter = d
	return s
}

// completeReplacements swaps in finished replacements and retires the originals.
//
// Returns the number of tracks actually replaced. Errors are logged rather
// than returned: a replacement that cannot be completed is not a reason to
// report the library scan as failed, and the next tick will try again unless
// the attempt concluded it never can.
func (s *Scanner) completeReplacements(ctx context.Context) int {
	pending, err := s.store.PendingReplacements(ctx)
	if err != nil {
		s.log.ErrorContext(ctx, "listing pending replacements failed", "err", err)
		return 0
	}

	done := 0
	for _, req := range pending {
		if ctx.Err() != nil {
			return done
		}
		if req.ReplacesTrackID == nil || req.AlbumID == nil {
			continue
		}
		oldID := *req.ReplacesTrackID

		old, err := s.store.TrackByID(ctx, oldID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				// The original is already gone — deleted by hand while the
				// replacement was downloading. Nothing to replace, so the
				// request is just a request.
				s.clearReplacement(ctx, req.ID, "the original track no longer exists")
				continue
			}
			s.log.ErrorContext(ctx, "loading the track being replaced failed",
				"request_id", req.ID, "track_id", oldID, "err", err)
			continue
		}

		// What to look for is the *original's* title, not the request's: the
		// request's title is the album or release the provider named, while
		// the thing being replaced is one song.
		replacement, err := s.store.FindReplacementTrack(ctx, *req.AlbumID, old.Title, oldID)
		if err != nil {
			if errors.Is(err, store.ErrNoReplacement) {
				// Give up permanently rather than re-matching on every tick
				// for the life of the database. The user has both copies and
				// can choose; that is a visible, recoverable outcome.
				s.clearReplacement(ctx, req.ID,
					fmt.Sprintf("could not tell which new track replaces %q, so it was left in place", old.Title))
				continue
			}
			s.log.ErrorContext(ctx, "finding a replacement track failed",
				"request_id", req.ID, "err", err)
			continue
		}

		// Playlist places and favourites move first. If this fails the
		// original keeps them and keeps existing.
		if err := s.store.SwapTrack(ctx, oldID, replacement.ID); err != nil {
			s.log.ErrorContext(ctx, "moving playlist and favourite state to the replacement failed",
				"request_id", req.ID, "old", oldID, "new", replacement.ID, "err", err)
			continue
		}

		// Last. Everything above is reversible by hand; this is the step that
		// takes a file off the disk, so nothing is allowed to run after it.
		if s.deleter != nil {
			by := Actor{ID: req.UserID, Username: "replacement"}
			if _, err := s.deleter.DeleteTrack(ctx, oldID, by); err != nil {
				// The swap already happened, so the user has the new track in
				// their playlists and the old file is still on disk. A
				// duplicate on disk is the right way to fail here.
				s.log.ErrorContext(ctx, "retiring the replaced track failed; both copies remain",
					"request_id", req.ID, "old", oldID, "new", replacement.ID, "err", err)
				s.clearReplacement(ctx, req.ID, "the replacement is in your library; the old copy could not be removed")
				continue
			}
		}

		s.clearReplacement(ctx, req.ID, "")
		done++
		s.log.InfoContext(ctx, "replaced a track",
			"request_id", req.ID, "old", oldID, "new", replacement.ID,
			"title", replacement.Title, "deleted", s.deleter != nil)
	}
	return done
}

// clearReplacement stops a request being treated as a replacement, recording
// why in the detail the user sees when there is something worth saying.
func (s *Scanner) clearReplacement(ctx context.Context, requestID int64, detail string) {
	if err := s.store.ClearReplacement(ctx, requestID, detail); err != nil {
		s.log.WarnContext(ctx, "clearing a replacement marker failed",
			"request_id", requestID, "err", err)
	}
}
