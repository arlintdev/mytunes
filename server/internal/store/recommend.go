package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// Raw material for recommendations (docs/API.md §19).
//
// Every query here is bounded: it reads a fixed number of the newest rows of
// a table through an index, or looks rows up by id. None of them walks the
// whole library or a user's whole history, so the cost of the home screen
// does not grow with the size of the collection. The recommend package turns
// these rows into the home feed and mixes, in Go, and caches the result.
//
// Visibility is applied where rows become things a client is shown: the
// *ByIDs loaders below take a viewer and drop anything that viewer may not
// see, so a share revoked since the play was recorded is honoured.

// Play is one row of play history, with the track's album and artist resolved.
type Play struct {
	UserID   int64
	TrackID  int64
	AlbumID  int64
	ArtistID int64
	PlayedAt time.Time
}

const playSelect = `
SELECT h.user_id, h.track_id, t.album_id, al.artist_id, h.played_at
  FROM h
  JOIN tracks t ON t.id = h.track_id
  JOIN albums al ON al.id = t.album_id`

// RecentPlays returns a user's newest plays, newest first, at most limit.
func (s *Store) RecentPlays(ctx context.Context, userID int64, limit int) ([]Play, error) {
	q := `WITH h AS (SELECT user_id, track_id, played_at FROM history
	                 WHERE user_id = ? ORDER BY played_at DESC LIMIT ?)` +
		playSelect + ` ORDER BY h.played_at DESC`
	return s.queryPlays(ctx, q, userID, limit)
}

// RecentPlaysAll returns the newest plays across every account, at most limit.
// It feeds "fans also like", which is about how artists go together in this
// household rather than about one person.
func (s *Store) RecentPlaysAll(ctx context.Context, limit int) ([]Play, error) {
	q := `WITH h AS (SELECT user_id, track_id, played_at FROM history
	                 ORDER BY id DESC LIMIT ?)` +
		playSelect + ` ORDER BY h.user_id, h.played_at`
	return s.queryPlays(ctx, q, limit)
}

func (s *Store) queryPlays(ctx context.Context, q string, args ...any) ([]Play, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Play
	for rows.Next() {
		var p Play
		var at string
		if err := rows.Scan(&p.UserID, &p.TrackID, &p.AlbumID, &p.ArtistID, &at); err != nil {
			return nil, err
		}
		// A history row with an unreadable time is kept with a zero time
		// rather than failing the home screen: it still counts as a play.
		p.PlayedAt, _ = parseTime(at)
		out = append(out, p)
	}
	return out, rows.Err()
}

// LatestPlayID is the id of a user's most recent play, or 0. Cheap (one index
// probe), so it can key a cache: a new play changes it.
func (s *Store) LatestPlayID(ctx context.Context, userID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM history WHERE user_id = ? ORDER BY played_at DESC, id DESC LIMIT 1`,
		userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// LibraryMark is a cheap marker of the library's shape: the newest album id
// and the album count. A scan that adds or removes an album changes it.
func (s *Store) LibraryMark(ctx context.Context) (string, error) {
	var maxID, n int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0), COUNT(*) FROM albums`).Scan(&maxID, &n)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(maxID, 10) + ":" + strconv.FormatInt(n, 10), nil
}

// FavoriteRef is one favourite, with its album and artist.
type FavoriteRef struct {
	TrackID   int64
	AlbumID   int64
	ArtistID  int64
	CreatedAt time.Time
}

// RecentFavorites returns a user's newest favourites, at most limit.
func (s *Store) RecentFavorites(ctx context.Context, userID int64, limit int) ([]FavoriteRef, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT f.track_id, t.album_id, al.artist_id, f.created_at
		  FROM (SELECT track_id, created_at FROM favorites WHERE user_id = ?
		         ORDER BY created_at DESC LIMIT ?) f
		  JOIN tracks t ON t.id = f.track_id
		  JOIN albums al ON al.id = t.album_id
		 ORDER BY f.created_at DESC`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []FavoriteRef
	for rows.Next() {
		var f FavoriteRef
		var at string
		if err := rows.Scan(&f.TrackID, &f.AlbumID, &f.ArtistID, &at); err != nil {
			return nil, err
		}
		f.CreatedAt, _ = parseTime(at)
		out = append(out, f)
	}
	return out, rows.Err()
}

// FavoriteCount is how many favourites a user can currently see.
func (s *Store) FavoriteCount(ctx context.Context, userID int64) (int, error) {
	cond, args := visibleTrack("t", userID)
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM favorites f JOIN tracks t ON t.id = f.track_id
		  WHERE f.user_id = ? AND `+cond, append([]any{userID}, args...)...).Scan(&n)
	return n, err
}

