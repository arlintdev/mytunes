package store

import (
	"context"
	"strconv"

	"github.com/austinarlint/mytunes/server/internal/catalog"
)

// The library is everyone's: every song on the server, whoever added it.
// A person's own songs are the ones they have made theirs. They liked it,
// put it in one of their playlists, or asked for it and it came in. Plays,
// picks and skips are not here: playing something on a shared server,
// often from a mix or the radio, says how much you like it, not that it is
// yours, and the engine weighs them separately.

// MySong is one of a person's own songs and why it is theirs.
type MySong struct {
	TrackID   int64
	AlbumID   int64
	ArtistID  int64
	Liked     bool
	Playlist  bool
	Requested bool
}

// MySongs returns a person's own songs that they can still see, one entry
// per song.
func (s *Store) MySongs(ctx context.Context, userID int64) ([]MySong, error) {
	by := map[int64]*MySong{}
	var order []int64
	add := func(track, album, artist int64) *MySong {
		m := by[track]
		if m == nil {
			m = &MySong{TrackID: track, AlbumID: album, ArtistID: artist}
			by[track] = m
			order = append(order, track)
		}
		return m
	}
	cond, vargs := visibleTrack("t", userID)

	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.album_id, al.artist_id, 'liked'
		  FROM favorites f JOIN tracks t ON t.id = f.track_id JOIN albums al ON al.id = t.album_id
		 WHERE f.user_id = ? AND `+cond+`
		UNION ALL
		SELECT DISTINCT t.id, t.album_id, al.artist_id, 'playlist'
		  FROM playlists p JOIN playlist_tracks pt ON pt.playlist_id = p.id
		  JOIN tracks t ON t.id = pt.track_id JOIN albums al ON al.id = t.album_id
		 WHERE p.user_id = ? AND `+cond,
		append(append([]any{userID}, vargs...), append([]any{userID}, vargs...)...)...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var track, album, artist int64
		var why string
		if err := rows.Scan(&track, &album, &artist, &why); err != nil {
			_ = rows.Close()
			return nil, err
		}
		m := add(track, album, artist)
		if why == "liked" {
			m.Liked = true
		} else {
			m.Playlist = true
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	// Requests that came in: the song asked for, or the whole album when an
	// album was asked for (or the song can't be told apart on it).
	rows, err = s.db.QueryContext(ctx, `
		SELECT r.id, r.title, al.title, t.id, t.title, t.album_id, al.artist_id
		  FROM requests r JOIN albums al ON al.id = r.album_id JOIN tracks t ON t.album_id = al.id
		 WHERE r.user_id = ? AND r.status = 'available' AND `+cond+`
		 ORDER BY r.id, t.disc, t.number`, append([]any{userID}, vargs...)...)
	if err != nil {
		return nil, err
	}
	type cand struct {
		track, album, artist int64
		title                string
	}
	type req struct {
		title, album string
		tracks       []cand
	}
	var reqs []*req
	var last int64 = -1
	for rows.Next() {
		var id int64
		var rt, at string
		var c cand
		if err := rows.Scan(&id, &rt, &at, &c.track, &c.title, &c.album, &c.artist); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if id != last {
			reqs = append(reqs, &req{title: rt, album: at})
			last = id
		}
		reqs[len(reqs)-1].tracks = append(reqs[len(reqs)-1].tracks, c)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, r := range reqs {
		picked := r.tracks
		if r.title != "" && !catalog.SameName(r.title, r.album) && len(r.tracks) > 1 {
			var match []cand
			for _, c := range r.tracks {
				if catalog.TitleScore(r.title, c.title) > 0 {
					match = append(match, c)
				}
			}
			if len(match) > 0 {
				picked = match[:1]
			}
		}
		for _, c := range picked {
			add(c.track, c.album, c.artist).Requested = true
		}
	}

	out := make([]MySong, len(order))
	for i, id := range order {
		out[i] = *by[id]
	}
	return out, nil
}

// MySongsMark is a cheap marker of a person's own songs: a new like,
// playlist change or arrived request changes it.
func (s *Store) MySongsMark(ctx context.Context, userID int64) (string, error) {
	var favs, reqs int64
	var favAt, plAt, reqAt string
	err := s.db.QueryRowContext(ctx, `
		SELECT (SELECT COUNT(*) FROM favorites WHERE user_id = ?),
		       (SELECT COALESCE(MAX(created_at), '') FROM favorites WHERE user_id = ?),
		       (SELECT COALESCE(MAX(updated_at), '') || ':' || COUNT(*) FROM playlists WHERE user_id = ?),
		       (SELECT COUNT(*) FROM requests WHERE user_id = ? AND status = 'available'),
		       (SELECT COALESCE(MAX(updated_at), '') FROM requests WHERE user_id = ? AND status = 'available')`,
		userID, userID, userID, userID, userID).Scan(&favs, &favAt, &plAt, &reqs, &reqAt)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(favs, 10) + ":" + favAt + "|" + plAt + "|" + strconv.FormatInt(reqs, 10) + ":" + reqAt, nil
}
