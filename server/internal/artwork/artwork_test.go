package artwork_test

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	_ "image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/artwork"
	"github.com/austinarlint/mytunes/server/internal/testaudio"
)

func TestParseSize(t *testing.T) {
	tests := map[string]struct {
		want    artwork.Size
		wantErr bool
	}{
		"":     {want: artwork.SizeMD}, // the default
		"sm":   {want: artwork.SizeSM},
		"md":   {want: artwork.SizeMD},
		"lg":   {want: artwork.SizeLG},
		"SM":   {wantErr: true},
		"huge": {wantErr: true},
		"200":  {wantErr: true},
	}
	for in, tc := range tests {
		got, err := artwork.ParseSize(in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseSize(%q) succeeded, want an error", in)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseSize(%q): %v", in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseSize(%q) = %q, want %q", in, got, tc.want)
		}
	}
}

func TestSizePixelsMatchTheContract(t *testing.T) {
	// §5: sm=200px, md=600px, lg=original.
	if got := artwork.SizeSM.Pixels(); got != 200 {
		t.Errorf("sm = %d, want 200", got)
	}
	if got := artwork.SizeMD.Pixels(); got != 600 {
		t.Errorf("md = %d, want 600", got)
	}
	if got := artwork.SizeLG.Pixels(); got != 0 {
		t.Errorf("lg = %d, want 0 (meaning the original)", got)
	}
}

func writeImage(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, testaudio.JPEG(w, h, color.RGBA{R: 10, G: 120, B: 200, A: 255}), 0o644); err != nil {
		t.Fatalf("writing %s: %v", name, err)
	}
	return path
}

func dims(t *testing.T, path string) (int, int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("opening %s: %v", path, err)
	}
	defer func() { _ = f.Close() }()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		t.Fatalf("decoding %s: %v", path, err)
	}
	return cfg.Width, cfg.Height
}

func TestResizeToEachSize(t *testing.T) {
	src := writeImage(t, t.TempDir(), "cover.jpg", 1200, 1200)
	cache, err := artwork.NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}

	tests := []struct {
		size    artwork.Size
		wantMax int
	}{
		{artwork.SizeSM, 200},
		{artwork.SizeMD, 600},
	}
	for _, tc := range tests {
		t.Run(string(tc.size), func(t *testing.T) {
			rend, err := cache.Get(src, tc.size)
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if rend.ContentType != "image/jpeg" {
				t.Errorf("ContentType = %q", rend.ContentType)
			}
			w, h := dims(t, rend.Path)
			if max(w, h) != tc.wantMax {
				t.Errorf("rendition is %dx%d, want a longest edge of %d", w, h, tc.wantMax)
			}
		})
	}

	// lg serves the original file untouched rather than re-encoding it.
	rend, err := cache.Get(src, artwork.SizeLG)
	if err != nil {
		t.Fatalf("Get(lg): %v", err)
	}
	if rend.Path != src {
		t.Errorf("lg returned %q, want the original file %q", rend.Path, src)
	}
}

func TestResizePreservesAspectRatio(t *testing.T) {
	src := writeImage(t, t.TempDir(), "wide.jpg", 1000, 500)
	cache, err := artwork.NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}

	rend, err := cache.Get(src, artwork.SizeSM)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	w, h := dims(t, rend.Path)
	if w != 200 {
		t.Errorf("width = %d, want 200 (the longest edge)", w)
	}
	if h != 100 {
		t.Errorf("height = %d, want 100 to preserve the 2:1 ratio", h)
	}
}

func TestResizeNeverUpscales(t *testing.T) {
	// A 150px cover asked for at md must stay 150px: blowing it up to 600
	// would only make it blurry and larger to transfer.
	src := writeImage(t, t.TempDir(), "small.jpg", 150, 150)
	cache, err := artwork.NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}

	rend, err := cache.Get(src, artwork.SizeMD)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	w, h := dims(t, rend.Path)
	if w != 150 || h != 150 {
		t.Errorf("rendition is %dx%d, want it left at 150x150", w, h)
	}
}

func TestRenditionsAreCachedAndKeyedOnContent(t *testing.T) {
	dir := t.TempDir()
	src := writeImage(t, dir, "cover.jpg", 800, 800)
	cacheDir := t.TempDir()
	cache, err := artwork.NewCache(cacheDir)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}

	first, err := cache.Get(src, artwork.SizeSM)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	second, err := cache.Get(src, artwork.SizeSM)
	if err != nil {
		t.Fatalf("Get again: %v", err)
	}
	if first.Path != second.Path {
		t.Errorf("the second call produced a different cache file: %q then %q",
			first.Path, second.Path)
	}

	// Replacing the cover in place must invalidate the cached rendition, or a
	// changed album cover would never be seen again. The key includes the
	// source's mtime and size.
	if err := os.WriteFile(src, testaudio.JPEG(400, 200, color.RGBA{R: 250, A: 255}), 0o644); err != nil {
		t.Fatalf("overwriting the cover: %v", err)
	}
	third, err := cache.Get(src, artwork.SizeSM)
	if err != nil {
		t.Fatalf("Get after replacement: %v", err)
	}
	if third.Path == first.Path {
		t.Error("a replaced cover was served from the old cache entry")
	}
	w, h := dims(t, third.Path)
	if w != 200 || h != 100 {
		t.Errorf("the new rendition is %dx%d, want 200x100", w, h)
	}
}

