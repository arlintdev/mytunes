package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// TrackFile is what the scanner knows about one audio file on disk.
type TrackFile struct {
	Path      string
	Artist    string // track artist
	AlbumArt  string // album artist, used to group albums
	Album     string
	Title     string
	Disc      int
	Number    int
	Year      *int
	DurationS int
	Format    string
	Bitrate   int
	Size      int64
	ModTime   time.Time
	// ArtPath is the artwork source for the album: either an image file beside
	// the audio, or the audio file itself when the art is embedded.
	ArtPath string
}

// ScanIndexEntry is an already-known track, used to skip unchanged files.
type ScanIndexEntry struct {
	ID    int64
	MTime string
	Size  int64
}

// ScanIndex loads every known track path with the mtime and size recorded at
// the last scan, so an unchanged file need not be re-parsed.
func (s *Store) ScanIndex(ctx context.Context) (map[string]ScanIndexEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, path, mtime, size FROM tracks`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]ScanIndexEntry)
	for rows.Next() {
		var e ScanIndexEntry
		var path string
		if err := rows.Scan(&e.ID, &path, &e.MTime, &e.Size); err != nil {
			return nil, err
		}
		out[path] = e
	}
	return out, rows.Err()
}

// UpsertTrack inserts or updates one track and the artist/album rows it needs,
// all in a single transaction. It returns the album id the track landed in.
func (s *Store) UpsertTrack(ctx context.Context, tf TrackFile) (albumID int64, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	now := formatTime(time.Now())

	albumArtist := tf.AlbumArt
	if albumArtist == "" {
		albumArtist = tf.Artist
	}
	if albumArtist == "" {
		albumArtist = "Unknown Artist"
	}
	album := tf.Album
	if album == "" {
		album = "Unknown Album"
	}

	artistID, err := upsertArtist(ctx, tx, albumArtist, now)
	if err != nil {
		return 0, err
	}
	albumID, err = upsertAlbum(ctx, tx, artistID, album, tf.Year, tf.ArtPath, now)
	if err != nil {
		return 0, err
	}

	title := tf.Title
	if title == "" {
		title = baseName(tf.Path)
	}
	disc := tf.Disc
	if disc <= 0 {
		disc = 1
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO tracks (album_id, title, artist, disc, number, duration_s, format,
		                     bitrate, size, path, mtime, scanned_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (path) DO UPDATE SET
		     album_id   = excluded.album_id,
		     title      = excluded.title,
		     artist     = excluded.artist,
		     disc       = excluded.disc,
		     number     = excluded.number,
		     duration_s = excluded.duration_s,
		     format     = excluded.format,
		     bitrate    = excluded.bitrate,
		     size       = excluded.size,
		     mtime      = excluded.mtime,
		     scanned_at = excluded.scanned_at`,
		albumID, title, tf.Artist, disc, tf.Number, tf.DurationS, tf.Format,
		tf.Bitrate, tf.Size, tf.Path, formatTime(tf.ModTime), now)
	if err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return albumID, nil
}

func upsertArtist(ctx context.Context, tx *sql.Tx, name, now string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM artists WHERE name = ? COLLATE NOCASE`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO artists (name, created_at) VALUES (?, ?)`, name, now)
	if err != nil {
		// A concurrent scan may have inserted it; re-read.
		if isUniqueViolation(err) {
			if err2 := tx.QueryRowContext(ctx,
				`SELECT id FROM artists WHERE name = ? COLLATE NOCASE`, name).Scan(&id); err2 == nil {
				return id, nil
			}
		}
		return 0, err
	}
	return res.LastInsertId()
}

func upsertAlbum(ctx context.Context, tx *sql.Tx, artistID int64, title string, year *int, artPath, now string) (int64, error) {
	var id int64
	var existingArt string
	var existingYear sql.NullInt64
	err := tx.QueryRowContext(ctx,
		`SELECT id, art_path, year FROM albums WHERE artist_id = ? AND title = ? COLLATE NOCASE`,
		artistID, title).Scan(&id, &existingArt, &existingYear)
	switch {
	case err == nil:
		// Fill in anything we learned since the album row was created, but
		// never clobber a known value with an empty one.
		if (existingArt == "" && artPath != "") || (!existingYear.Valid && year != nil) {
			newArt := existingArt
			if newArt == "" {
				newArt = artPath
			}
			newYear := existingYear
			if !newYear.Valid && year != nil {
				newYear = sql.NullInt64{Int64: int64(*year), Valid: true}
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE albums SET art_path = ?, year = ? WHERE id = ?`, newArt, newYear, id); err != nil {
				return 0, err
			}
		}
		return id, nil
	case !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}

	res, err := tx.ExecContext(ctx,
		`INSERT INTO albums (artist_id, title, year, art_path, added_at) VALUES (?, ?, ?, ?, ?)`,
		artistID, title, intPtrToNull(year), artPath, now)
	if err != nil {
		if isUniqueViolation(err) {
			if err2 := tx.QueryRowContext(ctx,
				`SELECT id FROM albums WHERE artist_id = ? AND title = ? COLLATE NOCASE`,
				artistID, title).Scan(&id); err2 == nil {
				return id, nil
			}
		}
		return 0, err
	}
	return res.LastInsertId()
}

// SetAlbumArtPath records an artwork source for an album.
func (s *Store) SetAlbumArtPath(ctx context.Context, albumID int64, path string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE albums SET art_path = ? WHERE id = ?`, path, albumID)
	return err
}

// SetArtistArtPath records an artwork source for an artist.
func (s *Store) SetArtistArtPath(ctx context.Context, artistID int64, path string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE artists SET art_path = ? WHERE id = ?`, path, artistID)
	return err
}

// DeleteTracks removes tracks by id (files that vanished from disk).
func (s *Store) DeleteTracks(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var n int64
	stmt, err := tx.PrepareContext(ctx, `DELETE FROM tracks WHERE id = ?`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	for _, id := range ids {
		res, err := stmt.ExecContext(ctx, id)
		if err != nil {
			return 0, err
		}
		c, _ := res.RowsAffected()
		n += c
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// PruneEmpty deletes albums with no tracks and artists with no albums. It runs
// after a scan so a removed folder does not leave ghosts in the browse lists.
func (s *Store) PruneEmpty(ctx context.Context) (albums, artists int64, err error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM albums WHERE id NOT IN (SELECT DISTINCT album_id FROM tracks)`)
	if err != nil {
		return 0, 0, err
	}
	albums, _ = res.RowsAffected()

	res, err = s.db.ExecContext(ctx,
		`DELETE FROM artists WHERE id NOT IN (SELECT DISTINCT artist_id FROM albums)`)
	if err != nil {
		return albums, 0, err
	}
	artists, _ = res.RowsAffected()
	return albums, artists, nil
}

func baseName(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}
