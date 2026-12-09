package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Signal kinds (track_signals.kind).
const (
	// SignalSkip is a song the listener moved on from before hearing half
	// of it.
	SignalSkip = "skip"
	// SignalPick is a song the listener chose to play, rather than one that
	// came up next.
	SignalPick = "pick"
)

// Signal is one skip or pick.
type Signal struct {
	TrackID int64
	Kind    string
	At      time.Time
}

// AddSignal records a skip or a pick.
func (s *Store) AddSignal(ctx context.Context, userID, trackID int64, kind string, at time.Time, msPlayed int64) error {
	if kind != SignalSkip && kind != SignalPick {
		return fmt.Errorf("store: unknown signal kind %q", kind)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO track_signals (user_id, track_id, kind, at, ms_played) VALUES (?, ?, ?, ?, ?)`,
		userID, trackID, kind, formatTime(at), msPlayed)
	return err
}

// RecentSignals returns a user's skips and picks since a time, newest first,
// at most limit.
func (s *Store) RecentSignals(ctx context.Context, userID int64, since time.Time, limit int) ([]Signal, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT track_id, kind, at FROM track_signals
		  WHERE user_id = ? AND at >= ? ORDER BY at DESC, id DESC LIMIT ?`,
		userID, formatTime(since), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Signal
	for rows.Next() {
		var sg Signal
		var at string
		if err := rows.Scan(&sg.TrackID, &sg.Kind, &at); err != nil {
			return nil, err
		}
		if sg.At, err = parseTime(at); err != nil {
			return nil, err
		}
		out = append(out, sg)
	}
	return out, rows.Err()
}

// LatestSignalID is the id of a user's newest skip or pick, or 0, to key a
// cache the way LatestPlayID does.
func (s *Store) LatestSignalID(ctx context.Context, userID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM track_signals WHERE user_id = ? ORDER BY id DESC LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}
