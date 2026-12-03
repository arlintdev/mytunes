package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/audio"
	"github.com/austinarlint/mytunes/server/internal/model"
)

// Contract limits from §5: default 50, max 200. MaxPageLimit is exported
// because the HTTP layer asks for a full page of an artist's albums.
const (
	libraryDefaultLimit = 50
	MaxPageLimit        = 200
)

// Page is a limit/offset window.
type Page struct {
	Limit  int
	Offset int
}

func (p Page) clamp() Page {
	p.Limit = clampLimit(p.Limit, libraryDefaultLimit, MaxPageLimit)
	if p.Offset < 0 {
		p.Offset = 0
	}
	return p
}

// --- artists ----------------------------------------------------------------

// artistSelect builds the artist query for a viewer. The counts are of what
// the viewer can see: a child shown "12 tracks" with three listed beneath
// would be told something the screen then contradicts.
func artistSelect(viewer int64) (string, []any) {
	albumCond, albumArgs := visibleAlbum("al", viewer)
	trackCond, trackArgs := visibleTrack("t", viewer)
	q := `
SELECT a.id, a.name, a.art_path,
       (SELECT COUNT(*) FROM albums al WHERE al.artist_id = a.id AND ` + albumCond + `) AS album_count,
       (SELECT COUNT(*) FROM tracks t
          JOIN albums al2 ON al2.id = t.album_id
         WHERE al2.artist_id = a.id AND ` + trackCond + `) AS track_count
  FROM artists a`
	return q, append(albumArgs, trackArgs...)
}

// unscoped is the viewer id for internal callers that act for nobody — the
// scanner and the reconciler. No user has id 0, so every visibility condition
// treats it as an adult and filters nothing.
const unscoped int64 = 0

