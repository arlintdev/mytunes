package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// Music videos (docs/API.md §18). The rows here say which song a video
// belongs to and how far finding it has got; internal/video does the finding.

// VideoWork is a video still being found or fetched, with what the finder
// needs to know about its song.
type VideoWork struct {
	TrackID   int64
	Status    model.VideoStatus
	SourceID  string
	JobID     string
	Attempts  int
	Title     string
	Artist    string
	Album     string
	DurationS int
}

// VideoUpdate is the new state of a video. Every field is written, so a
// caller states the whole of it rather than patching.
type VideoUpdate struct {
	Status    model.VideoStatus
	SourceID  string
	JobID     string
	Path      string
	Width     int
	Height    int
	DurationS int
	Size      int64
	Progress  *float64
	Error     string
	Attempts  int
}

// RequestVideo asks for a track's music video. A track whose video is
// already available or under way is left alone and reported as not started;
// one never asked for, or whose last search came to nothing, starts afresh.
func (s *Store) RequestVideo(ctx context.Context, trackID, userID int64) (started bool, err error) {
	now := formatTime(time.Now())
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO track_videos (track_id, status, requested_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (track_id) DO UPDATE SET
			status = excluded.status, source_id = '', job_id = '', path = '',
			width = 0, height = 0, duration_s = 0, size = 0, progress = NULL,
			error = '', attempts = 0, requested_by = excluded.requested_by,
			updated_at = excluded.updated_at
		WHERE track_videos.status IN (?, ?)`,
		trackID, model.VideoSearching, userID, now, now,
		model.VideoNotFound, model.VideoFailed)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// PendingVideos lists the videos still being found or fetched, oldest first.
func (s *Store) PendingVideos(ctx context.Context) ([]VideoWork, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT v.track_id, v.status, v.source_id, v.job_id, v.attempts,
		       t.title, t.artist, al.title, t.duration_s
		  FROM track_videos v
		  JOIN tracks t ON t.id = v.track_id
		  JOIN albums al ON al.id = t.album_id
		 WHERE v.status IN (?, ?)
		 ORDER BY v.created_at, v.track_id`,
		model.VideoSearching, model.VideoDownloading)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []VideoWork
	for rows.Next() {
		var w VideoWork
		if err := rows.Scan(&w.TrackID, &w.Status, &w.SourceID, &w.JobID, &w.Attempts,
			&w.Title, &w.Artist, &w.Album, &w.DurationS); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// UpdateVideo records a video's new state. A row deleted meanwhile — the
// track went, or someone removed the video — stays deleted.
func (s *Store) UpdateVideo(ctx context.Context, trackID int64, u VideoUpdate) error {
	var progress sql.NullFloat64
	if u.Progress != nil {
		progress = sql.NullFloat64{Float64: *u.Progress, Valid: true}
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE track_videos SET status = ?, source_id = ?, job_id = ?, path = ?,
		       width = ?, height = ?, duration_s = ?, size = ?, progress = ?,
		       error = ?, attempts = ?, updated_at = ?
		 WHERE track_id = ?`,
		u.Status, u.SourceID, u.JobID, u.Path, u.Width, u.Height, u.DurationS, u.Size,
		progress, u.Error, u.Attempts, formatTime(time.Now()), trackID)
	return err
}

// VideoPathUsed reports whether any track other than exceptTrackIDs has its
// video at path: one video filed once can belong to a song that is in the
// library twice, and must not be deleted from under the other copy.
func (s *Store) VideoPathUsed(ctx context.Context, path string, exceptTrackIDs []int64) (bool, error) {
	q := `SELECT EXISTS (SELECT 1 FROM track_videos WHERE path = ?`
	args := []any{path}
	if len(exceptTrackIDs) > 0 {
		in, inArgs := inClause(exceptTrackIDs)
		q += ` AND track_id NOT IN ` + in
		args = append(args, inArgs...)
	}
	q += `)`
	var used bool
	err := s.db.QueryRowContext(ctx, q, args...).Scan(&used)
	return used, err
}

// VideoPaths returns the video files of these tracks that no other track
// uses, which is what deleting the tracks should take with them.
func (s *Store) VideoPaths(ctx context.Context, trackIDs []int64) ([]string, error) {
	if len(trackIDs) == 0 {
		return nil, nil
	}
	in, args := inClause(trackIDs)
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT path FROM track_videos WHERE path <> '' AND track_id IN `+in, args...)
	if err != nil {
		return nil, err
	}
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			_ = rows.Close()
			return nil, err
		}
		paths = append(paths, p)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []string
	for _, p := range paths {
		used, err := s.VideoPathUsed(ctx, p, trackIDs)
		if err != nil {
			return nil, err
		}
		if !used {
			out = append(out, p)
		}
	}
	return out, nil
}

// TrackVideo returns a track's video row, or ErrNotFound when it has none.
func (s *Store) TrackVideo(ctx context.Context, trackID int64) (*model.TrackVideo, error) {
	var v model.TrackVideo
	var progress sql.NullFloat64
	err := s.db.QueryRowContext(ctx, `
		SELECT status, source_id, job_id, path, width, height, duration_s, size, progress, error
		  FROM track_videos WHERE track_id = ?`, trackID).
		Scan(&v.Status, &v.SourceID, &v.JobID, &v.Path, &v.Width, &v.Height, &v.DurationS,
			&v.Size, &progress, &v.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if progress.Valid {
		p := progress.Float64
		v.Progress = &p
	}
	return &v, nil
}

// DeleteVideo forgets a track's video.
func (s *Store) DeleteVideo(ctx context.Context, trackID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM track_videos WHERE track_id = ?`, trackID)
	return err
}