// PlaylistArtists returns (playlist, artist) pairs from the newest playlist
// entries across every account, at most limit rows. Artists filed into the
// same playlist go together, which is the second signal "fans also like"
// reads.
func (s *Store) PlaylistArtists(ctx context.Context, limit int) ([][2]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT pt.playlist_id, al.artist_id
		  FROM (SELECT playlist_id, track_id FROM playlist_tracks ORDER BY id DESC LIMIT ?) pt
		  JOIN tracks t ON t.id = pt.track_id
		  JOIN albums al ON al.id = t.album_id`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][2]int64
	for rows.Next() {
		var p [2]int64
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RecentAlbumIDs returns the ids of the newest albums added to the library,
// newest first. Served by albums_added.
func (s *Store) RecentAlbumIDs(ctx context.Context, since time.Time, limit int) ([]int64, error) {
	return s.queryIDs(ctx,
		`SELECT id FROM albums WHERE added_at >= ? ORDER BY added_at DESC, id DESC LIMIT ?`,
		formatTime(since), limit)
}

// SampleAlbumIDs returns up to n distinct album ids spread across the id
// range, chosen by points (each in [0,1)). It costs n index probes however
// large the library is, which is the point: "ORDER BY random()" reads every
// row to pick a handful.
func (s *Store) SampleAlbumIDs(ctx context.Context, points []float64) ([]int64, error) {
	var lo, hi int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MIN(id), 0), COALESCE(MAX(id), 0) FROM albums`).Scan(&lo, &hi); err != nil {
		return nil, err
	}
	if hi == 0 {
		return nil, nil
	}
	stmt, err := s.db.PrepareContext(ctx, `SELECT id FROM albums WHERE id >= ? ORDER BY id LIMIT 1`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stmt.Close() }()
	seen := map[int64]bool{}
	var out []int64
	for _, p := range points {
		target := lo + int64(p*float64(hi-lo+1))
		var id int64
		err := stmt.QueryRowContext(ctx, target).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// TrackRef is a track id and the album it is on.
type TrackRef struct {
	ID      int64
	AlbumID int64
}

// ArtistTracks returns up to limit of an artist's tracks that the viewer can
// see, in album and track order.
func (s *Store) ArtistTracks(ctx context.Context, viewer, artistID int64, limit int) ([]TrackRef, error) {
	cond, args := visibleTrack("t", viewer)
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.album_id FROM albums al JOIN tracks t ON t.album_id = al.id
		 WHERE al.artist_id = ? AND `+cond+`
		 ORDER BY al.year IS NULL, al.year, al.id, t.disc, t.number LIMIT ?`,
		append(append([]any{artistID}, args...), limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []TrackRef
	for rows.Next() {
		var r TrackRef
		if err := rows.Scan(&r.ID, &r.AlbumID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AlbumTrackRefs returns the tracks the viewer can see on the given albums,
// grouped by album in the order given.
func (s *Store) AlbumTrackRefs(ctx context.Context, viewer int64, albumIDs []int64) ([]TrackRef, error) {
	if len(albumIDs) == 0 {
		return nil, nil
	}
	cond, args := visibleTrack("t", viewer)
	q := `SELECT t.id, t.album_id FROM tracks t WHERE t.album_id IN (` + placeholders(len(albumIDs)) + `) AND ` + cond +
		` ORDER BY t.disc, t.number`
	rows, err := s.db.QueryContext(ctx, q, append(int64Args(albumIDs), args...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	by := map[int64][]TrackRef{}
	for rows.Next() {
		var r TrackRef
		if err := rows.Scan(&r.ID, &r.AlbumID); err != nil {
			return nil, err
		}
		by[r.AlbumID] = append(by[r.AlbumID], r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []TrackRef
	for _, al := range albumIDs {
		out = append(out, by[al]...)
	}
	return out, nil
}

// FavoritesMark is a cheap marker of a user's favourites: a new or removed
// favourite changes it.
func (s *Store) FavoritesMark(ctx context.Context, userID int64) (string, error) {
	var n int64
	var newest string
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(created_at), '') FROM favorites WHERE user_id = ?`, userID).Scan(&n, &newest)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(n, 10) + ":" + newest, nil
}

