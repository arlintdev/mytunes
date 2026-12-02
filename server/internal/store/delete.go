package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// Deleting from the library.
//
// Two halves, deliberately separate. This file is only the database half: work
// out what a delete involves (Plan*) and then apply the row changes (Purge).
// The file half — moving audio into the trash — lives in internal/library,
// which calls these around it. The order matters and is the library package's
// business: the files move first, so a failure leaves rows pointing at files
// that have gone, which the next scan cleans up on its own. Rows first would
// leave audio in the music tree with nothing referring to it, and the next scan
// would index it straight back in.

// DeletionPlan is everything a delete needs to know before it touches
// anything: which rows go, which files go, and what to call it on screen.
type DeletionPlan struct {
	// Kind is "track" or "album": what was asked for.
	Kind string

	// Subject is the human-readable thing being deleted — a track title, or an
	// album title. It is what the log line and the manifest say.
	Subject string

	Artist string
	Album  string
	Titles []string

	TrackIDs []int64
	AlbumID  int64
	ArtistID int64

	// AudioPaths are the track files to move out of the library.
	AudioPaths []string

	// ArtPath is the album's artwork file, set only when the album will be
	// left with no tracks and is therefore going too. It is empty when the art
	// is embedded in a track file (that file is already in AudioPaths) or when
	// the album survives.
	ArtPath string

	// AlbumEmptied is true when removing these tracks leaves the album with
	// none, so the album row goes and its cover comes with it.
	AlbumEmptied bool
}

// DeletionResult counts what the cascade actually removed.
//
// Every field is a thing that would otherwise be left dangling. The library is
// keyed on artist → album → track, and playlists, favourites and requests all
// point into it; removing a track row without the rest leaves phantom albums
// that can never be cleared and playlists with holes in them.
type DeletionResult struct {
	Tracks          int64   `json:"tracks"`
	Albums          int64   `json:"albums"`
	Artists         int64   `json:"artists"`
	PlaylistEntries int64   `json:"playlist_entries"`
	Favorites       int64   `json:"favorites"`
	HistoryEntries  int64   `json:"history_entries"`
	Requests        []int64 `json:"requests_resolved"`
}

