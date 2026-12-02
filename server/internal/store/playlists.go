package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// ErrBadInput signals input the store can reject on its own (for example a
// reorder that is not a permutation of the playlist's current members).
var ErrBadInput = errors.New("invalid input")

const playlistSelect = `
SELECT p.id, p.name, p.user_id, p.created_at, p.updated_at,
       (SELECT COUNT(*) FROM playlist_tracks pt WHERE pt.playlist_id = p.id) AS track_count,
       (SELECT COALESCE(SUM(t.duration_s), 0)
          FROM playlist_tracks pt JOIN tracks t ON t.id = pt.track_id
         WHERE pt.playlist_id = p.id) AS duration_s
  FROM playlists p`

// ListPlaylists returns a user's playlists ordered by name.
func (s *Store) ListPlaylists(ctx context.Context, userID int64, p Page) ([]model.Playlist, int, error) {
	p = p.clamp()

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM playlists WHERE user_id = ?`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.db.QueryContext(ctx,
		playlistSelect+` WHERE p.user_id = ? ORDER BY p.name COLLATE NOCASE ASC LIMIT ? OFFSET ?`,
		userID, p.Limit, p.Offset)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	out := []model.Playlist{}
	for rows.Next() {
		pl, err := scanPlaylist(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, pl)
	}
	return out, total, rows.Err()
}

// CreatePlaylist makes a new playlist for a user.
func (s *Store) CreatePlaylist(ctx context.Context, userID int64, name string) (*model.Playlist, error) {
	now := formatTime(time.Now())
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO playlists (user_id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`,
		userID, name, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetPlaylist(ctx, userID, id)
}