// ListArtists returns a page of the artists a viewer can see, by name.
func (s *Store) ListArtists(ctx context.Context, viewer int64, p Page) ([]model.Artist, int, error) {
	p = p.clamp()
	cond, condArgs := visibleArtist("a", viewer)

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM artists a WHERE `+cond, condArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}

	sel, selArgs := artistSelect(viewer)
	args := append(append(selArgs, condArgs...), p.Limit, p.Offset)
	rows, err := s.db.QueryContext(ctx,
		sel+` WHERE `+cond+` ORDER BY a.name COLLATE NOCASE ASC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	out := []model.Artist{}
	for rows.Next() {
		a, _, err := scanArtist(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// GetArtist loads one artist the viewer can see. One they cannot is
// ErrNotFound, not a permission error, so a child cannot learn what exists by
// probing ids.
func (s *Store) GetArtist(ctx context.Context, viewer, id int64) (*model.Artist, string, error) {
	sel, selArgs := artistSelect(viewer)
	cond, condArgs := visibleArtist("a", viewer)
	args := append(append(selArgs, id), condArgs...)
	row := s.db.QueryRowContext(ctx, sel+` WHERE a.id = ? AND `+cond, args...)
	var a model.Artist
	var artPath string
	err := row.Scan(&a.ID, &a.Name, &artPath, &a.AlbumCount, &a.TrackCount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	return &a, artPath, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanArtist(sc scanner) (model.Artist, string, error) {
	var a model.Artist
	var artPath string
	err := sc.Scan(&a.ID, &a.Name, &artPath, &a.AlbumCount, &a.TrackCount)
	return a, artPath, err
}

// ArtistArtPath returns the on-disk artwork source for an artist, or "" if none.
func (s *Store) ArtistArtPath(ctx context.Context, id int64) (string, error) {
	var p string
	err := s.db.QueryRowContext(ctx, `SELECT art_path FROM artists WHERE id = ?`, id).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if p == "" {
		// Fall back to any album cover by this artist, which is almost always
		// a better placeholder than nothing.
		err = s.db.QueryRowContext(ctx,
			`SELECT art_path FROM albums
			  WHERE artist_id = ? AND art_path <> ''
			  ORDER BY added_at ASC LIMIT 1`, id).Scan(&p)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
	}
	return p, nil
}

// --- albums -----------------------------------------------------------------

// albumSelect builds the album query for a viewer, with counts and duration
// of the tracks that viewer can see.
func albumSelect(viewer int64) (string, []any) {
	c1, a1 := visibleTrack("t", viewer)
	c2, a2 := visibleTrack("t", viewer)
	q := `
SELECT al.id, al.artist_id, ar.name, al.title, al.year, al.art_path, al.added_at,
       (SELECT COUNT(*) FROM tracks t WHERE t.album_id = al.id AND ` + c1 + `) AS track_count,
       (SELECT COALESCE(SUM(t.duration_s), 0) FROM tracks t WHERE t.album_id = al.id AND ` + c2 + `) AS duration_s
  FROM albums al
  JOIN artists ar ON ar.id = al.artist_id`
	return q, append(a1, a2...)
}

// AlbumSort is a value of the `sort` query parameter on /library/albums.
type AlbumSort string

const (
	SortAdded  AlbumSort = "added"
	SortTitle  AlbumSort = "title"
	SortYear   AlbumSort = "year"
	SortArtist AlbumSort = "artist"
)

// ParseAlbumSort validates a sort parameter; empty means "added".
func ParseAlbumSort(s string) (AlbumSort, error) {
	switch AlbumSort(s) {
	case "", SortAdded:
		return SortAdded, nil
	case SortTitle:
		return SortTitle, nil
	case SortYear:
		return SortYear, nil
	case SortArtist:
		return SortArtist, nil
	}
	return "", fmt.Errorf("unknown sort %q (want added, title, year or artist)", s)
}

func (s AlbumSort) orderBy() string {
	switch s {
	case SortTitle:
		return `al.title COLLATE NOCASE ASC, al.id ASC`
	case SortYear:
		// Albums with no year sort last rather than first.
		return `al.year IS NULL ASC, al.year DESC, al.title COLLATE NOCASE ASC`
	case SortArtist:
		return `ar.name COLLATE NOCASE ASC, al.year IS NULL ASC, al.year ASC, al.title COLLATE NOCASE ASC`
	default:
		return `al.added_at DESC, al.id DESC`
	}
}

// ListAlbums returns a page of the albums a viewer can see, optionally
// filtered to one artist.
func (s *Store) ListAlbums(ctx context.Context, viewer int64, artistID *int64, sort AlbumSort, p Page) ([]model.Album, int, error) {
	p = p.clamp()

	cond, condArgs := visibleAlbum("al", viewer)
	where := ` WHERE ` + cond
	args := append([]any{}, condArgs...)
	if artistID != nil {
		where += ` AND al.artist_id = ?`
		args = append(args, *artistID)
	}

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM albums al`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	sel, selArgs := albumSelect(viewer)
	q := sel + where + ` ORDER BY ` + sort.orderBy() + ` LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, q, append(append(selArgs, args...), p.Limit, p.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	out := []model.Album{}
	for rows.Next() {
		al, _, err := scanAlbum(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, al)
	}
	return out, total, rows.Err()
}

// GetAlbum loads one album the viewer can see, and its on-disk artwork path.
func (s *Store) GetAlbum(ctx context.Context, viewer, id int64) (*model.Album, string, error) {
	sel, selArgs := albumSelect(viewer)
	cond, condArgs := visibleAlbum("al", viewer)
	row := s.db.QueryRowContext(ctx, sel+` WHERE al.id = ? AND `+cond,
		append(append(selArgs, id), condArgs...)...)
	al, artPath, err := scanAlbum(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	return &al, artPath, nil
}

// AlbumArtPath returns the artwork source for an album, or "" if none.
func (s *Store) AlbumArtPath(ctx context.Context, id int64) (string, error) {
	var p string
	err := s.db.QueryRowContext(ctx, `SELECT art_path FROM albums WHERE id = ?`, id).Scan(&p)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return p, err
}

func scanAlbum(sc scanner) (model.Album, string, error) {
	var al model.Album
	var year sql.NullInt64
	var artPath, added string
	err := sc.Scan(&al.ID, &al.ArtistID, &al.Artist, &al.Title, &year, &artPath, &added,
		&al.TrackCount, &al.DurationS)
	if err != nil {
		return al, "", err
	}
	al.Year = nullInt(year)
	al.AddedAt = mustParseTime(added)
	return al, artPath, nil
}

// FindAlbum looks an album up by artist and title, both case-insensitively.
// The reconciling scanner uses this to decide a request is satisfied.
func (s *Store) FindAlbum(ctx context.Context, artist, title string) (*model.Album, error) {
	// Unscoped: the reconciler and search annotation ask "does this exist",
	// for nobody in particular.
	sel, selArgs := albumSelect(unscoped)
	row := s.db.QueryRowContext(ctx,
		sel+` WHERE ar.name = ? COLLATE NOCASE AND al.title = ? COLLATE NOCASE`,
		append(selArgs, artist, title)...)
	al, _, err := scanAlbum(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &al, nil
}

// --- tracks -----------------------------------------------------------------

// trackSelect takes the viewing user id as its first bind parameter so the
// per-user `favorite` flag comes back in the same query.
//
// The loudness join is LEFT and matched on mtime as well as path: a file
// rewritten since it was measured reads as unmeasured, which is the same thing
// the analyser's pending query concludes, so the two never disagree.
const trackSelect = `
SELECT t.id, t.album_id, t.artist, al.title, t.title, t.disc, t.number,
       t.duration_s, t.format, t.bitrate, t.size, t.path,
       EXISTS (SELECT 1 FROM favorites f WHERE f.user_id = ? AND f.track_id = t.id) AS favorite,
       l.lufs, l.peak_dbtp,
       v.status, v.progress, v.path, v.width, v.height, v.duration_s, v.size, v.error
  FROM tracks t
  JOIN albums al ON al.id = t.album_id
  JOIN artists ar ON ar.id = al.artist_id
  LEFT JOIN track_loudness l ON l.path = t.path AND l.mtime = t.mtime
  LEFT JOIN track_videos v ON v.track_id = t.id`

// TrackFilter narrows /library/tracks.
type TrackFilter struct {
	AlbumID  *int64
	ArtistID *int64
	Query    string
}

// ListTracks returns a page of tracks for the given user's view.
func (s *Store) ListTracks(ctx context.Context, userID int64, f TrackFilter, p Page) ([]model.Track, int, error) {
	p = p.clamp()

	visCond, visArgs := visibleTrack("t", userID)
	conds := []string{visCond}
	args := append([]any{}, visArgs...)
	if f.AlbumID != nil {
		conds = append(conds, `t.album_id = ?`)
		args = append(args, *f.AlbumID)
	}
	if f.ArtistID != nil {
		conds = append(conds, `al.artist_id = ?`)
		args = append(args, *f.ArtistID)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + escapeLike(q) + "%"
		conds = append(conds,
			`(t.title LIKE ? ESCAPE '\' COLLATE NOCASE
			  OR al.title LIKE ? ESCAPE '\' COLLATE NOCASE
			  OR ar.name LIKE ? ESCAPE '\' COLLATE NOCASE
			  OR t.artist LIKE ? ESCAPE '\' COLLATE NOCASE)`)
		args = append(args, like, like, like, like)
	}
	where := ` WHERE ` + strings.Join(conds, " AND ")

	countQ := `SELECT COUNT(*) FROM tracks t
	             JOIN albums al ON al.id = t.album_id
	             JOIN artists ar ON ar.id = al.artist_id` + where
	var total int
	if err := s.db.QueryRowContext(ctx, countQ, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	q := trackSelect + where +
		` ORDER BY ar.name COLLATE NOCASE, al.title COLLATE NOCASE, t.disc, t.number, t.title COLLATE NOCASE
		  LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, q, append(append([]any{userID}, args...), p.Limit, p.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	tracks, err := s.scanTracks(rows)
	return tracks, total, err
}

// AlbumTracks returns an album's tracks in disc/number order.
func (s *Store) AlbumTracks(ctx context.Context, userID, albumID int64) ([]model.Track, error) {
	cond, condArgs := visibleTrack("t", userID)
	rows, err := s.db.QueryContext(ctx,
		trackSelect+` WHERE t.album_id = ? AND `+cond+`
		 ORDER BY t.disc ASC, t.number ASC, t.title COLLATE NOCASE ASC`,
		append([]any{userID, albumID}, condArgs...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return s.scanTracks(rows)
}

// GetTrack loads one track, including its on-disk path.
func (s *Store) GetTrack(ctx context.Context, userID, id int64) (*model.Track, error) {
	// Every single-track path — stream, favourite, history, handoff,
	// alternatives, replacement — loads through here first, so this one
	// condition is what makes an unshared track a 404 for a child on all of
	// them.
	cond, condArgs := visibleTrack("t", userID)
	row := s.db.QueryRowContext(ctx, trackSelect+` WHERE t.id = ? AND `+cond,
		append([]any{userID, id}, condArgs...)...)
	t, err := s.scanTrack(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) scanTracks(rows *sql.Rows) ([]model.Track, error) {
	out := []model.Track{}
	for rows.Next() {
		t, err := s.scanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) scanTrack(sc scanner) (model.Track, error) {
	var t model.Track
	var lufs, peak sql.NullFloat64
	var vStatus, vPath, vError sql.NullString
	var vProgress sql.NullFloat64
	var vWidth, vHeight, vDuration, vSize sql.NullInt64
	err := sc.Scan(&t.ID, &t.AlbumID, &t.Artist, &t.Album, &t.Title, &t.Disc, &t.Number,
		&t.DurationS, &t.Format, &t.Bitrate, &t.Size, &t.Path, &t.Favorite, &lufs, &peak,
		&vStatus, &vProgress, &vPath, &vWidth, &vHeight, &vDuration, &vSize, &vError)
	if err != nil {
		return t, err
	}
	if vStatus.Valid {
		v := &model.TrackVideo{
			Status:    model.VideoStatus(vStatus.String),
			Path:      vPath.String,
			Width:     int(vWidth.Int64),
			Height:    int(vHeight.Int64),
			DurationS: int(vDuration.Int64),
			Size:      vSize.Int64,
			Error:     vError.String,
		}
		if vProgress.Valid && v.Status == model.VideoDownloading {
			p := vProgress.Float64
			v.Progress = &p
		}
		t.Video = v
	}
	if lufs.Valid {
		measured := lufs.Float64
		gain := audio.Gain(measured, peak.Float64, s.loudnessTarget)
		t.LoudnessLUFS = &measured
		t.GainDB = &gain
	}
	return t, nil
}

// escapeLike neutralises LIKE wildcards in user input.
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

// --- favourites -------------------------------------------------------------

// SetFavorite adds or removes a track from a user's favourites.
func (s *Store) SetFavorite(ctx context.Context, userID, trackID int64, fav bool) error {
	if !fav {
		_, err := s.db.ExecContext(ctx,
			`DELETE FROM favorites WHERE user_id = ? AND track_id = ?`, userID, trackID)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO favorites (user_id, track_id, created_at) VALUES (?, ?, ?)
		 ON CONFLICT (user_id, track_id) DO NOTHING`,
		userID, trackID, formatTime(time.Now()))
	return err
}

// ListFavorites returns a user's favourite tracks, most recently added first.
func (s *Store) ListFavorites(ctx context.Context, userID int64, p Page) ([]model.Track, int, error) {
	p = p.clamp()

	// A favourite of something later unshared stays in the table — sharing it
	// again brings it back — but is not shown.
	cond, condArgs := visibleTrack("t", userID)

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM favorites fv JOIN tracks t ON t.id = fv.track_id
		  WHERE fv.user_id = ? AND `+cond,
		append([]any{userID}, condArgs...)...).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := s.db.QueryContext(ctx,
		trackSelect+`
		  JOIN favorites fv ON fv.track_id = t.id AND fv.user_id = ?
		 WHERE `+cond+`
		 ORDER BY fv.created_at DESC, t.id DESC
		 LIMIT ? OFFSET ?`,
		append(append([]any{userID, userID}, condArgs...), p.Limit, p.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	tracks, err := s.scanTracks(rows)
	return tracks, total, err
}

// --- history ----------------------------------------------------------------

// AddHistory records a play. Fire and forget (§6).
func (s *Store) AddHistory(ctx context.Context, userID, trackID int64, playedAt time.Time, msPlayed int64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO history (user_id, track_id, played_at, ms_played) VALUES (?, ?, ?, ?)`,
		userID, trackID, formatTime(playedAt), msPlayed)
	return err
}

// --- stats ------------------------------------------------------------------

// Stats returns library counts for GET /healthz.
func (s *Store) Stats(ctx context.Context) (model.LibraryStats, error) {
	var st model.LibraryStats
	err := s.db.QueryRowContext(ctx,
		`SELECT (SELECT COUNT(*) FROM artists), (SELECT COUNT(*) FROM albums), (SELECT COUNT(*) FROM tracks)`).
		Scan(&st.Artists, &st.Albums, &st.Tracks)
	if err != nil {
		return st, err
	}
	last, err := s.LastScan(ctx)
	if err != nil {
		return st, err
	}
	st.LastScan = last
	return st, nil
}
