// Package trash holds audio that a user deleted, so that deleting is
// recoverable rather than final.
//
// Why this package exists at all: deleting a track is the first destructive
// operation in myTunes, and the gesture that triggers it is a swipe on a
// phone. A mistap must not be able to destroy music the user may have no other
// copy of. So "delete" means *move out of the library*, and the files sit in a
// bin for a while before anything actually unlinks them.
//
// Three things decide the design:
//
//   - The bin lives **outside the music root**, under the data directory. The
//     library scanner indexes everything it finds in the music tree, so a bin
//     inside it would be re-indexed on the next sweep and the delete would
//     undo itself. config.Load refuses a trash directory inside the music root
//     for exactly this reason.
//   - The bin is almost always on a *different filesystem* from the library
//     (a database volume and bulk storage), so a move cannot assume rename
//     works. It falls back to copy-then-unlink, and only unlinks once the copy
//     is durable.
//   - Each delete writes a manifest recording where every file came from, so a
//     restore is a copy back and not an archaeology exercise. The manifest is
//     also what the sweeper reads to decide what has expired.
//
// Layout, for one delete:
//
//	<trash dir>/20261202T174500Z-3f9c1a/
//	    manifest.json
//	    files/Evan Honer/Foolin' Ourselves/Foolin' Ourselves.m4a
//
// Files keep their path relative to the music root, so restoring a whole batch
// is `cp -a files/. /path/to/music/`.
package trash

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ErrOutsideRoot is returned for a path that does not resolve to a regular
// file inside the music root.
//
// It is a refusal, not a recovery: a library row pointing somewhere else means
// either the music root moved under the server or something constructed a path
// it should not have been able to, and in both cases the right answer is to
// touch nothing and say so loudly.
var ErrOutsideRoot = errors.New("path is outside the music root")

// Bin is the trash directory.
type Bin struct {
	dir       string
	musicRoot string
	retention time.Duration
	log       *slog.Logger
}

// New builds a Bin. dir must already be outside musicRoot — config.Load is
// what enforces that, so it is not re-litigated on every delete.
func New(dir, musicRoot string, retention time.Duration, log *slog.Logger) *Bin {
	if log == nil {
		log = slog.Default()
	}
	return &Bin{dir: dir, musicRoot: musicRoot, retention: retention, log: log}
}

// Dir is the trash directory, for logging and for /healthz.
func (b *Bin) Dir() string { return b.dir }

// Retention is how long a batch is kept.
func (b *Bin) Retention() time.Duration { return b.retention }

// --- the manifest -----------------------------------------------------------

// Manifest describes one delete. It is written as manifest.json beside the
// files, and is the record a restore works from.
type Manifest struct {
	// Kind is "track" or "album": what the user asked to delete, as opposed to
	// what that turned out to cascade into.
	Kind string `json:"kind"`

	DeletedAt time.Time `json:"deleted_at"`
	// ExpiresAt is when the sweeper may remove this batch. Recorded rather
	// than recomputed so that shortening the retention does not retroactively
	// expire what is already in the bin.
	ExpiresAt time.Time `json:"expires_at"`

	// DeletedBy is the user id and username that asked. The library is shared,
	// so "who removed this" is not answerable from the row that is gone.
	DeletedBy string `json:"deleted_by"`

	Artist string   `json:"artist"`
	Album  string   `json:"album"`
	Titles []string `json:"titles"`

	TrackIDs []int64 `json:"track_ids"`
	AlbumID  int64   `json:"album_id,omitempty"`

	Files []FileRecord `json:"files"`

	// Missing are rows whose file was already gone from disk. Recorded because
	// "the row existed and the file did not" is worth being able to see after
	// the fact, and because the batch would otherwise look empty for no
	// apparent reason.
	Missing []string `json:"missing,omitempty"`
}

// FileRecord is one file that was moved into the bin.
type FileRecord struct {
	// Original is the absolute path the file was moved from.
	Original string `json:"original"`
	// Relative is its path relative to the music root, which is also where it
	// sits under files/ inside the batch.
	Relative string `json:"relative"`
	Size     int64  `json:"size"`
}

// Receipt is what Discard did.
type Receipt struct {
	// Dir is the batch directory, logged so a restore has somewhere to start.
	Dir     string
	Moved   []string
	Missing []string
}

// --- resolving --------------------------------------------------------------

