package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/provider"
)

// This file is the entire mechanism of the YouTube provider: an HTTP client to
// the mytunes-ytdl sidecar.
//
// There is no exec here, and no dependency on yt-dlp, ffmpeg or a JS runtime,
// which is the point. The myTunes image is FROM scratch — a static binary,
// non-root, read-only rootfs, every capability dropped — and keeping yt-dlp's
// Python/ffmpeg/Node stack out of it is worth more than the convenience of
// shelling out. The sidecar also holds the only read-write mount of the music
// library; myTunes keeps its read-only one.

// video is one search hit or resolved video as the sidecar reports it.
type video struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Channel  string `json:"channel"`
	Duration *int   `json:"duration"`
	URL      string `json:"url"`
	// Uploaded is "YYYYMMDD" when yt-dlp reports it, which is the only year
	// YouTube offers. Empty for flat search results.
	Uploaded string `json:"upload_date"`

	// Track, Artist and Album are set only for YouTube Music uploads, which
	// carry real music metadata rather than whatever an uploader typed into a
	// video title. Track and Artist are preferred when present; Album is
	// deliberately *not* used as the album name — see PlaceVideo.
	Track  string `json:"track"`
	Artist string `json:"artist"`
	Album  string `json:"album"`
}

type searchResponse struct {
	Results []video `json:"results"`
}

// jobSpec is what the provider asks the sidecar to download. The paths are
// relative to the sidecar's own music root and already sanitised; the sidecar
// sanitises them again and refuses anything that escapes the root, because one
// side of a trust boundary doing the checking is not a trust boundary.
type jobSpec struct {
	VideoID  string  `json:"video_id"`
	Dir      string  `json:"dir"`
	Filename string  `json:"filename"`
	Tags     jobTags `json:"tags"`
}

type jobTags struct {
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Title  string `json:"title"`
}

type jobCreated struct {
	ID    string `json:"id"`
	State string `json:"state"`
}

// jobStatus is the sidecar's view of one download.
type jobStatus struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Progress *float64 `json:"progress"`
	Detail   string   `json:"detail"`
	Error    string   `json:"error"`
	Path     string   `json:"path"`
}

type healthResponse struct {
	Status string `json:"status"`
	YtDlp  string `json:"yt_dlp"`
	FFmpeg string `json:"ffmpeg"`
	Node   string `json:"node"`
}

// errorResponse is the sidecar's error body. A message is best-effort: the
// sidecar puts yt-dlp's own first ERROR line in it, which is far more use than
// an exit code ("Video unavailable", "Private video", "Sign in to confirm your
// age").
type errorResponse struct {
	Error string `json:"error"`
}

type client struct {
	base  string
	token string
	hc    *http.Client
}

func newClient(base, token string, timeout time.Duration, hc *http.Client) *client {
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	return &client{base: strings.TrimRight(base, "/"), token: token, hc: hc}
}

// do performs one request and decodes a JSON body into out (which may be nil).
//
// Every failure is already mapped onto the provider error vocabulary, so the
// Provider methods above never have to think about HTTP status codes: 404 is
// ErrNotFound, anything else that went wrong is ErrUnavailable, because from a
// caller's point of view a broken sidecar and an unreachable one are the same
// condition.
func (c *client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding request for %s: %w", path, err)
		}
		reader = bytes.NewReader(buf)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return fmt.Errorf("youtube sidecar: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("youtube sidecar %s %s: %w: %w", method, path, err, provider.ErrUnavailable)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
	}()

	// Cap the body: the sidecar is trusted, but a bug there must not be able to
	// exhaust this process's memory.
	limited := io.LimitReader(resp.Body, 4<<20)

	if resp.StatusCode >= 400 {
		var e errorResponse
		_ = json.NewDecoder(limited).Decode(&e)
		msg := strings.TrimSpace(e.Error)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		switch resp.StatusCode {
		case http.StatusNotFound:
			return fmt.Errorf("youtube sidecar: %s: %w", msg, provider.ErrNotFound)
		case http.StatusBadRequest:
			return fmt.Errorf("youtube sidecar rejected the request: %s", msg)
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("youtube sidecar rejected our token: %w", provider.ErrUnavailable)
		default:
			return fmt.Errorf("youtube sidecar: HTTP %d: %s: %w",
				resp.StatusCode, msg, provider.ErrUnavailable)
		}
	}

	if out == nil {
		return nil
	}
	if err := json.NewDecoder(limited).Decode(out); err != nil {
		return fmt.Errorf("youtube sidecar: decoding %s: %w: %w", path, err, provider.ErrUnavailable)
	}
	return nil
}

func (c *client) health(ctx context.Context) (healthResponse, error) {
	var h healthResponse
	if err := c.do(ctx, http.MethodGet, "/healthz", nil, nil, &h); err != nil {
		return h, err
	}
	if h.Status != "ok" {
		return h, fmt.Errorf("youtube sidecar reports %q: %w", h.Status, provider.ErrUnavailable)
	}
	return h, nil
}

func (c *client) search(ctx context.Context, q string, limit int) ([]video, error) {
	var out searchResponse
	err := c.do(ctx, http.MethodGet, "/search", url.Values{
		"q":     {q},
		"limit": {strconv.Itoa(limit)},
	}, nil, &out)
	return out.Results, err
}

func (c *client) resolve(ctx context.Context, id string) (video, error) {
	var v video
	err := c.do(ctx, http.MethodGet, "/videos/"+url.PathEscape(id), nil, nil, &v)
	return v, err
}

func (c *client) createJob(ctx context.Context, spec jobSpec) (jobCreated, error) {
	var out jobCreated
	err := c.do(ctx, http.MethodPost, "/jobs", nil, spec, &out)
	return out, err
}

func (c *client) job(ctx context.Context, id string) (jobStatus, error) {
	var out jobStatus
	err := c.do(ctx, http.MethodGet, "/jobs/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

func (c *client) cancelJob(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/jobs/"+url.PathEscape(id), nil, nil, nil)
}
