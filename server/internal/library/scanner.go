// Package library scans the music root into the database.
//
// Two things matter here. First, the scanner is the only thing that decides what
// is playable: audio on disk becomes a track row regardless of how it arrived,
// so the library survives the provider being uninstalled. Second, the scanner
// *reconciles* open requests — when audio matching a request appears, the
// request becomes `available` even if the provider never reported success.
package library

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dhowden/tag"

	"github.com/austinarlint/mytunes/server/internal/artwork"
	"github.com/austinarlint/mytunes/server/internal/audio"
	"github.com/austinarlint/mytunes/server/internal/store"
)

// Scanner walks the music root and keeps the database in step with it.
type Scanner struct {
	store     *store.Store
	musicRoot string
	log       *slog.Logger

	// sweeper enforces the trash retention at the end of a full scan. Optional
	// so a server built without a trash bin — and every existing test — still
	// scans.
	sweeper Sweeper

	// deleter retires a track that a replacement has superseded. Optional:
	// without one, a replacement lands in the library and the original is left
	// alone, so the user ends up with both copies. See replace.go.
	deleter TrackDeleter

	// mu makes Scan single-flight: a scheduled scan and an admin-triggered one
	// must not interleave, or they would fight over the same rows.
	mu       sync.Mutex
	scanning bool
}

// devicesForgottenAfter is how long an unused device stays in a user's list.
//
// A month: long enough that a laptop used only at weekends, or a phone left at
// home on holiday, is still there when you come back to it, and short enough
// that the list is the devices you actually use rather than every device you
// ever signed in on.
const devicesForgottenAfter = 30 * 24 * time.Hour

// Sweeper removes trash whose retention has run out.
//
// An interface rather than a *trash.Bin so the scanner keeps knowing nothing
// about where deleted files go: it owns the tick, not the policy.
type Sweeper interface {
	Sweep(ctx context.Context) (int, error)
}

// NewScanner builds a Scanner.
func NewScanner(st *store.Store, musicRoot string, log *slog.Logger) *Scanner {
	if log == nil {
		log = slog.Default()
	}
	return &Scanner{store: st, musicRoot: musicRoot, log: log}
}

// WithSweeper attaches the trash sweeper, so expired deletions are cleared by
// the same tick that keeps the library in step with the disk.
//
// One scheduled job rather than two: the retention does not need its own timer,
// and a server that is not scanning is not deleting either.
func (s *Scanner) WithSweeper(sw Sweeper) *Scanner {
	s.sweeper = sw
	return s
}

// Result summarises one scan.
type Result struct {
	Scanned   int `json:"scanned"`
	Added     int `json:"added"`
	Updated   int `json:"updated"`
	Removed   int `json:"removed"`
	Unchanged int `json:"unchanged"`
	Errors    int `json:"errors"`
	Completed int `json:"requests_completed"`
	// Replaced is how many tracks a finished replacement request displaced.
	Replaced int `json:"tracks_replaced"`
	// TrashSwept is how many expired deletions this scan cleared out. Only a
	// full scan sweeps; a directory scan is not the retention tick.
	TrashSwept int           `json:"trash_swept"`
	Duration   time.Duration `json:"-"`
	DurationS  float64       `json:"duration_s"`
	StartedAt  time.Time     `json:"started_at"`
}

// ErrBusy is returned when a scan is already running.
var ErrBusy = errors.New("a library scan is already in progress")

// Scanning reports whether a scan is in flight.
func (s *Scanner) Scanning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scanning
}

