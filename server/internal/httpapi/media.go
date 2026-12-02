package httpapi

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/apierr"
	"github.com/austinarlint/mytunes/server/internal/artwork"
	"github.com/austinarlint/mytunes/server/internal/audio"
)

// handleStream serves audio bytes with full range support (§5).
//
// The heavy lifting is http.ServeContent's: it parses Range (including
// multi-range and suffix forms), emits 206 with a correct Content-Range,
// answers If-Range / If-Modified-Since, and returns 416 with
// `Content-Range: bytes */<size>` for an unsatisfiable range. Hand-rolling that
// is where seeking and background playback break, so this handler's only jobs
// are authorisation, the content type and the ETag.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}

	track, err := s.Store.GetTrack(r.Context(), user.ID, id)
	if err != nil {
		return storeError(err, "track %d", id)
	}

	f, err := os.Open(track.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// The row outlived the file. The next scan will remove it.
			s.log.WarnContext(r.Context(), "track file is missing",
				"track_id", id, "path", track.Path)
			return apierr.NotFound("the audio for track %d is no longer on disk", id)
		}
		return apierr.Internal(err, "opening track %d failed", id)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return apierr.Internal(err, "reading track %d failed", id)
	}

	format := audio.FormatForExt(filepath.Ext(track.Path))
	w.Header().Set("Content-Type", format.ContentType())
	// Accept-Ranges is set by ServeContent too, but stating it here means a
	// HEAD request advertises it even if ServeContent returns early.
	w.Header().Set("Accept-Ranges", "bytes")
	// A track's bytes never change in place: a re-tagged file is a new mtime
	// and therefore a new ETag.
	w.Header().Set("ETag", etagFor(fi))
	w.Header().Set("Cache-Control", "private, max-age=3600")

	dropUnknownRangeUnit(r)

	// ServeContent writes everything from here on, including error statuses,
	// so there is nothing left to return.
	http.ServeContent(w, r, filepath.Base(track.Path), fi.ModTime(), f)
	return nil
}

// dropUnknownRangeUnit removes a Range header whose unit is not "bytes".
//
// RFC 9110 §14.2: "An origin server MUST ignore a Range header field that
// contains a range unit it does not understand." http.ServeContent instead
// answers 416 for anything it cannot parse, so a client or proxy that sends,
// say, `Range: seconds=0-10` would be refused the whole file rather than served
// it. Stripping the header here restores the required behaviour; a genuine
// `bytes=` range, valid or not, is left for ServeContent to adjudicate.
func dropUnknownRangeUnit(r *http.Request) {
	rng := r.Header.Get("Range")
	if rng == "" {
		return
	}
	if unit, _, found := strings.Cut(rng, "="); !found ||
		!strings.EqualFold(strings.TrimSpace(unit), "bytes") {
		r.Header.Del("Range")
	}
}

func (s *Server) handleAlbumArt(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	// Artwork is library content too. A cover is not the music, but a child
	// being able to fetch any album's art by id is a way to enumerate the
	// library they were deliberately not given, so it follows the same rule.
	if ok, err := s.Store.AlbumVisible(r.Context(), mustUser(r).ID, id); err != nil {
		return apierr.Internal(err, "checking album %d failed", id)
	} else if !ok {
		return apierr.NotFound("album %d does not exist", id)
	}
	srcPath, err := s.Store.AlbumArtPath(r.Context(), id)
	if err != nil {
		return storeError(err, "album %d", id)
	}
	return s.serveArtwork(w, r, srcPath)
}

func (s *Server) handleArtistArt(w http.ResponseWriter, r *http.Request) error {
	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	if ok, err := s.Store.ArtistVisible(r.Context(), mustUser(r).ID, id); err != nil {
		return apierr.Internal(err, "checking artist %d failed", id)
	} else if !ok {
		return apierr.NotFound("artist %d does not exist", id)
	}
	srcPath, err := s.Store.ArtistArtPath(r.Context(), id)
	if err != nil {
		return storeError(err, "artist %d", id)
	}
	return s.serveArtwork(w, r, srcPath)
}

// handleRequestArt serves the artwork for a request.
//
// A request that has landed in the library gets the album's own cover. Before
// that, all we have is the provider's remote image, so the client is redirected
// to it rather than having the server proxy an arbitrary third-party URL.
func (s *Server) handleRequestArt(w http.ResponseWriter, r *http.Request) error {
	user := mustUser(r)

	id, err := pathInt(r, "id")
	if err != nil {
		return err
	}
	req, err := s.Store.GetRequest(r.Context(), id)
	if err != nil {
		return storeError(err, "request %d", id)
	}
	if req.UserID != user.ID && !user.IsAdmin {
		return apierr.NotFound("request %d does not exist", id)
	}

	if req.AlbumID != nil {
		srcPath, err := s.Store.AlbumArtPath(r.Context(), *req.AlbumID)
		if err == nil && srcPath != "" {
			return s.serveArtwork(w, r, srcPath)
		}
	}
	if req.RemoteArtURL != "" {
		http.Redirect(w, r, req.RemoteArtURL, http.StatusFound)
		return nil
	}
	return apierr.NotFound("request %d has no artwork", id)
}

// serveArtwork renders (or reuses a cached) rendition and serves it.
func (s *Server) serveArtwork(w http.ResponseWriter, r *http.Request, srcPath string) error {
	size, err := artwork.ParseSize(r.URL.Query().Get("size"))
	if err != nil {
		return apierr.BadRequest("%s", err.Error())
	}
	if srcPath == "" {
		// §5: 404 means "draw a placeholder and do not retry".
		return apierr.NotFound("no artwork available")
	}

	rend, err := s.Artwork.Get(srcPath, size)
	if err != nil {
		if errors.Is(err, artwork.ErrNoArtwork) {
			return apierr.NotFound("no artwork available")
		}
		return apierr.Internal(err, "rendering artwork failed")
	}

	f, err := os.Open(rend.Path)
	if err != nil {
		return apierr.NotFound("no artwork available")
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return apierr.Internal(err, "reading artwork failed")
	}

	w.Header().Set("Content-Type", rend.ContentType)
	w.Header().Set("ETag", etagFor(fi))
	// Artwork is immutable for a given source+size: the cache key includes the
	// source's mtime, so a changed cover yields a different URL-independent
	// ETag and the long max-age is safe.
	w.Header().Set("Cache-Control", "private, max-age=604800")
	dropUnknownRangeUnit(r)
	http.ServeContent(w, r, filepath.Base(rend.Path), fi.ModTime(), f)
	return nil
}

func etagFor(fi os.FileInfo) string {
	return `"` + formatHex(fi.ModTime().UnixNano()) + "-" + formatHex(fi.Size()) + `"`
}

func formatHex(n int64) string {
	const digits = "0123456789abcdef"
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	for n > 0 && i > 0 {
		i--
		buf[i] = digits[n&0xf]
		n >>= 4
	}
	return string(buf[i:])
}

// parseOptionalTime parses an RFC3339 timestamp, defaulting to now when empty.
func parseOptionalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Now(), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	return t, nil
}
