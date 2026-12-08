package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// SyncState is a fingerprint of what one account can see, per area, so a
// client can tell cheaply whether anything changed since it last looked
// (docs/API.md §17).
//
// Fingerprints are computed from the data, not kept as counters. A counter
// has to be bumped by every write that matters, and the write added next year
// is the one that forgets — leaving a list that silently stops updating,
// which is exactly the bug this exists to fix. Derived from the rows, there
// is nothing to forget: an agent's playlist edit, a scan, a share, a request
// finishing on the poller, all change the fingerprint because they change the
// data.
type SyncState struct {
	Library   string `json:"library"`
	Playlists string `json:"playlists"`
	Favorites string `json:"favorites"`
	Requests  string `json:"requests"`
	// Wanted is Requests under the name the apps now use; always equal.
	Wanted string `json:"wanted"`
}

// SyncState fingerprints each area as the viewer sees it — a child's library
// fingerprint is of their shared music, so sharing something with them is a
// change they are told about.
func (s *Store) SyncState(ctx context.Context, viewer int64) (SyncState, error) {
	var out SyncState

	// Count, highest id, sum of ids and newest scan between them catch an
	// addition, a removal, a remove-one-add-one that keeps the count, and a
	// file rewritten in place. The music videos' newest change rides along,
	// so a video that finishes downloading appears without a reopen.
	vis, visArgs := visibleTrack("t", viewer)
	lib, err := s.fingerprint(ctx, `
		SELECT COUNT(*), COALESCE(MAX(t.id), 0), COALESCE(SUM(t.id), 0), COALESCE(MAX(t.scanned_at), ''),
		       (SELECT COUNT(*) || ':' || COALESCE(MAX(updated_at), '') FROM track_videos)
		  FROM tracks t WHERE `+vis, visArgs...)
	if err != nil {
		return out, err
	}
	out.Library = lib

	// updated_at moves on rename, add, remove and reorder (touchPlaylist), and
	// a playlist newly shared with the viewer changes the count.
	out.Playlists, err = s.fingerprint(ctx, `
		SELECT COUNT(*), COALESCE(MAX(p.updated_at), ''), COALESCE(SUM(p.id), 0)
		  FROM playlists p WHERE `+playlistAccessSQL, viewer, viewer)
	if err != nil {
		return out, err
	}

	out.Favorites, err = s.fingerprint(ctx, `
		SELECT COUNT(*), COALESCE(MAX(created_at), ''), COALESCE(SUM(track_id), 0)
		  FROM favorites WHERE user_id = ?`, viewer)
	if err != nil {
		return out, err
	}

	// updated_at moves with every status and progress change, so a download
	// in progress keeps the Requests screen live.
	out.Requests, err = s.fingerprint(ctx, `
		SELECT COUNT(*), COALESCE(MAX(updated_at), '')
		  FROM requests WHERE user_id = ?`, viewer)
	out.Wanted = out.Requests
	return out, err
}

// fingerprint runs a one-row query and hashes its columns. Opaque to the
// client, which only ever compares two for equality.
func (s *Store) fingerprint(ctx context.Context, q string, args ...any) (string, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return "", err
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return "", err
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(fmt.Sprint(vals...)))
	return hex.EncodeToString(sum[:8]), nil
}
