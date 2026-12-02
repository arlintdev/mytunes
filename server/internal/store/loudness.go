package store

import (
	"context"
	"time"
)

// LoudnessJob is one file the analyser has not measured yet.
type LoudnessJob struct {
	TrackID int64  `json:"track_id"`
	Path    string `json:"path"`
	MTime   string `json:"mtime"`
}

// LoudnessResult is one finished measurement, as the analyser reports it.
type LoudnessResult struct {
	Path     string  `json:"path"`
	MTime    string  `json:"mtime"`
	LUFS     float64 `json:"lufs"`
	PeakDBTP float64 `json:"peak_dbtp"`
}

// PendingLoudness returns up to limit tracks with no current measurement.
//
// "No current measurement" covers two cases in one query: never analysed, and
// analysed before the file was rewritten. The mtime comparison is what makes
// the second case work — a transcode or a retag in place changes the file's
// loudness and must invalidate what was measured from the old bytes.
//
// Ordered newest-scanned first, so a library that has just gained a hundred
// tracks gets those measured before the analyser works back through files that
// have been sitting unmeasured for a week. The ones you just asked for are the
// ones you are about to play.
func (s *Store) PendingLoudness(ctx context.Context, limit int) ([]LoudnessJob, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.path, t.mtime
		  FROM tracks t
		  LEFT JOIN track_loudness l ON l.path = t.path
		 WHERE l.path IS NULL OR l.mtime <> t.mtime
		 ORDER BY t.scanned_at DESC, t.id DESC
		 LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []LoudnessJob{}
	for rows.Next() {
		var j LoudnessJob
		if err := rows.Scan(&j.TrackID, &j.Path, &j.MTime); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// SetLoudness stores measurements, replacing any earlier one for the same path.
//
// One transaction for the batch: the analyser reports in batches, and a partial
// write would leave files it had already read looking unanalysed, so it would
// read them again on the next pass.
func (s *Store) SetLoudness(ctx context.Context, results []LoudnessResult) (int, error) {
	if len(results) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO track_loudness (path, mtime, lufs, peak_dbtp, analysed_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (path) DO UPDATE SET
			mtime       = excluded.mtime,
			lufs        = excluded.lufs,
			peak_dbtp   = excluded.peak_dbtp,
			analysed_at = excluded.analysed_at`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()

	now := time.Now().UTC().Format(time.RFC3339)
	n := 0
	for _, r := range results {
		if r.Path == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, r.Path, r.MTime, r.LUFS, r.PeakDBTP, now); err != nil {
			return 0, err
		}
		n++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// LoudnessCoverage reports how much of the library has been measured, for
// /healthz and for anyone wondering whether the analyser is keeping up.
func (s *Store) LoudnessCoverage(ctx context.Context) (analysed, total int, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT COUNT(l.path), COUNT(*)
		  FROM tracks t
		  LEFT JOIN track_loudness l ON l.path = t.path AND l.mtime = t.mtime`).
		Scan(&analysed, &total)
	return analysed, total, err
}

// PruneLoudness removes measurements for files no longer in the library.
//
// Rows here are keyed by path and intentionally survive a track row being
// deleted and recreated, which means nothing else will ever clean them up.
// Called from the scanner after it prunes.
func (s *Store) PruneLoudness(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM track_loudness
		 WHERE path NOT IN (SELECT path FROM tracks)`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
