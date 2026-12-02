package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// What a child account can see.
//
// The rule is one sentence: **a child sees a track only if an admin shared
// it** — directly, through its album, or through a playlist. Albums and
// artists are visible exactly when they contain a visible track. Adults see
// everything, as they always have.
//
// It is enforced here, in the SQL of every library query, and deliberately not
// in the handlers. A handler-level check is one per endpoint, and the endpoint
// somebody adds next year is the one that forgets it — and the failure is
// silent: a child seeing the whole library looks exactly like a child seeing
// theirs. Down here there is one definition and every query that returns
// library content goes through it, including the ones that only look up a
// single track by id: stream, favourite, history, handoff and alternatives all
// call GetTrack first, so they 404 on an unshared track for free.
//
// The child check reads `users.is_child` from the database inside the query,
// keyed on the viewer's id, rather than trusting a flag the caller passes in.
// Same principle as requireAdmin reading is_admin fresh: making an account a
// child takes effect on its very next request, not at its next token refresh.
// A viewer id that matches no user (tests use 1 freely) is treated as an
// adult, which is what every one of those call sites means.

// ShareKind is what a share points at.
type ShareKind string

const (
	ShareTrack    ShareKind = "track"
	ShareAlbum    ShareKind = "album"
	SharePlaylist ShareKind = "playlist"
)

// Valid reports whether k is a kind that can be shared.
func (k ShareKind) Valid() bool {
	return k == ShareTrack || k == ShareAlbum || k == SharePlaylist
}

// isChildSQL is true when the single bound user id is a child account.
const isChildSQL = `EXISTS (SELECT 1 FROM users vu WHERE vu.id = ? AND vu.is_child = 1)`

// sharedTrackSQL is true when the track aliased `t` has been shared with the
// single bound user id, by any of the three routes.
func sharedTrackSQL(t string) string {
	return `EXISTS (SELECT 1 FROM shares vs WHERE vs.user_id = ? AND (
	        (vs.kind = 'track' AND vs.target_id = ` + t + `.id)
	     OR (vs.kind = 'album' AND vs.target_id = ` + t + `.album_id)
	     OR (vs.kind = 'playlist' AND EXISTS (
	            SELECT 1 FROM playlist_tracks vpt
	             WHERE vpt.playlist_id = vs.target_id AND vpt.track_id = ` + t + `.id))))`
}

// visibleTrack is the condition for "the viewer may see track t".
func visibleTrack(t string, viewer int64) (string, []any) {
	return `(NOT ` + isChildSQL + ` OR ` + sharedTrackSQL(t) + `)`, []any{viewer, viewer}
}

// visibleAlbum is the condition for "the viewer may see album al": it holds a
// track the viewer may see. An album shared whole satisfies that through the
// album route in sharedTrackSQL, so there is no separate album case.
func visibleAlbum(al string, viewer int64) (string, []any) {
	return `(NOT ` + isChildSQL + ` OR EXISTS (
	           SELECT 1 FROM tracks vt WHERE vt.album_id = ` + al + `.id AND ` + sharedTrackSQL("vt") + `))`,
		[]any{viewer, viewer}
}

// visibleArtist is the condition for "the viewer may see artist ar".
func visibleArtist(ar string, viewer int64) (string, []any) {
	return `(NOT ` + isChildSQL + ` OR EXISTS (
	           SELECT 1 FROM tracks vt JOIN albums va ON va.id = vt.album_id
	            WHERE va.artist_id = ` + ar + `.id AND ` + sharedTrackSQL("vt") + `))`,
		[]any{viewer, viewer}
}

// TrackVisible reports whether a viewer may see a track. For callers that
// need a yes/no rather than a row, such as adding a track to a playlist.
func (s *Store) TrackVisible(ctx context.Context, viewer, trackID int64) (bool, error) {
	cond, args := visibleTrack("t", viewer)
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tracks t WHERE t.id = ? AND `+cond,
		append([]any{trackID}, args...)...).Scan(&n)
	return n > 0, err
}

// AlbumVisible reports whether a viewer may see an album, for artwork.
func (s *Store) AlbumVisible(ctx context.Context, viewer, albumID int64) (bool, error) {
	cond, args := visibleAlbum("al", viewer)
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM albums al WHERE al.id = ? AND `+cond,
		append([]any{albumID}, args...)...).Scan(&n)
	return n > 0, err
}