// PlanTrackDeletion reads what deleting one track involves.
//
// It is a read, not a transaction held open across the file move: holding a
// write transaction while copying megabytes between filesystems would block
// every other writer, the scanner included, for the duration. Purge is written
// to tolerate the library having moved on in between — see its comment.
func (s *Store) PlanTrackDeletion(ctx context.Context, id int64) (*DeletionPlan, error) {
	var (
		p         DeletionPlan
		trackID   int64
		title     string
		path      string
		albumArt  string
		remaining int
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT t.id, t.title, t.path, t.album_id, al.title, al.art_path, ar.id, ar.name,
		        (SELECT COUNT(*) FROM tracks o WHERE o.album_id = t.album_id AND o.id <> t.id)
		   FROM tracks t
		   JOIN albums  al ON al.id = t.album_id
		   JOIN artists ar ON ar.id = al.artist_id
		  WHERE t.id = ?`, id).
		Scan(&trackID, &title, &path, &p.AlbumID, &p.Album, &albumArt,
			&p.ArtistID, &p.Artist, &remaining)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	p.Kind = "track"
	p.Subject = title
	p.Titles = []string{title}
	p.TrackIDs = []int64{trackID}
	p.AudioPaths = []string{path}
	p.AlbumEmptied = remaining == 0
	p.ArtPath = coverToRemove(albumArt, p.AudioPaths, p.AlbumEmptied)
	return &p, nil
}

// PlanAlbumDeletion reads what deleting a whole album involves.
func (s *Store) PlanAlbumDeletion(ctx context.Context, id int64) (*DeletionPlan, error) {
	var p DeletionPlan
	var albumArt string
	err := s.db.QueryRowContext(ctx,
		`SELECT al.id, al.title, al.art_path, ar.id, ar.name
		   FROM albums al
		   JOIN artists ar ON ar.id = al.artist_id
		  WHERE al.id = ?`, id).
		Scan(&p.AlbumID, &p.Album, &albumArt, &p.ArtistID, &p.Artist)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT id, title, path FROM tracks WHERE album_id = ?
		  ORDER BY disc ASC, number ASC, title COLLATE NOCASE ASC`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var trackID int64
		var title, path string
		if err := rows.Scan(&trackID, &title, &path); err != nil {
			return nil, err
		}
		p.TrackIDs = append(p.TrackIDs, trackID)
		p.Titles = append(p.Titles, title)
		p.AudioPaths = append(p.AudioPaths, path)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	p.Kind = "album"
	p.Subject = p.Album
	// An album is always emptied by deleting it, including one that is already
	// empty — a row the scanner has not pruned yet is still a row the user can
	// see and is entitled to remove.
	p.AlbumEmptied = true
	p.ArtPath = coverToRemove(albumArt, p.AudioPaths, true)
	return &p, nil
}

// coverToRemove decides whether an album's artwork is a file of its own that
// should follow the audio into the trash.
//
// art_path is either a sidecar image (cover.jpg beside the tracks) or one of
// the audio files, when the art is embedded in it. The second case needs no
// separate move: that file is already going. And nothing is removed while the
// album still has tracks, because they would be left without a cover.
func coverToRemove(artPath string, audioPaths []string, emptied bool) string {
	if artPath == "" || !emptied {
		return ""
	}
	for _, p := range audioPaths {
		if p == artPath {
			return ""
		}
	}
	return artPath
}

// Purge removes the planned rows and everything that pointed at them, in one
// transaction.
//
// The cascade, in the order it has to happen:
//
//  1. Requests whose album_id is one of the albums about to go are read first.
//     The foreign key is ON DELETE SET NULL, so after the album row goes there
//     is nothing left to find them by — and a request left at `available`
//     pointing at nothing is exactly the phantom this exists to prevent.
//  2. The track rows go. playlist_tracks, favorites and history are ON DELETE
//     CASCADE, so those follow automatically; they are counted first so the
//     result can say what went.
//  3. Playlists that lost a track are renumbered. The schema stores an
//     explicit position, and a cascade leaves a hole in the sequence.
//  4. Albums with no tracks left go, then artists with no albums left. Scoped
//     to the albums and artists this delete touched, not a global prune: a
//     delete should remove what the user asked for and nothing else, and the
//     scan's PruneEmpty is still there for the general case.
//  5. The requests read in step 1 are resolved to `cancelled`.
//
// It tolerates the library having moved on since the plan was read — a
// concurrent scan may already have removed a track row whose file this delete
// has just moved away. Rows that are already gone are not an error; the
// cascade is expressed as "remove whatever is still there", so a delete that
// races a scan converges on the same state either way.
func (s *Store) Purge(ctx context.Context, p *DeletionPlan) (DeletionResult, error) {
	var res DeletionResult
	if p == nil || len(p.TrackIDs) == 0 && p.AlbumID == 0 {
		return res, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()

	// The albums this delete may empty: the planned album, plus the album of
	// every planned track in case a track moved between albums since the plan
	// was read.
	albumIDs := map[int64]bool{}
	if p.AlbumID != 0 {
		albumIDs[p.AlbumID] = true
	}
	trackIn, trackArgs := inClause(p.TrackIDs)
	if len(p.TrackIDs) > 0 {
		rows, err := tx.QueryContext(ctx,
			`SELECT DISTINCT album_id FROM tracks WHERE id IN `+trackIn, trackArgs...)
		if err != nil {
			return res, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return res, err
			}
			albumIDs[id] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return res, err
		}
		_ = rows.Close()
	}

	// Step 1: the requests that point at an album that is about to disappear.
	// Read before anything is deleted, while album_id is still set.
	albumIn, albumArgs := inClause(keys(albumIDs))
	if len(albumIDs) > 0 {
		rows, err := tx.QueryContext(ctx,
			`SELECT id FROM requests WHERE album_id IN `+albumIn+` ORDER BY id ASC`, albumArgs...)
		if err != nil {
			return res, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return res, err
			}
			res.Requests = append(res.Requests, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return res, err
		}
		_ = rows.Close()
	}

	// Which playlists will need renumbering, and what the cascade is about to
	// take with it. Counted before the delete, because afterwards the rows are
	// gone and there is nothing left to count.
	var playlistIDs []int64
	if len(p.TrackIDs) > 0 {
		rows, err := tx.QueryContext(ctx,
			`SELECT DISTINCT playlist_id FROM playlist_tracks WHERE track_id IN `+trackIn, trackArgs...)
		if err != nil {
			return res, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return res, err
			}
			playlistIDs = append(playlistIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return res, err
		}
		_ = rows.Close()

		for _, q := range []struct {
			table string
			into  *int64
		}{
			{"playlist_tracks", &res.PlaylistEntries},
			{"favorites", &res.Favorites},
			{"history", &res.HistoryEntries},
		} {
			// The table names are compile-time constants, never input.
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM `+q.table+` WHERE track_id IN `+trackIn,
				trackArgs...).Scan(q.into); err != nil {
				return res, err
			}
		}
	}

	// Step 2: the tracks. ON DELETE CASCADE takes the playlist entries,
	// favourites and history rows with them.
	if len(p.TrackIDs) > 0 {
		r, err := tx.ExecContext(ctx, `DELETE FROM tracks WHERE id IN `+trackIn, trackArgs...)
		if err != nil {
			return res, err
		}
		res.Tracks, _ = r.RowsAffected()
	}
	// An album delete removes every track the album has *now*, not only the
	// ones the plan saw: a scan that added a track to it in between must not
	// leave the album half-deleted.
	if p.Kind == "album" && p.AlbumID != 0 {
		r, err := tx.ExecContext(ctx, `DELETE FROM tracks WHERE album_id = ?`, p.AlbumID)
		if err != nil {
			return res, err
		}
		n, _ := r.RowsAffected()
		res.Tracks += n
	}

	// Step 3: close the gaps the cascade left in each playlist's ordering.
	for _, id := range playlistIDs {
		if err := compactPositions(ctx, tx, id); err != nil {
			return res, err
		}
	}

	// Step 4: the album, then the artist, but only when nothing is left in
	// them. "No tracks left" is re-checked here rather than taken from the
	// plan, so an album a concurrent scan has just added a track to survives.
	if len(albumIDs) > 0 {
		r, err := tx.ExecContext(ctx,
			`DELETE FROM albums
			  WHERE id IN `+albumIn+`
			    AND NOT EXISTS (SELECT 1 FROM tracks t WHERE t.album_id = albums.id)`,
			albumArgs...)
		if err != nil {
			return res, err
		}
		res.Albums, _ = r.RowsAffected()
	}
	if p.ArtistID != 0 {
		r, err := tx.ExecContext(ctx,
			`DELETE FROM artists
			  WHERE id = ?
			    AND NOT EXISTS (SELECT 1 FROM albums al WHERE al.artist_id = artists.id)`,
			p.ArtistID)
		if err != nil {
			return res, err
		}
		res.Artists, _ = r.RowsAffected()
	}

	// Step 5: the requests from step 1.
	//
	// `cancelled`, not `failed`: nothing failed, a user withdrew the result.
	// It is also the state that lets the same thing be requested again — the
	// partial unique index on open requests excludes cancelled ones — which is
	// what a user who deleted something by accident and wants it back will do.
	if len(res.Requests) > 0 {
		reqIn, reqArgs := inClause(res.Requests)
		args := append([]any{
			string(model.StateCancelled),
			"the album was deleted from the library",
			formatTime(time.Now()),
		}, reqArgs...)
		if _, err := tx.ExecContext(ctx,
			`UPDATE requests
			    SET status = ?, progress = NULL, error = NULL, status_detail = ?,
			        album_id = NULL, updated_at = ?
			  WHERE id IN `+reqIn, args...); err != nil {
			return res, err
		}
	}

	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// inClause builds a parenthesised placeholder list for an IN predicate.
//
// `IN ()` is a syntax error in SQLite, so an empty set becomes a predicate
// that is simply false — which is the correct meaning and saves every caller
// an emptiness check around the query.
func inClause(ids []int64) (string, []any) {
	if len(ids) == 0 {
		return "(SELECT NULL WHERE 0)", nil
	}
	marks := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args[i] = id
	}
	return "(" + strings.Join(marks, ",") + ")", args
}

func keys(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// String renders a result for a log line.
func (r DeletionResult) String() string {
	return fmt.Sprintf(
		"%d track(s), %d album(s), %d artist(s), %d playlist entr(ies), %d favourite(s), %d request(s)",
		r.Tracks, r.Albums, r.Artists, r.PlaylistEntries, r.Favorites, len(r.Requests))
}
