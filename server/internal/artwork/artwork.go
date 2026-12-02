// Package artwork extracts cover art and serves resized, disk-cached copies.
//
// Art comes from one of two places: embedded in an audio file's tags, or an
// image file sitting beside the audio (cover.jpg, folder.jpg and friends). Both
// are represented by a single `source path` string — the store does not care
// which it is, and this package works it out from the file's extension.
package artwork

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // register PNG for decoding
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/dhowden/tag"
	"golang.org/x/image/draw"
)

// Size is the `size` query parameter on artwork endpoints (§5).
type Size string

const (
	SizeSM Size = "sm"
	SizeMD Size = "md"
	SizeLG Size = "lg"
)

// Pixels is the longest-edge target for a size. lg means "original", so 0.
func (s Size) Pixels() int {
	switch s {
	case SizeSM:
		return 200
	case SizeMD:
		return 600
	default:
		return 0
	}
}

// ParseSize validates a size parameter. Empty defaults to md, which is what a
// list view wants.
func ParseSize(s string) (Size, error) {
	switch Size(s) {
	case "":
		return SizeMD, nil
	case SizeSM:
		return SizeSM, nil
	case SizeMD:
		return SizeMD, nil
	case SizeLG:
		return SizeLG, nil
	}
	return "", fmt.Errorf("unknown size %q (want sm, md or lg)", s)
}

// ErrNoArtwork means the source has no usable image. The API turns this into a
// 404, which the app treats as "draw a placeholder, do not retry".
var ErrNoArtwork = errors.New("no artwork available")

// coverFileNames are the sidecar image names checked beside audio files, in
// preference order.
var coverFileNames = []string{
	"cover.jpg", "cover.jpeg", "cover.png",
	"folder.jpg", "folder.jpeg", "folder.png",
	"front.jpg", "front.jpeg", "front.png",
	"album.jpg", "albumart.jpg",
}

// FindSidecar looks for a cover image in dir. It returns "" when there is none.
// Matching is case-insensitive, because music libraries are full of Cover.JPG.
func FindSidecar(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	lower := make(map[string]string, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower[strings.ToLower(e.Name())] = e.Name()
	}
	for _, want := range coverFileNames {
		if actual, ok := lower[want]; ok {
			return filepath.Join(dir, actual)
		}
	}
	return ""
}

// HasEmbedded reports whether an audio file carries embedded cover art.
func HasEmbedded(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	m, err := tag.ReadFrom(f)
	if err != nil {
		return false
	}
	pic := m.Picture()
	return pic != nil && len(pic.Data) > 0
}

// Cache serves resized artwork, caching renditions on disk.
type Cache struct {
	dir string

	// inflight collapses concurrent renders of the same rendition so a cold
	// cache and a fast-scrolling client do not decode the same JPEG ten times.
	mu       sync.Mutex
	inflight map[string]*sync.WaitGroup
}

// NewCache creates the cache directory if needed.
func NewCache(dir string) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating artwork cache %s: %w", dir, err)
	}
	return &Cache{dir: dir, inflight: make(map[string]*sync.WaitGroup)}, nil
}

// Rendition is a ready-to-serve artwork file.
type Rendition struct {
	// Path is a local file the handler can hand to http.ServeContent.
	Path string
	// ContentType is the MIME type of Path.
	ContentType string
}

// Get returns the requested rendition of the artwork at srcPath, rendering and
// caching it if necessary.
//
// `lg` returns the original bytes untouched: re-encoding a 3000px cover to
// serve it at full size would only lose quality.
func (c *Cache) Get(srcPath string, size Size) (Rendition, error) {
	if srcPath == "" {
		return Rendition{}, ErrNoArtwork
	}
	fi, err := os.Stat(srcPath)
	if err != nil {
		return Rendition{}, fmt.Errorf("%w: %v", ErrNoArtwork, err)
	}

	if size == SizeLG && isImageFile(srcPath) {
		return Rendition{Path: srcPath, ContentType: contentTypeFor(srcPath)}, nil
	}

	// The cache key covers the source identity *and* its mtime and size, so an
	// album whose cover is replaced in place is not served stale art forever.
	key := cacheKey(srcPath, fi.ModTime().UnixNano(), fi.Size(), size)
	dest := filepath.Join(c.dir, key[:2], key+".jpg")

	if _, err := os.Stat(dest); err == nil {
		return Rendition{Path: dest, ContentType: "image/jpeg"}, nil
	}

	// Collapse concurrent renders of the same key.
	c.mu.Lock()
	if wg, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		wg.Wait()
		if _, err := os.Stat(dest); err == nil {
			return Rendition{Path: dest, ContentType: "image/jpeg"}, nil
		}
		return Rendition{}, ErrNoArtwork
	}
	wg := &sync.WaitGroup{}
	wg.Add(1)
	c.inflight[key] = wg
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.inflight, key)
		c.mu.Unlock()
		wg.Done()
	}()

	raw, err := LoadSource(srcPath)
	if err != nil {
		return Rendition{}, err
	}

	encoded, err := render(raw, size)
	if err != nil {
		return Rendition{}, err
	}
	if err := writeFileAtomic(dest, encoded); err != nil {
		return Rendition{}, err
	}
	return Rendition{Path: dest, ContentType: "image/jpeg"}, nil
}

// LoadSource returns the raw image bytes for an artwork source, pulling them
// out of an audio file's tags when the source is audio.
func LoadSource(srcPath string) ([]byte, error) {
	if isImageFile(srcPath) {
		b, err := os.ReadFile(srcPath)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNoArtwork, err)
		}
		return b, nil
	}

	f, err := os.Open(srcPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoArtwork, err)
	}
	defer func() { _ = f.Close() }()

	m, err := tag.ReadFrom(f)
	if err != nil {
		return nil, fmt.Errorf("%w: reading tags: %v", ErrNoArtwork, err)
	}
	pic := m.Picture()
	if pic == nil || len(pic.Data) == 0 {
		return nil, ErrNoArtwork
	}
	return pic.Data, nil
}

// render decodes raw and re-encodes it as JPEG at the requested size.
func render(raw []byte, size Size) ([]byte, error) {
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: decoding image: %v", ErrNoArtwork, err)
	}

	target := size.Pixels()
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, ErrNoArtwork
	}

	// Never upscale: a 150px cover requested at md stays 150px.
	if target > 0 && (w > target || h > target) {
		if w >= h {
			h = int(float64(h) * float64(target) / float64(w))
			w = target
		} else {
			w = int(float64(w) * float64(target) / float64(h))
			h = target
		}
		w = max(w, 1)
		h = max(h, 1)

		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		// CatmullRom is slower than bilinear but this result is cached, so the
		// cost is paid once per rendition.
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)
		src = dst
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 88}); err != nil {
		return nil, fmt.Errorf("encoding jpeg: %w", err)
	}
	return buf.Bytes(), nil
}

func cacheKey(srcPath string, mtime, size int64, s Size) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%d|%d|%s", srcPath, mtime, size, s)
	return hex.EncodeToString(h.Sum(nil))
}

// writeFileAtomic writes via a temporary file and renames, so a crash mid-write
// cannot leave a truncated cache entry that would be served forever.
func writeFileAtomic(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dest)
}

func isImageFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp":
		return true
	}
	return false
}

func contentTypeFor(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "image/jpeg"
	}
}

// Purge removes every cached rendition. Useful after a library rescan that
// changed artwork sources wholesale.
func (c *Cache) Purge() error {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(c.dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