func TestExtractsEmbeddedArtworkFromAudio(t *testing.T) {
	dir := t.TempDir()
	jpegData := testaudio.JPEG(500, 500, color.RGBA{G: 200, A: 255})
	flacPath := filepath.Join(dir, "track.flac")
	if err := os.WriteFile(flacPath, testaudio.FLACWithPicture(44100, 44100*10, 2,
		testaudio.Tags{Title: "T", Artist: "A", Album: "Al"}, jpegData), 0o644); err != nil {
		t.Fatalf("writing the FLAC: %v", err)
	}

	if !artwork.HasEmbedded(flacPath) {
		t.Fatal("HasEmbedded returned false for a FLAC with a PICTURE block")
	}

	raw, err := artwork.LoadSource(flacPath)
	if err != nil {
		t.Fatalf("LoadSource: %v", err)
	}
	if !bytes.Equal(raw, jpegData) {
		t.Error("the extracted picture differs from the embedded one")
	}

	cache, err := artwork.NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	rend, err := cache.Get(flacPath, artwork.SizeSM)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	w, h := dims(t, rend.Path)
	if max(w, h) != 200 {
		t.Errorf("rendition is %dx%d, want a longest edge of 200", w, h)
	}
}

func TestNoArtworkCases(t *testing.T) {
	dir := t.TempDir()
	cache, err := artwork.NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}

	// A FLAC with no PICTURE block.
	plain := filepath.Join(dir, "plain.flac")
	if err := os.WriteFile(plain, testaudio.FLAC(44100, 44100, 2, testaudio.Tags{Title: "T"}), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if artwork.HasEmbedded(plain) {
		t.Error("HasEmbedded returned true for a FLAC with no picture")
	}

	// A file that is not an image at all.
	notImage := filepath.Join(dir, "broken.jpg")
	if err := os.WriteFile(notImage, []byte("definitely not a JPEG"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	tests := []struct {
		name string
		path string
	}{
		{"empty path", ""},
		{"missing file", filepath.Join(dir, "nope.jpg")},
		{"audio with no embedded art", plain},
		{"a file that does not decode", notImage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := cache.Get(tc.path, artwork.SizeSM)
			if !errors.Is(err, artwork.ErrNoArtwork) {
				t.Errorf("Get(%q) = %v, want ErrNoArtwork", tc.path, err)
			}
		})
	}
}

func TestFindSidecar(t *testing.T) {
	tests := []struct {
		name  string
		files []string
		want  string
	}{
		{"cover.jpg", []string{"01.flac", "cover.jpg"}, "cover.jpg"},
		{"folder.jpg", []string{"01.flac", "folder.jpg"}, "folder.jpg"},
		{"front.png", []string{"front.png"}, "front.png"},
		// Music libraries are full of Cover.JPG; matching must ignore case.
		{"case insensitive", []string{"Cover.JPG"}, "Cover.JPG"},
		// cover.jpg is preferred over folder.jpg when both exist.
		{"preference order", []string{"folder.jpg", "cover.jpg"}, "cover.jpg"},
		{"nothing usable", []string{"01.flac", "notes.txt"}, ""},
		{"empty directory", nil, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
					t.Fatalf("write %s: %v", f, err)
				}
			}
			got := artwork.FindSidecar(dir)
			if tc.want == "" {
				if got != "" {
					t.Errorf("FindSidecar = %q, want empty", got)
				}
				return
			}
			if filepath.Base(got) != tc.want {
				t.Errorf("FindSidecar = %q, want %q", filepath.Base(got), tc.want)
			}
		})
	}

	// A directory that does not exist is not an error, just no artwork.
	if got := artwork.FindSidecar("/no/such/directory/anywhere"); got != "" {
		t.Errorf("FindSidecar on a missing directory = %q", got)
	}
}

func TestPurge(t *testing.T) {
	src := writeImage(t, t.TempDir(), "cover.jpg", 800, 800)
	cacheDir := t.TempDir()
	cache, err := artwork.NewCache(cacheDir)
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}

	rend, err := cache.Get(src, artwork.SizeSM)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if _, err := os.Stat(rend.Path); err != nil {
		t.Fatalf("the rendition was not written: %v", err)
	}

	if err := cache.Purge(); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if _, err := os.Stat(rend.Path); !errors.Is(err, os.ErrNotExist) {
		t.Error("the rendition survived Purge")
	}

	// And the cache still works afterwards.
	if _, err := cache.Get(src, artwork.SizeSM); err != nil {
		t.Errorf("Get after Purge: %v", err)
	}
}

func TestConcurrentGetsCollapse(t *testing.T) {
	src := writeImage(t, t.TempDir(), "cover.jpg", 1500, 1500)
	cache, err := artwork.NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}

	// A fast-scrolling client asks for the same rendition many times at once.
	const n = 20
	type result struct {
		path string
		err  error
	}
	results := make(chan result, n)
	for range n {
		go func() {
			rend, err := cache.Get(src, artwork.SizeMD)
			results <- result{rend.Path, err}
		}()
	}

	var path string
	for range n {
		r := <-results
		if r.err != nil {
			t.Fatalf("concurrent Get: %v", r.err)
		}
		if path == "" {
			path = r.path
		} else if r.path != path {
			t.Errorf("concurrent Gets produced different files: %q and %q", path, r.path)
		}
	}
}