// AlbumsByIDs loads the albums the viewer can see, in the order of ids.
// Unknown and invisible ids are skipped.
func (s *Store) AlbumsByIDs(ctx context.Context, viewer int64, ids []int64) ([]model.Album, error) {
	out := []model.Album{}
	if len(ids) == 0 {
		return out, nil
	}
	sel, selArgs := albumSelect(viewer)
	cond, condArgs := visibleAlbum("al", viewer)
	q := sel + ` WHERE al.id IN (` + placeholders(len(ids)) + `) AND ` + cond
	rows, err := s.db.QueryContext(ctx, q, append(append(selArgs, int64Args(ids)...), condArgs...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	by := map[int64]model.Album{}
	for rows.Next() {
		al, _, err := scanAlbum(rows)
		if err != nil {
			return nil, err
		}
		by[al.ID] = al
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if al, ok := by[id]; ok {
			out = append(out, al)
		}
	}
	return out, nil
}

// ArtistsByIDs loads the artists the viewer can see, in the order of ids.
func (s *Store) ArtistsByIDs(ctx context.Context, viewer int64, ids []int64) ([]model.Artist, error) {
	out := []model.Artist{}
	if len(ids) == 0 {
		return out, nil
	}
	sel, selArgs := artistSelect(viewer)
	cond, condArgs := visibleArtist("a", viewer)
	q := sel + ` WHERE a.id IN (` + placeholders(len(ids)) + `) AND ` + cond
	rows, err := s.db.QueryContext(ctx, q, append(append(selArgs, int64Args(ids)...), condArgs...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	by := map[int64]model.Artist{}
	for rows.Next() {
		a, _, err := scanArtist(rows)
		if err != nil {
			return nil, err
		}
		by[a.ID] = a
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if a, ok := by[id]; ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// TracksByIDs loads the tracks the viewer can see, in the order of ids.
func (s *Store) TracksByIDs(ctx context.Context, viewer int64, ids []int64) ([]model.Track, error) {
	out := []model.Track{}
	if len(ids) == 0 {
		return out, nil
	}
	cond, condArgs := visibleTrack("t", viewer)
	q := trackSelect + ` WHERE t.id IN (` + placeholders(len(ids)) + `) AND ` + cond
	rows, err := s.db.QueryContext(ctx, q, append(append([]any{viewer}, int64Args(ids)...), condArgs...)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	tracks, err := s.scanTracks(rows)
	if err != nil {
		return nil, err
	}
	by := make(map[int64]model.Track, len(tracks))
	for _, t := range tracks {
		by[t.ID] = t
	}
	for _, id := range ids {
		if t, ok := by[id]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// TrackArtistID returns the album artist of a track the viewer can see.
func (s *Store) TrackArtistID(ctx context.Context, viewer, trackID int64) (int64, error) {
	cond, args := visibleTrack("t", viewer)
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT al.artist_id FROM tracks t JOIN albums al ON al.id = t.album_id
		  WHERE t.id = ? AND `+cond, append([]any{trackID}, args...)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// HasSong reports whether the library already has a song by this artist with
// this title, compared case-insensitively. A suggestion for a song that is
// already on one of the user's albums is not a suggestion.
func (s *Store) HasSong(ctx context.Context, artist, title string) (bool, error) {
	artist, title = strings.TrimSpace(artist), strings.TrimSpace(title)
	if artist == "" || title == "" {
		return false, nil
	}
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM tracks t
		  JOIN albums al ON al.id = t.album_id
		  JOIN artists ar ON ar.id = al.artist_id
		 WHERE t.title = ? COLLATE NOCASE
		   AND (ar.name = ? COLLATE NOCASE OR t.artist = ? COLLATE NOCASE)`,
		title, artist, artist).Scan(&n)
	return n > 0, err
}

// FindSong finds a library song by artist and title, compared
// case-insensitively, and returns its track and album ids, for a catalog page
// that wants to play what the library already has.
func (s *Store) FindSong(ctx context.Context, artist, title string) (trackID, albumID int64, err error) {
	artist, title = strings.TrimSpace(artist), strings.TrimSpace(title)
	if artist == "" || title == "" {
		return 0, 0, ErrNotFound
	}
	err = s.db.QueryRowContext(ctx, `
		SELECT t.id, t.album_id FROM tracks t
		  JOIN albums al ON al.id = t.album_id
		  JOIN artists ar ON ar.id = al.artist_id
		 WHERE t.title = ? COLLATE NOCASE
		   AND (ar.name = ? COLLATE NOCASE OR t.artist = ? COLLATE NOCASE)
		 LIMIT 1`, title, artist, artist).Scan(&trackID, &albumID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrNotFound
	}
	return trackID, albumID, err
}

// FindArtistID resolves an artist by name, case-insensitively.
func (s *Store) FindArtistID(ctx context.Context, name string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM artists WHERE name = ? COLLATE NOCASE`,
		strings.TrimSpace(name)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

func (s *Store) queryIDs(ctx context.Context, q string, args ...any) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

func int64Args(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}