// Scan walks the music root, updates the library, prunes vanished files and
// then reconciles open requests.
//
// It returns ErrBusy rather than queueing if another scan is running.
func (s *Scanner) Scan(ctx context.Context) (Result, error) {
	s.mu.Lock()
	if s.scanning {
		s.mu.Unlock()
		return Result{}, ErrBusy
	}
	s.scanning = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.scanning = false
		s.mu.Unlock()
	}()

	start := time.Now()
	res := Result{StartedAt: start}
	log := s.log.With("music_root", s.musicRoot)
	log.InfoContext(ctx, "library scan starting")

	known, err := s.store.ScanIndex(ctx)
	if err != nil {
		return res, fmt.Errorf("loading scan index: %w", err)
	}
	seen := make(map[string]bool, len(known))

	// Album artwork is decided per directory: the first track in a folder
	// settles where that folder's cover comes from.
	dirArt := make(map[string]string)

	walkErr := filepath.WalkDir(s.musicRoot, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			// An unreadable directory should not abort the whole scan.
			log.WarnContext(ctx, "skipping unreadable path", "path", path, "err", err)
			res.Errors++
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if shouldSkipDir(d.Name()) && path != s.musicRoot {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if !audio.Supported(filepath.Ext(path)) {
			return nil
		}

		res.Scanned++

		info, err := d.Info()
		if err != nil {
			res.Errors++
			return nil
		}
		seen[path] = true

		// Skip files whose mtime and size are unchanged since the last scan.
		if prev, ok := known[path]; ok &&
			prev.Size == info.Size() &&
			prev.MTime != "" &&
			sameTime(prev.MTime, info.ModTime()) {
			res.Unchanged++
			return nil
		}

		dir := filepath.Dir(path)
		art, ok := dirArt[dir]
		if !ok {
			art = artwork.FindSidecar(dir)
			dirArt[dir] = art
		}

		tf, perr := s.parseFile(path, info)
		if perr != nil {
			log.WarnContext(ctx, "skipping unreadable audio file", "path", path, "err", perr)
			res.Errors++
			return nil
		}
		// Prefer a sidecar image; fall back to art embedded in this file.
		if art != "" {
			tf.ArtPath = art
		} else if artwork.HasEmbedded(path) {
			tf.ArtPath = path
			dirArt[dir] = path
		}

		if _, err := s.store.UpsertTrack(ctx, tf); err != nil {
			log.ErrorContext(ctx, "storing track failed", "path", path, "err", err)
			res.Errors++
			return nil
		}
		if _, existed := known[path]; existed {
			res.Updated++
		} else {
			res.Added++
		}
		return nil
	})
	if walkErr != nil && ctx.Err() != nil {
		return res, ctx.Err()
	}
	if walkErr != nil {
		return res, fmt.Errorf("walking %s: %w", s.musicRoot, walkErr)
	}

	// Anything in the index we did not see has left the disk.
	var gone []int64
	for path, entry := range known {
		if !seen[path] {
			gone = append(gone, entry.ID)
		}
	}
	if len(gone) > 0 {
		n, err := s.store.DeleteTracks(ctx, gone)
		if err != nil {
			return res, fmt.Errorf("removing vanished tracks: %w", err)
		}
		res.Removed = int(n)
	}
	if _, _, err := s.store.PruneEmpty(ctx); err != nil {
		return res, fmt.Errorf("pruning empty albums: %w", err)
	}
	// Loudness rows are keyed by path so they survive a track row being
	// rebuilt, which means nothing else ever removes them. Only after a full
	// scan that actually saw files: on an unmounted or empty music root this
	// would otherwise throw away every measurement in the library, and
	// re-reading every byte to recover them is expensive enough to be worth
	// one guard.
	if len(seen) > 0 {
		if n, err := s.store.PruneLoudness(ctx); err != nil {
			log.WarnContext(ctx, "pruning loudness rows failed", "err", err)
		} else if n > 0 {
			log.InfoContext(ctx, "pruned loudness rows for vanished files", "rows", n)
		}
		// Shares of deleted tracks, albums and playlists. Inert — ids are
		// never reused — so this is tidiness, under the same guard.
		if n, err := s.store.PruneShares(ctx); err != nil {
			log.WarnContext(ctx, "pruning shares failed", "err", err)
		} else if n > 0 {
			log.InfoContext(ctx, "pruned shares of things that no longer exist", "rows", n)
		}
	}

	if err := s.store.SetLastScan(ctx, time.Now()); err != nil {
		return res, fmt.Errorf("recording scan time: %w", err)
	}

	completed, err := s.Reconcile(ctx)
	if err != nil {
		log.ErrorContext(ctx, "reconciling requests after scan failed", "err", err)
	}
	res.Completed = completed

	// Replacements finish here, after the scan has given the new audio a row
	// and after Reconcile has marked the request available. On the tick rather
	// than at completion, because that is what makes it work whichever route
	// completed the request; see replace.go.
	res.Replaced = s.completeReplacements(ctx)

	// The trash retention rides on the scan tick. It is last, and its failure
	// does not fail the scan: leaving deleted files in the bin a while longer
	// is a tidiness problem, while reporting a failed scan over it would make
	// the library look broken.
	if s.sweeper != nil {
		swept, err := s.sweeper.Sweep(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			log.ErrorContext(ctx, "sweeping expired deletions failed", "err", err)
		}
		res.TrashSwept = swept
	}

	// So does forgetting devices nobody has used in a month. A device list is
	// only useful if it is the devices you actually use; without this it would
	// accumulate every phone the user ever signed in on. The scan tick is the
	// only periodic job in the process, which is why a thing with nothing to
	// do with the library is riding on it — and like the sweep, its failure is
	// logged rather than failing the scan.
	if n, err := s.store.PrunePlaybackDevices(ctx, devicesForgottenAfter, time.Now()); err != nil {
		if !errors.Is(err, context.Canceled) {
			log.WarnContext(ctx, "forgetting stale playback devices failed", "err", err)
		}
	} else if n > 0 {
		log.InfoContext(ctx, "forgot playback devices not seen in a long time", "devices", n)
	}

	res.Duration = time.Since(start)
	res.DurationS = res.Duration.Seconds()
	log.InfoContext(ctx, "library scan finished",
		"scanned", res.Scanned, "added", res.Added, "updated", res.Updated,
		"unchanged", res.Unchanged, "removed", res.Removed, "errors", res.Errors,
		"requests_completed", res.Completed, "tracks_replaced", res.Replaced,
		"trash_swept", res.TrashSwept,
		"duration", res.Duration)
	return res, nil
}

