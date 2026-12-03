package library

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/austinarlint/mytunes/server/internal/store"
	"github.com/austinarlint/mytunes/server/internal/trash"
)

// Remover deletes tracks and albums from the library.
//
// It lives beside the scanner rather than in the HTTP layer because it is the
// scanner's mirror image: the scanner is the only thing that decides what is
// playable by finding audio in the music tree, and this is the only thing that
// decides something is not, by taking audio out of it. Both of them own the
// same invariant — the library rows describe the files in the music root — and
// keeping them in one package is what makes the interaction between a delete
// and a concurrent scan something you can read in one place.
//
// The ordering is the whole design:
//
//  1. Read a plan (which rows, which files).
//  2. Move the files into the trash, outside the music root.
//  3. Remove the rows.
//
// Files before rows, deliberately. If step 3 fails after step 2, the library
// has rows pointing at files that are gone, and the next scan prunes them —
// the system heals. Rows before files would leave audio in the music tree that
// nothing refers to, and the next scan would index it straight back in, so a
// delete that half-failed would silently undo itself. The failure that heals
// is the one to choose.
//
// It is also why a deleted track stays deleted: the file is no longer under
// the music root at all, so there is nothing for a rescan to find. Nothing
// marks it as deleted and nothing needs to — absence is the mechanism.
type Remover struct {
	store     *store.Store
	bin       *trash.Bin
	musicRoot string
	log       *slog.Logger
}

// NewRemover builds a Remover.
func NewRemover(st *store.Store, bin *trash.Bin, musicRoot string, log *slog.Logger) *Remover {
	if log == nil {
		log = slog.Default()
	}
	return &Remover{store: st, bin: bin, musicRoot: musicRoot, log: log}
}

// Removal is what a delete did, for the log and for the response.
type Removal struct {
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	Artist  string `json:"artist"`
	Album   string `json:"album"`

	store.DeletionResult

	// TrashDir is the batch the files were moved to. Empty when every file was
	// already missing, in which case nothing was moved and no batch was made.
	TrashDir string `json:"trash_dir,omitempty"`
	// FilesMoved and FilesMissing count the audio and artwork that was moved,
	// and the rows whose file had already gone from disk.
	FilesMoved   int `json:"files_moved"`
	FilesMissing int `json:"files_missing"`
}

// Actor is who asked, recorded in the trash manifest. The library is shared,
// so after the row is gone this is the only record of who removed it.
type Actor struct {
	ID       int64
	Username string
}

func (a Actor) String() string {
	if a.Username == "" {
		return fmt.Sprintf("user %d", a.ID)
	}
	return fmt.Sprintf("%s (user %d)", a.Username, a.ID)
}

// DeleteTrack removes one track from the library.
//
// store.ErrNotFound for an unknown id. trash.ErrOutsideRoot when the track's
// recorded path does not resolve to a regular file inside the music root, in
// which case nothing at all is touched.
func (r *Remover) DeleteTrack(ctx context.Context, id int64, by Actor) (*Removal, error) {
	plan, err := r.store.PlanTrackDeletion(ctx, id)
	if err != nil {
		return nil, err
	}
	return r.apply(ctx, plan, by)
}

// DeleteAlbum removes an album, every track in it, and its cover.
func (r *Remover) DeleteAlbum(ctx context.Context, id int64, by Actor) (*Removal, error) {
	plan, err := r.store.PlanAlbumDeletion(ctx, id)
	if err != nil {
		return nil, err
	}
	return r.apply(ctx, plan, by)
}