// Resolve checks that path names a regular file inside the music root and
// returns its path relative to that root.
//
// Every way a path can point outside the library is checked here, because this
// is the only gate between a database row and an unlink:
//
//   - a cleaned relative path that climbs out with "..";
//   - a symlink *at* the file, which would move the link and leave the target,
//     or worse, follow it out of the library;
//   - a symlink anywhere in the directories above it, which is how a path that
//     is lexically inside the root resolves to somewhere else entirely.
//
// The third is why the parent directory is resolved with EvalSymlinks and
// re-checked rather than trusting filepath.Rel on the lexical path. A path that
// does not exist at all is not an error: a row whose file has already gone is
// a case the delete path handles by cleaning up the row.
func (b *Bin) Resolve(path string) (rel string, exists bool, err error) {
	if !filepath.IsAbs(path) {
		return "", false, fmt.Errorf("%w: %q is not an absolute path", ErrOutsideRoot, path)
	}
	clean := filepath.Clean(path)

	rel, err = filepath.Rel(b.musicRoot, clean)
	if err != nil || escapes(rel) {
		return "", false, fmt.Errorf("%w: %q", ErrOutsideRoot, path)
	}

	fi, err := os.Lstat(clean)
	if errors.Is(err, fs.ErrNotExist) {
		return rel, false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("examining %s: %w", path, err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		// Never follow a symlink out. Moving the link would leave the audio
		// where it is and the scanner would re-index it; following it could
		// move a file from anywhere on the filesystem.
		return "", false, fmt.Errorf("%w: %q is a symbolic link", ErrOutsideRoot, path)
	}
	if !fi.Mode().IsRegular() {
		return "", false, fmt.Errorf("%w: %q is not a regular file", ErrOutsideRoot, path)
	}

	// The lexical check above says nothing about symlinked directories, so
	// resolve the parent for real and confirm it is still under the root.
	realParent, err := filepath.EvalSymlinks(filepath.Dir(clean))
	if err != nil {
		return "", false, fmt.Errorf("resolving the directory of %s: %w", path, err)
	}
	realRoot, err := filepath.EvalSymlinks(b.musicRoot)
	if err != nil {
		return "", false, fmt.Errorf("resolving the music root: %w", err)
	}
	parentRel, err := filepath.Rel(realRoot, realParent)
	if err != nil || escapes(parentRel) {
		return "", false, fmt.Errorf("%w: %q resolves to %q", ErrOutsideRoot, path, realParent)
	}

	return rel, true, nil
}

func escapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// --- discarding -------------------------------------------------------------

// Discard moves paths into a new batch directory and writes its manifest.
//
// Paths are resolved first and the whole set is refused if any of them escapes
// the music root: a half-done delete is worse than a refused one. A path whose
// file is already gone is recorded as missing and does not fail the batch.
//
// The manifest is written *after* the files are in place, so a batch directory
// with no manifest is an interrupted move rather than a lost record — which is
// also how Sweep reads it.
func (b *Bin) Discard(ctx context.Context, m Manifest, paths []string) (Receipt, error) {
	var receipt Receipt

	type item struct{ abs, rel string }
	var items []item
	for _, p := range paths {
		rel, exists, err := b.Resolve(p)
		if err != nil {
			// Loudly: this is the case the validation exists for.
			b.log.ErrorContext(ctx, "refusing to delete a path outside the music root",
				"path", p, "music_root", b.musicRoot, "err", err)
			return receipt, err
		}
		if !exists {
			receipt.Missing = append(receipt.Missing, p)
			continue
		}
		items = append(items, item{abs: p, rel: rel})
	}
	m.Missing = receipt.Missing

	now := time.Now().UTC()
	m.DeletedAt = now
	m.ExpiresAt = now.Add(b.retention)

	dir, err := b.newBatchDir(now)
	if err != nil {
		return receipt, err
	}
	receipt.Dir = dir

	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return receipt, err
		}
		dst := filepath.Join(dir, "files", it.rel)
		size, err := moveFile(it.abs, dst)
		if err != nil {
			return receipt, fmt.Errorf("moving %s to the trash: %w", it.abs, err)
		}
		receipt.Moved = append(receipt.Moved, it.abs)
		m.Files = append(m.Files, FileRecord{Original: it.abs, Relative: it.rel, Size: size})
	}

	if err := writeManifest(dir, m); err != nil {
		return receipt, err
	}

	b.log.InfoContext(ctx, "moved deleted audio to the trash",
		"batch", dir, "files", len(receipt.Moved), "missing", len(receipt.Missing),
		"expires_at", m.ExpiresAt.Format(time.RFC3339))
	return receipt, nil
}