// ScanPath indexes one directory of the music root and then reconciles open
// requests, without walking the rest of the library.
//
// This is the fast path for "a download just finished": the audio is in one
// directory, and a full sweep of a large library to find it is both slow and
// unnecessary. dir is relative to the music root; a file path is accepted and
// its directory is used, which is what a provider reports.
//
// Two deliberate differences from Scan:
//
//   - Pruning is confined to this directory. A targeted scan has not looked at
//     the rest of the library, so it must never conclude that anything outside
//     dir has vanished.
//   - It does not record a last-scan time. /healthz reports when the library
//     was last swept in full, and a directory scan is not that.
//
// It returns ErrBusy if a full scan is already running — that scan will index
// the directory anyway.
func (s *Scanner) ScanPath(ctx context.Context, dir string) (Result, error) {
	abs, err := s.resolveInRoot(dir)
	if err != nil {
		return Result{}, err
	}

	s.mu.Lock()
	if s.scanning {
		s.mu.Unlock()
		return Result{}, ErrBusy
	}
	s.scanning = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.scanning = false
		s.mu.Unlock()
	}()

	start := time.Now()
	res := Result{StartedAt: start}
	log := s.log.With("dir", abs)

	// The whole index, filtered to this directory. Loading it all is a single
	// cheap query and keeps one definition of the index in the store; the
	// alternative is a LIKE with path escaping for no measurable gain.
	all, err := s.store.ScanIndex(ctx)
	if err != nil {
		return res, fmt.Errorf("loading scan index: %w", err)
	}
	prefix := abs + string(filepath.Separator)
	known := make(map[string]store.ScanIndexEntry)
	for path, entry := range all {
		if strings.HasPrefix(path, prefix) {
			known[path] = entry
		}
	}
	seen := make(map[string]bool, len(known))

	art := artwork.FindSidecar(abs)
	entries, err := os.ReadDir(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// The provider reported a path that is not there: nothing to do,
			// and not an error worth propagating — the scheduled scan is still
			// the backstop.
			log.InfoContext(ctx, "nothing to scan at the reported path")
			return res, nil
		}
		return res, fmt.Errorf("reading %s: %w", abs, err)
	}

	for _, d := range entries {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return res, ctxErr
		}
		if d.IsDir() || !d.Type().IsRegular() || !audio.Supported(filepath.Ext(d.Name())) {
			continue
		}
		path := filepath.Join(abs, d.Name())
		res.Scanned++

		info, err := d.Info()
		if err != nil {
			res.Errors++
			continue
		}
		seen[path] = true

		if prev, ok := known[path]; ok &&
			prev.Size == info.Size() &&
			prev.MTime != "" &&
			sameTime(prev.MTime, info.ModTime()) {
			res.Unchanged++
			continue
		}

		tf, perr := s.parseFile(path, info)
		if perr != nil {
			log.WarnContext(ctx, "skipping unreadable audio file", "path", path, "err", perr)
			res.Errors++
			continue
		}
		if art != "" {
			tf.ArtPath = art
		} else if artwork.HasEmbedded(path) {
			tf.ArtPath = path
		}

		if _, err := s.store.UpsertTrack(ctx, tf); err != nil {
			log.ErrorContext(ctx, "storing track failed", "path", path, "err", err)
			res.Errors++
			continue
		}
		if _, existed := known[path]; existed {
			res.Updated++
		} else {
			res.Added++
		}
	}

	// Only files in this directory may be concluded gone.
	var gone []int64
	for path, entry := range known {
		if !seen[path] && filepath.Dir(path) == abs {
			gone = append(gone, entry.ID)
		}
	}
	if len(gone) > 0 {
		n, err := s.store.DeleteTracks(ctx, gone)
		if err != nil {
			return res, fmt.Errorf("removing vanished tracks: %w", err)
		}
		res.Removed = int(n)
	}
	if _, _, err := s.store.PruneEmpty(ctx); err != nil {
		return res, fmt.Errorf("pruning empty albums: %w", err)
	}

	completed, err := s.Reconcile(ctx)
	if err != nil {
		log.ErrorContext(ctx, "reconciling requests after a directory scan failed", "err", err)
	}
	res.Completed = completed
	res.Replaced = s.completeReplacements(ctx)

	res.Duration = time.Since(start)
	res.DurationS = res.Duration.Seconds()
	log.InfoContext(ctx, "directory scan finished",
		"scanned", res.Scanned, "added", res.Added, "updated", res.Updated,
		"unchanged", res.Unchanged, "removed", res.Removed, "errors", res.Errors,
		"requests_completed", res.Completed, "tracks_replaced", res.Replaced,
		"duration", res.Duration)
	return res, nil
}

