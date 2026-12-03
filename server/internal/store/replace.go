package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// Replacing a track: "find me a better copy of this".
//
// The whole feature turns on one rule, and everything here exists to enforce
// it: **the original is never deleted until the replacement is actually in the
// library.** A request that fails, is cancelled, downloads something
// unrecognisable or produces an album the new track cannot be identified in
// leaves the original exactly where it was. The worst outcome is a duplicate,
// which the user can delete; the outcome this must never have is a library
// that lost a track in exchange for nothing.

// ErrNoReplacement means the finished request's audio could not be matched to
// a single track, so there is nothing to swap in.
var ErrNoReplacement = errors.New("store: no replacement track could be identified")

// PendingReplacements returns requests that have become available and still
// have an original to replace.
//
// Kept separate from the reconcile loop's own query because a replacement can
// also be completed by the provider poller, which does not scan the library.
// Either route marks the request available; this is how the swap is picked up
// regardless of which one did.
func (s *Store) PendingReplacements(ctx context.Context) ([]model.Request, error) {
	rows, err := s.db.QueryContext(ctx, requestColumns+`
		 WHERE status = ? AND replaces_track_id IS NOT NULL AND album_id IS NOT NULL
		 ORDER BY id`, string(model.StateAvailable))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []model.Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ClearReplacement forgets a request's intention to replace a track, and
// optionally records why in the detail the user sees.
//
// Called once the swap has happened, and also when it cannot: a replacement
// that can never be matched must stop being retried on every scan, or it would
// re-run the matching for the life of the database.
//
// Deliberately not `UpdateRequestStatus`: that takes a status and would have
// to be handed one, and a replacement outcome is not a state transition — the
// request is `available` either way, because the audio did arrive. The only
// thing that changed is whether it displaced anything.
func (s *Store) ClearReplacement(ctx context.Context, requestID int64, detail string) error {
	if detail != "" {
		_, err := s.db.ExecContext(ctx, `
			UPDATE requests
			   SET replaces_track_id = NULL, status_detail = ?, updated_at = ?
			 WHERE id = ?`, detail, formatTime(time.Now()), requestID)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE requests SET replaces_track_id = NULL, updated_at = ? WHERE id = ?`,
		formatTime(time.Now()), requestID)
	return err
}

// FindReplacementTrack picks the track in albumID that replaces `want`.
//
// Matching is on the normalised title, in three passes, from strictest to
// loosest. It deliberately stops rather than guessing: a wrong match would
// delete the user's track and hand them a different song, which is worse than
// doing nothing and far worse than a duplicate.
func (s *Store) FindReplacementTrack(ctx context.Context, albumID int64, want string, excludeTrackID int64) (*model.Track, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.album_id, t.artist, al.title, t.title, t.disc, t.number,
		       t.duration_s, t.format, t.bitrate, t.size, t.path, 0, NULL, NULL,
		       NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL
		  FROM tracks t
		  JOIN albums al ON al.id = t.album_id
		 WHERE t.album_id = ? AND t.id <> ?`, albumID, excludeTrackID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	candidates, err := s.scanTracks(rows)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, ErrNoReplacement
	}

	// An album with exactly one track is unambiguous whatever it is called.
	// This is the common case for a single-track provider result, and insisting
	// on a title match there would reject correct replacements whose title the
	// provider spelled differently.
	if len(candidates) == 1 {
		return &candidates[0], nil
	}

	target := normaliseTitle(want)
	if target == "" {
		return nil, ErrNoReplacement
	}

	// Pass 1: exact normalised equality, and exactly one of them.
	var exact []model.Track
	for _, c := range candidates {
		if normaliseTitle(c.Title) == target {
			exact = append(exact, c)
		}
	}
	if len(exact) == 1 {
		return &exact[0], nil
	}
	if len(exact) > 1 {
		// Two tracks on one album with the same normalised title. Picking
		// either is a coin flip, so pick neither.
		return nil, ErrNoReplacement
	}

	// Pass 2: one candidate contains the target, or the target contains it.
	// Covers "Weird Fishes" against "Weird Fishes / Arpeggi" in either
	// direction, which is the ordinary case of a provider naming a track a
	// little differently.
	var contains []model.Track
	for _, c := range candidates {
		got := normaliseTitle(c.Title)
		if got == "" {
			continue
		}
		if strings.Contains(got, target) || strings.Contains(target, got) {
			contains = append(contains, c)
		}
	}
	if len(contains) == 1 {
		return &contains[0], nil
	}

	// No third pass. Fuzzy distance scoring is where a replacement quietly
	// deletes the wrong song, and the cost of giving up is a duplicate the
	// user can see and remove.
	return nil, ErrNoReplacement
}

// normaliseTitle reduces a title to the part worth comparing.
//
// Lowercased, with everything that is not a letter or digit dropped. That is
// blunt on purpose: provider titles differ by punctuation, spacing, bracketed
// qualifiers and the odd emoji, and none of those are the song.
func normaliseTitle(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SwapTrack moves a track's per-user state onto its replacement.
//
// Playlist membership and favourites are the only things that are *about* the
// song rather than about the file, and they are exactly what a user would be
// upset to lose: replacing a track with a better copy should not drop it out of
// the four playlists it was in. Play history is left on the old row — it
// records what was played, which is a fact about the past.
//
// One transaction, because half a swap is worse than none: a track that lost
// its playlist places without gaining them back would simply vanish from them.
func (s *Store) SwapTrack(ctx context.Context, oldID, newID int64) error {
	if oldID == newID {
		return errors.New("store: cannot swap a track with itself")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Playlists. A playlist that somehow holds both already keeps its own
	// entry for the new track, so the old one is dropped rather than
	// duplicated — hence the delete-then-update order and the NOT EXISTS.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM playlist_tracks
		 WHERE track_id = ?
		   AND EXISTS (SELECT 1 FROM playlist_tracks pt2
		                WHERE pt2.playlist_id = playlist_tracks.playlist_id
		                  AND pt2.track_id = ?)`, oldID, newID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE playlist_tracks SET track_id = ? WHERE track_id = ?`, newID, oldID); err != nil {
		return err
	}

	// Favourites, for every user who had one. INSERT OR IGNORE because a user
	// may already have favourited the replacement.
	if _, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO favorites (user_id, track_id, created_at)
		SELECT user_id, ?, created_at FROM favorites WHERE track_id = ?`,
		newID, oldID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM favorites WHERE track_id = ?`, oldID); err != nil {
		return err
	}

	// Any device parked on the old track follows it, so a handoff after a
	// replacement does not point at a file that is about to be deleted.
	if _, err := tx.ExecContext(ctx,
		`UPDATE playback_devices SET track_id = ? WHERE track_id = ?`, newID, oldID); err != nil {
		return err
	}

	return tx.Commit()
}

// TrackByID loads a track without a user's view of it, for internal callers
// that only need its identity (the replacement machinery, which runs on a
// timer and belongs to no user).
func (s *Store) TrackByID(ctx context.Context, id int64) (*model.Track, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT t.id, t.album_id, t.artist, al.title, t.title, t.disc, t.number,
		       t.duration_s, t.format, t.bitrate, t.size, t.path, 0, NULL, NULL,
		       NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL
		  FROM tracks t
		  JOIN albums al ON al.id = t.album_id
		 WHERE t.id = ?`, id)
	t, err := s.scanTrack(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}