func (r *Remover) apply(ctx context.Context, plan *store.DeletionPlan, by Actor) (*Removal, error) {
	paths := make([]string, 0, len(plan.AudioPaths)+1)
	paths = append(paths, plan.AudioPaths...)
	if plan.ArtPath != "" {
		paths = append(paths, plan.ArtPath)
	}
	// A song's music video goes with it, unless another copy of the song in
	// the library still uses the same file. Read before the rows go: the
	// video rows cascade with their tracks, and after that nothing knows
	// which file was whose.
	videos, err := r.store.VideoPaths(ctx, plan.TrackIDs)
	if err != nil {
		return nil, fmt.Errorf("reading the music videos of %s %q: %w", plan.Kind, plan.Subject, err)
	}
	paths = append(paths, videos...)

	receipt, err := r.bin.Discard(ctx, trash.Manifest{
		Kind:      plan.Kind,
		DeletedBy: by.String(),
		Artist:    plan.Artist,
		Album:     plan.Album,
		Titles:    plan.Titles,
		TrackIDs:  plan.TrackIDs,
		AlbumID:   plan.AlbumID,
	}, paths)
	if err != nil {
		return nil, err
	}

	result, err := r.store.Purge(ctx, plan)
	if err != nil {
		// The files are already out of the library. Say so: the rows left
		// behind point at nothing and the next scan will prune them, so this
		// is recoverable, but it is not silent.
		r.log.ErrorContext(ctx, "audio was moved to the trash but the library rows could not be removed",
			"kind", plan.Kind, "subject", plan.Subject, "batch", receipt.Dir, "err", err)
		return nil, fmt.Errorf("removing the library rows for %s %q: %w", plan.Kind, plan.Subject, err)
	}

	// Empty directories the audio left behind. os.Remove, never RemoveAll: it
	// succeeds only on an empty directory, so a folder still holding a log, a
	// cue sheet or a track this delete did not cover is left exactly as it is.
	r.pruneEmptyDirs(ctx, paths)

	removal := &Removal{
		Kind:           plan.Kind,
		Subject:        plan.Subject,
		Artist:         plan.Artist,
		Album:          plan.Album,
		DeletionResult: result,
		TrashDir:       receipt.Dir,
		FilesMoved:     len(receipt.Moved),
		FilesMissing:   len(receipt.Missing),
	}

	r.log.InfoContext(ctx, "deleted from the library",
		"kind", plan.Kind, "subject", plan.Subject,
		"artist", plan.Artist, "album", plan.Album,
		"by", by.String(),
		"tracks", result.Tracks, "albums", result.Albums, "artists", result.Artists,
		"playlist_entries", result.PlaylistEntries, "favourites", result.Favorites,
		"requests_cancelled", len(result.Requests),
		"files_moved", removal.FilesMoved, "files_missing", removal.FilesMissing,
		"trash", receipt.Dir)

	return removal, nil
}

// RemoveVideo removes a track's music video and leaves the song alone. The
// file goes to the trash like any other, unless another copy of the song
// still uses it. store.ErrNotFound when the track has no video.
func (r *Remover) RemoveVideo(ctx context.Context, trackID int64, by Actor) error {
	v, err := r.store.TrackVideo(ctx, trackID)
	if err != nil {
		return err
	}
	if v.Path != "" {
		used, err := r.store.VideoPathUsed(ctx, v.Path, []int64{trackID})
		if err != nil {
			return err
		}
		if !used {
			if _, err := r.bin.Discard(ctx, trash.Manifest{
				Kind:      "video",
				DeletedBy: by.String(),
				TrackIDs:  []int64{trackID},
			}, []string{v.Path}); err != nil {
				return err
			}
		}
	}
	if err := r.store.DeleteVideo(ctx, trackID); err != nil {
		return err
	}
	r.log.InfoContext(ctx, "removed a music video", "track_id", trackID, "by", by.String(), "path", v.Path)
	return nil
}

// pruneEmptyDirs removes the album and artist directories a delete emptied.
//
// Best-effort and never fatal: an empty directory harms nothing (the scanner
// finds no audio in it), it is only untidy. Each candidate is re-checked
// against the music root before being touched, and the music root itself is
// never a candidate.
func (r *Remover) pruneEmptyDirs(ctx context.Context, paths []string) {
	seen := map[string]bool{}
	for _, p := range paths {
		dir := filepath.Dir(p)
		// The album directory, then the artist directory above it.
		for range 2 {
			if dir == "" || seen[dir] {
				break
			}
			seen[dir] = true
			if !r.insideRoot(dir) {
				break
			}
			if err := os.Remove(dir); err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					// Almost always "directory not empty", which is the
					// expected answer for an artist who still has albums.
					r.log.DebugContext(ctx, "left a directory in place after a delete",
						"dir", dir, "err", err)
				}
				break
			}
			r.log.InfoContext(ctx, "removed an empty directory left by a delete", "dir", dir)
			dir = filepath.Dir(dir)
		}
	}
}

// insideRoot reports whether dir is a directory strictly below the music root.
func (r *Remover) insideRoot(dir string) bool {
	clean := filepath.Clean(dir)
	if clean == filepath.Clean(r.musicRoot) {
		return false
	}
	rel, err := filepath.Rel(r.musicRoot, clean)
	return err == nil && !escapes(rel)
}

// Sweep removes expired trash. Exposed here so the scanner can call it on the
// scan tick without knowing what a trash bin is.
func (r *Remover) Sweep(ctx context.Context) (int, error) {
	return r.bin.Sweep(ctx)
}