// resolveInRoot turns a provider-reported relative path into an absolute
// directory inside the music root.
//
// A provider's path arrives from outside this process — in the YouTube
// provider's case from the sidecar, which is the one component with write
// access to the user's music. Everything about it is checked here: it must stay
// inside the root, and a path to a file resolves to the directory holding it.
func (s *Scanner) resolveInRoot(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("a scan path is required")
	}
	if filepath.IsAbs(p) {
		// Already absolute — the scanner's own ScanTargets passes resolved
		// directories back in. Accept it only if it is genuinely inside the
		// root.
		rel, err := filepath.Rel(s.musicRoot, filepath.Clean(p))
		if err != nil || escapes(rel) {
			return "", fmt.Errorf("scan path %q is outside the music root", p)
		}
		p = rel
	}
	// A relative path is refused rather than clamped if it climbs out: the
	// path came from a provider, so a surprising one is worth a log line, not
	// a quietly rewritten scan of some other directory.
	clean := filepath.Clean(p)
	if escapes(clean) {
		return "", fmt.Errorf("scan path %q is outside the music root", p)
	}
	abs := filepath.Join(s.musicRoot, clean)

	// A file (or a path that no longer exists but looks like a file) scans the
	// directory that holds it.
	if fi, err := os.Stat(abs); err == nil && !fi.IsDir() {
		abs = filepath.Dir(abs)
	} else if err != nil && filepath.Ext(abs) != "" {
		abs = filepath.Dir(abs)
	}
	return abs, nil
}

// escapes reports whether a cleaned relative path leaves its base directory.
func escapes(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ScanTargets runs the scans a batch of coalesced completions asks for.
//
// An empty entry — a provider that finished but could not say where — means a
// full scan, and one of those makes every targeted scan in the batch redundant.
func (s *Scanner) ScanTargets(ctx context.Context, dirs []string) {
	full := false
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			full = true
		}
	}
	if full {
		if _, err := s.Scan(ctx); err != nil && !errors.Is(err, ErrBusy) &&
			!errors.Is(err, context.Canceled) {
			s.log.ErrorContext(ctx, "provider-triggered library scan failed", "err", err)
		}
		return
	}
	// Several tracks of the same album report different paths in the same
	// directory, so resolve first and scan each directory once.
	done := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if ctx.Err() != nil {
			return
		}
		abs, err := s.resolveInRoot(dir)
		if err != nil {
			s.log.WarnContext(ctx, "ignoring a scan path a provider reported",
				"dir", dir, "err", err)
			continue
		}
		if done[abs] {
			continue
		}
		done[abs] = true

		if _, err := s.ScanPath(ctx, abs); err != nil && !errors.Is(err, ErrBusy) &&
			!errors.Is(err, context.Canceled) {
			s.log.ErrorContext(ctx, "provider-triggered directory scan failed",
				"dir", abs, "err", err)
		}
	}
}