// newBatchDir makes a directory whose name sorts chronologically and cannot
// collide with a second delete in the same second.
func (b *Bin) newBatchDir(now time.Time) (string, error) {
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("naming a trash batch: %w", err)
	}
	dir := filepath.Join(b.dir,
		now.Format("20060102T150405Z")+"-"+hex.EncodeToString(suffix[:]))
	if err := os.MkdirAll(filepath.Join(dir, "files"), 0o755); err != nil {
		return "", fmt.Errorf("creating the trash batch %s: %w", dir, err)
	}
	return dir, nil
}

func writeManifest(dir string, m Manifest) error {
	blob, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the trash manifest: %w", err)
	}
	path := filepath.Join(dir, manifestName)
	// Written to a temporary name and renamed, so Sweep never reads half a
	// manifest and concludes the batch is undated.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(blob, '\n'), 0o644); err != nil {
		return fmt.Errorf("writing the trash manifest: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("writing the trash manifest: %w", err)
	}
	return nil
}

const manifestName = "manifest.json"

// moveFile moves src to dst, which may be on another filesystem.
//
// Rename first, because within one filesystem it is atomic and free. Across
// filesystems — the normal case here, with the library on bulk storage and the
// data directory on a system volume — it fails with EXDEV and the fallback
// copies. The copy is fsynced before the original is unlinked: a power cut
// between the two must leave the file in the library, never in neither place.
func moveFile(src, dst string) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	if err := os.Rename(src, dst); err == nil {
		fi, statErr := os.Stat(dst)
		if statErr != nil {
			return 0, nil //nolint:nilerr // the move succeeded; the size is cosmetic
		}
		return fi.Size(), nil
	}

	size, err := copyFile(src, dst)
	if err != nil {
		_ = os.Remove(dst)
		return 0, err
	}
	if err := os.Remove(src); err != nil {
		// The copy is good but the original is still there, and the scanner
		// would re-index it. Undo the copy so the library is left consistent
		// and the delete reports failure.
		_ = os.Remove(dst)
		return 0, fmt.Errorf("removing %s after copying it to the trash: %w", src, err)
	}
	return size, nil
}

func copyFile(src, dst string) (int64, error) {
	// O_NOFOLLOW: Resolve already rejected a symlink, but the open is what
	// actually reads bytes and it should not be the one place that trusts a
	// check made a moment earlier against a path something else could have
	// swapped in the meantime.
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return 0, err
	}
	size, err := io.Copy(out, in)
	if err != nil {
		_ = out.Close()
		return 0, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return 0, err
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	return size, nil
}

// --- sweeping ---------------------------------------------------------------

// Sweep removes batches whose retention has run out. It returns how many it
// removed.
//
// Called at the end of a full library scan, so the retention is enforced by
// the same tick that keeps the library in step with the disk — one scheduled
// job rather than two. A batch whose manifest is unreadable is aged by the
// directory's own mtime instead of being kept for ever.
func (b *Bin) Sweep(ctx context.Context) (int, error) {
	entries, err := os.ReadDir(b.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("reading the trash directory %s: %w", b.dir, err)
	}

	now := time.Now()
	removed := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(b.dir, e.Name())
		expiry, ok := b.expiryOf(dir, e)
		if !ok || now.Before(expiry) {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			b.log.WarnContext(ctx, "could not remove an expired trash batch",
				"batch", dir, "err", err)
			continue
		}
		removed++
		b.log.InfoContext(ctx, "removed an expired trash batch",
			"batch", dir, "expired_at", expiry.Format(time.RFC3339))
	}
	return removed, nil
}

// expiryOf reads a batch's expiry from its manifest, falling back to the
// directory's mtime plus the current retention when there is no readable one.
func (b *Bin) expiryOf(dir string, e fs.DirEntry) (time.Time, bool) {
	blob, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err == nil {
		var m Manifest
		if err := json.Unmarshal(blob, &m); err == nil && !m.ExpiresAt.IsZero() {
			return m.ExpiresAt, true
		}
	}
	info, err := e.Info()
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime().Add(b.retention), true
}

// --- reading ----------------------------------------------------------------

// Batches lists what is in the bin, newest first. Nothing in the API exposes
// this; it is here so that a restore can be scripted against the manifests
// rather than against the directory names.
func (b *Bin) Batches() ([]Manifest, error) {
	entries, err := os.ReadDir(b.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]Manifest, 0, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		if !entries[i].IsDir() {
			continue
		}
		blob, err := os.ReadFile(filepath.Join(b.dir, entries[i].Name(), manifestName))
		if err != nil {
			continue
		}
		var m Manifest
		if err := json.Unmarshal(blob, &m); err != nil {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}