// ArtistVisible reports whether a viewer may see an artist, for artwork.
func (s *Store) ArtistVisible(ctx context.Context, viewer, artistID int64) (bool, error) {
	cond, args := visibleArtist("ar", viewer)
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM artists ar WHERE ar.id = ? AND `+cond,
		append([]any{artistID}, args...)...).Scan(&n)
	return n > 0, err
}

// --- shares -------------------------------------------------------------------

// Share is one thing shared with one account, described for the admin's list.
type Share struct {
	Kind     ShareKind `json:"kind"`
	TargetID int64     `json:"id"`
	// Title and Subtitle describe the target in words, so the admin's list
	// does not need a second round trip per row to say what was shared.
	Title     string    `json:"title"`
	Subtitle  string    `json:"subtitle,omitempty"`
	AlbumID   *int64    `json:"album_id,omitempty"`
	ArtURL    string    `json:"art_url,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// AddShare shares a track, album or playlist with an account.
//
// Idempotent: sharing something already shared is a no-op rather than a
// conflict, because "make sure the kids have this album" is the intent and it
// is satisfied either way.
func (s *Store) AddShare(ctx context.Context, userID int64, kind ShareKind, targetID, by int64) error {
	if !kind.Valid() {
		return fmt.Errorf("share kind %q: %w", kind, ErrBadInput)
	}
	if err := s.assertShareTarget(ctx, kind, targetID); err != nil {
		return err
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE id = ?`, userID).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return fmt.Errorf("user %d: %w", userID, ErrNotFound)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO shares (user_id, kind, target_id, created_by, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id, kind, target_id) DO NOTHING`,
		userID, string(kind), targetID, nullableID(by), formatTime(time.Now()))
	return err
}

// RemoveShare unshares something. Removing what was never shared is
// ErrNotFound, so a client that thinks it removed something learns it did not.
func (s *Store) RemoveShare(ctx context.Context, userID int64, kind ShareKind, targetID int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM shares WHERE user_id = ? AND kind = ? AND target_id = ?`,
		userID, string(kind), targetID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Shares lists what has been shared with an account, newest first. Shares
// whose target no longer exists are left out; the scan tick removes them.
func (s *Store) Shares(ctx context.Context, userID int64) ([]Share, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT sh.kind, sh.target_id, sh.created_at,
		       CASE sh.kind
		         WHEN 'track'    THEN (SELECT t.title FROM tracks t WHERE t.id = sh.target_id)
		         WHEN 'album'    THEN (SELECT al.title FROM albums al WHERE al.id = sh.target_id)
		         WHEN 'playlist' THEN (SELECT p.name FROM playlists p WHERE p.id = sh.target_id)
		       END AS title,
		       CASE sh.kind
		         WHEN 'track'    THEN (SELECT t.artist FROM tracks t WHERE t.id = sh.target_id)
		         WHEN 'album'    THEN (SELECT ar.name FROM albums al JOIN artists ar ON ar.id = al.artist_id
		                                WHERE al.id = sh.target_id)
		         WHEN 'playlist' THEN (SELECT COUNT(*) || ' tracks' FROM playlist_tracks pt
		                                WHERE pt.playlist_id = sh.target_id)
		       END AS subtitle,
		       CASE sh.kind
		         WHEN 'track' THEN (SELECT t.album_id FROM tracks t WHERE t.id = sh.target_id)
		         WHEN 'album' THEN sh.target_id
		       END AS album_id
		  FROM shares sh
		 WHERE sh.user_id = ?
		 ORDER BY sh.created_at DESC, sh.id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []Share{}
	for rows.Next() {
		var sh Share
		var kind, created string
		var title, subtitle sql.NullString
		var albumID sql.NullInt64
		if err := rows.Scan(&kind, &sh.TargetID, &created, &title, &subtitle, &albumID); err != nil {
			return nil, err
		}
		if !title.Valid {
			continue // the target is gone
		}
		sh.Kind = ShareKind(kind)
		sh.Title = title.String
		sh.Subtitle = subtitle.String
		sh.AlbumID = nullInt64(albumID)
		sh.CreatedAt = mustParseTime(created)
		out = append(out, sh)
	}
	return out, rows.Err()
}

// SharedWith lists which accounts something is shared with, for the share
// sheet's checkmarks.
func (s *Store) SharedWith(ctx context.Context, kind ShareKind, targetID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT user_id FROM shares WHERE kind = ? AND target_id = ? ORDER BY user_id`,
		string(kind), targetID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PruneShares removes shares whose target no longer exists. Inert either way
// (ids are never reused), so this is tidiness, run on the scan tick.
func (s *Store) PruneShares(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM shares
		 WHERE (kind = 'track'    AND target_id NOT IN (SELECT id FROM tracks))
		    OR (kind = 'album'    AND target_id NOT IN (SELECT id FROM albums))
		    OR (kind = 'playlist' AND target_id NOT IN (SELECT id FROM playlists))`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) assertShareTarget(ctx context.Context, kind ShareKind, id int64) error {
	var table string
	switch kind {
	case ShareTrack:
		table = "tracks"
	case ShareAlbum:
		table = "albums"
	case SharePlaylist:
		table = "playlists"
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE id = ?`, id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s %d: %w", kind, id, ErrNotFound)
	}
	return nil
}

func nullableID(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}