// GetPlaylist loads one of a user's playlists. A playlist belonging to another
// user reports ErrNotFound rather than a permission error, so playlist ids are
// not enumerable.
func (s *Store) GetPlaylist(ctx context.Context, userID, id int64) (*model.Playlist, error) {
	row := s.db.QueryRowContext(ctx, playlistSelect+` WHERE p.id = ? AND p.user_id = ?`, id, userID)
	pl, err := scanPlaylist(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &pl, nil
}

// RenamePlaylist changes a playlist's name.
func (s *Store) RenamePlaylist(ctx context.Context, userID, id int64, name string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE playlists SET name = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
		name, formatTime(time.Now()), id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePlaylist removes a playlist and its membership rows.
func (s *Store) DeletePlaylist(ctx context.Context, userID, id int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM playlists WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PlaylistTracks returns a playlist's tracks in playlist order.
func (s *Store) PlaylistTracks(ctx context.Context, userID, playlistID int64) ([]model.Track, error) {
	rows, err := s.db.QueryContext(ctx,
		trackSelect+`
		  JOIN playlist_tracks pt ON pt.track_id = t.id
		 WHERE pt.playlist_id = ?
		 ORDER BY pt.position ASC, pt.id ASC`,
		userID, playlistID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return s.scanTracks(rows)
}

// AddPlaylistTracks inserts tracks at position, or appends when position is nil.
//
// Positions are kept dense and 0-based: everything at or after the insertion
// point shifts right. A position past the end appends.
func (s *Store) AddPlaylistTracks(ctx context.Context, userID, playlistID int64, trackIDs []int64, position *int) error {
	if len(trackIDs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := assertPlaylistOwned(ctx, tx, userID, playlistID); err != nil {
		return err
	}

	// Reject unknown tracks up front: a playlist referring to a track that does
	// not exist would silently shrink.
	for _, tid := range trackIDs {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tracks WHERE id = ?`, tid).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("track %d does not exist: %w", tid, ErrNotFound)
		}
	}

	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM playlist_tracks WHERE playlist_id = ?`, playlistID).Scan(&count); err != nil {
		return err
	}

	at := count
	if position != nil {
		at = *position
		if at < 0 {
			at = 0
		}
		if at > count {
			at = count
		}
	}

	if at < count {
		if _, err := tx.ExecContext(ctx,
			`UPDATE playlist_tracks SET position = position + ?
			  WHERE playlist_id = ? AND position >= ?`,
			len(trackIDs), playlistID, at); err != nil {
			return err
		}
	}

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO playlist_tracks (playlist_id, track_id, position) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for i, tid := range trackIDs {
		if _, err := stmt.ExecContext(ctx, playlistID, tid, at+i); err != nil {
			return err
		}
	}

	if err := touchPlaylist(ctx, tx, playlistID); err != nil {
		return err
	}
	return tx.Commit()
}

// RemovePlaylistTrack removes every occurrence of a track and closes the gap.
func (s *Store) RemovePlaylistTrack(ctx context.Context, userID, playlistID, trackID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := assertPlaylistOwned(ctx, tx, userID, playlistID); err != nil {
		return err
	}

	res, err := tx.ExecContext(ctx,
		`DELETE FROM playlist_tracks WHERE playlist_id = ? AND track_id = ?`, playlistID, trackID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("track %d is not in playlist %d: %w", trackID, playlistID, ErrNotFound)
	}

	if err := compactPositions(ctx, tx, playlistID); err != nil {
		return err
	}
	if err := touchPlaylist(ctx, tx, playlistID); err != nil {
		return err
	}
	return tx.Commit()
}

// ReorderPlaylist replaces the playlist order wholesale.
//
// trackIDs must be a permutation of the current membership, duplicates
// included; anything else is ErrBadInput. That makes the operation safe against
// a client that reorders a stale copy: it fails rather than silently dropping
// a track added by another device.
func (s *Store) ReorderPlaylist(ctx context.Context, userID, playlistID int64, trackIDs []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := assertPlaylistOwned(ctx, tx, userID, playlistID); err != nil {
		return err
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT track_id FROM playlist_tracks WHERE playlist_id = ?`, playlistID)
	if err != nil {
		return err
	}
	current := map[int64]int{}
	n := 0
	for rows.Next() {
		var tid int64
		if err := rows.Scan(&tid); err != nil {
			_ = rows.Close()
			return err
		}
		current[tid]++
		n++
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	if len(trackIDs) != n {
		return fmt.Errorf("order lists %d tracks but the playlist has %d: %w",
			len(trackIDs), n, ErrBadInput)
	}
	want := map[int64]int{}
	for _, tid := range trackIDs {
		want[tid]++
	}
	for tid, c := range want {
		if current[tid] != c {
			return fmt.Errorf("track %d appears %d times in the order but %d times in the playlist: %w",
				tid, c, current[tid], ErrBadInput)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM playlist_tracks WHERE playlist_id = ?`, playlistID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO playlist_tracks (playlist_id, track_id, position) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for i, tid := range trackIDs {
		if _, err := stmt.ExecContext(ctx, playlistID, tid, i); err != nil {
			return err
		}
	}

	if err := touchPlaylist(ctx, tx, playlistID); err != nil {
		return err
	}
	return tx.Commit()
}

func assertPlaylistOwned(ctx context.Context, tx *sql.Tx, userID, playlistID int64) error {
	var owner int64
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM playlists WHERE id = ?`, playlistID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != userID) {
		return ErrNotFound
	}
	return err
}

// compactPositions renumbers a playlist's rows to 0..n-1, preserving order.
func compactPositions(ctx context.Context, tx *sql.Tx, playlistID int64) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM playlist_tracks WHERE playlist_id = ? ORDER BY position ASC, id ASC`, playlistID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for i, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE playlist_tracks SET position = ? WHERE id = ?`, i, id); err != nil {
			return err
		}
	}
	return nil
}

func touchPlaylist(ctx context.Context, tx *sql.Tx, playlistID int64) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE playlists SET updated_at = ? WHERE id = ?`, formatTime(time.Now()), playlistID)
	return err
}

func scanPlaylist(sc scanner) (model.Playlist, error) {
	var pl model.Playlist
	var created, updated string
	err := sc.Scan(&pl.ID, &pl.Name, &pl.OwnerID, &created, &updated,
		&pl.TrackCount, &pl.DurationS)
	if err != nil {
		return pl, err
	}
	pl.CreatedAt = mustParseTime(created)
	pl.UpdatedAt = mustParseTime(updated)
	return pl, nil
}