// parseFile reads tags and technical properties for one audio file.
func (s *Scanner) parseFile(path string, info fs.FileInfo) (store.TrackFile, error) {
	format := audio.FormatForExt(filepath.Ext(path))

	tf := store.TrackFile{
		Path:    path,
		Format:  string(format),
		Size:    info.Size(),
		ModTime: info.ModTime(),
	}

	f, err := os.Open(path)
	if err != nil {
		return tf, err
	}
	defer func() { _ = f.Close() }()

	// Tags first. A file with unreadable tags is still worth indexing from its
	// path, so a tag error is not fatal.
	if m, err := tag.ReadFrom(f); err == nil {
		tf.Title = strings.TrimSpace(m.Title())
		tf.Artist = strings.TrimSpace(m.Artist())
		tf.AlbumArt = strings.TrimSpace(m.AlbumArtist())
		tf.Album = strings.TrimSpace(m.Album())
		if n, _ := m.Track(); n > 0 {
			tf.Number = n
		}
		if d, _ := m.Disc(); d > 0 {
			tf.Disc = d
		}
		if y := m.Year(); y > 0 {
			year := y
			tf.Year = &year
		}
	}

	if props, err := audio.ReadFrom(f, info.Size(), format); err == nil {
		tf.DurationS = props.DurationS
		tf.Bitrate = props.Bitrate
	} else {
		// A duration we cannot read is cosmetic; keep the track.
		s.log.Debug("could not read audio properties", "path", path, "err", err)
	}

	// Fall back to the directory layout when tags are missing entirely:
	// .../Artist/Album/01 Title.flac is the near-universal convention.
	if tf.Album == "" || tf.AlbumArt == "" {
		albumDir := filepath.Base(filepath.Dir(path))
		artistDir := filepath.Base(filepath.Dir(filepath.Dir(path)))
		if tf.Album == "" && albumDir != "." && albumDir != string(filepath.Separator) {
			tf.Album = albumDir
		}
		if tf.AlbumArt == "" && tf.Artist == "" && artistDir != "." &&
			filepath.Dir(filepath.Dir(path)) != filepath.Dir(s.musicRoot) {
			tf.AlbumArt = artistDir
		}
	}
	if tf.Title == "" {
		base := filepath.Base(path)
		tf.Title = strings.TrimSuffix(base, filepath.Ext(base))
	}

	return tf, nil
}

// Reconcile completes open requests whose audio has appeared in the library.
//
// This is what makes a request independent of its provider: nothing here asks
// the provider anything. If the files are present, the request is done.
func (s *Scanner) Reconcile(ctx context.Context) (int, error) {
	open, err := s.store.OpenRequests(ctx)
	if err != nil {
		return 0, err
	}

	completed := 0
	for _, req := range open {
		if req.Title == "" || req.Artist == "" {
			// Nothing to match on; the provider poller is this request's only
			// route to completion.
			continue
		}
		album, err := s.store.FindAlbum(ctx, req.Artist, req.Title)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return completed, err
		}
		if album.TrackCount == 0 {
			continue
		}
		detail := fmt.Sprintf("%d tracks in the library", album.TrackCount)
		if err := s.store.MarkRequestAvailable(ctx, req.ID, album.ID, detail); err != nil {
			return completed, err
		}
		completed++
		s.log.InfoContext(ctx, "request satisfied by library scan",
			"request_id", req.ID, "album_id", album.ID,
			"artist", req.Artist, "title", req.Title)
	}
	return completed, nil
}

// Run scans once at startup (when scanOnStart) and then on every tick until ctx
// is cancelled.
func (s *Scanner) Run(ctx context.Context, interval time.Duration, scanOnStart bool) {
	if scanOnStart {
		if _, err := s.Scan(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.log.ErrorContext(ctx, "initial library scan failed", "err", err)
		}
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.Scan(ctx); err != nil &&
				!errors.Is(err, ErrBusy) && !errors.Is(err, context.Canceled) {
				s.log.ErrorContext(ctx, "scheduled library scan failed", "err", err)
			}
		}
	}
}

// shouldSkipDir filters out directories that never hold a user's music.
func shouldSkipDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "@eadir", "lost+found", "#recycle", "$recycle.bin",
		"incomplete", ".incomplete", "unpack", "_unpack":
		return true
	}
	return false
}

// sameTime compares a stored RFC3339 timestamp with a filesystem mtime to the
// second. Sub-second precision is not preserved across every filesystem, so
// comparing finer than that would re-parse every file on every scan.
func sameTime(stored string, mod time.Time) bool {
	t, err := time.Parse(time.RFC3339Nano, stored)
	if err != nil {
		if t, err = time.Parse(time.RFC3339, stored); err != nil {
			return false
		}
	}
	return t.Unix() == mod.Unix()
}
