package lidarr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/austinarlint/mytunes/server/internal/provider"
)

// client is a minimal Lidarr v1 API client. It is unexported on purpose: no
// Lidarr type or URL may escape this package.
type client struct {
	base   string
	apiKey string
	hc     *http.Client
}

func newClient(baseURL, apiKey string, timeout time.Duration) *client {
	return &client{
		base:   strings.TrimRight(baseURL, "/"),
		apiKey: apiKey,
		hc:     &http.Client{Timeout: timeout},
	}
}

// apiError is a non-2xx response from Lidarr.
type apiError struct {
	Status int
	Body   string
	Path   string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("lidarr %s: http %d: %s", e.Path, e.Status, e.Body)
}

// Unwrap maps upstream failures onto the provider sentinel errors so callers
// never need to know Lidarr's status codes.
func (e *apiError) Unwrap() error {
	if e.Status == http.StatusNotFound {
		return provider.ErrNotFound
	}
	return provider.ErrUnavailable
}

func (c *client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var rdr io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding request for %s: %w", path, err)
		}
		rdr = bytes.NewReader(buf)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return fmt.Errorf("building request for %s: %w", path, err)
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		// Context cancellation is the caller's business, not an outage.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("lidarr %s: %w: %v", path, provider.ErrUnavailable, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &apiError{Status: resp.StatusCode, Body: strings.TrimSpace(string(snippet)), Path: path}
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out); err != nil {
		return fmt.Errorf("lidarr %s: decoding response: %w: %v", path, provider.ErrUnavailable, err)
	}
	return nil
}

// --- Lidarr wire types (kept private to this package) ---

type systemStatus struct {
	Version string `json:"version"`
}

type lidarrImage struct {
	CoverType string `json:"coverType"`
	URL       string `json:"url"`
	RemoteURL string `json:"remoteUrl"`
}

type lidarrArtist struct {
	ID              int64         `json:"id"`
	ArtistName      string        `json:"artistName"`
	ForeignArtistID string        `json:"foreignArtistId"`
	Images          []lidarrImage `json:"images"`
	Monitored       bool          `json:"monitored"`
	QualityProfile  int           `json:"qualityProfileId"`
	MetadataProfile int           `json:"metadataProfileId"`
	RootFolderPath  string        `json:"rootFolderPath"`
	Path            string        `json:"path"`
	AddOptions      *addOptions   `json:"addOptions,omitempty"`
}

type addOptions struct {
	Monitor                string `json:"monitor,omitempty"`
	SearchForMissingAlbums bool   `json:"searchForMissingAlbums"`
}

type albumStatistics struct {
	TrackFileCount  int `json:"trackFileCount"`
	TotalTrackCount int `json:"totalTrackCount"`
}

type lidarrAlbum struct {
	ID             int64            `json:"id"`
	Title          string           `json:"title"`
	ForeignAlbumID string           `json:"foreignAlbumId"`
	ReleaseDate    string           `json:"releaseDate"`
	Monitored      bool             `json:"monitored"`
	ArtistID       int64            `json:"artistId"`
	Artist         *lidarrArtist    `json:"artist"`
	Images         []lidarrImage    `json:"images"`
	Statistics     *albumStatistics `json:"statistics"`
	AnyReleaseOk   bool             `json:"anyReleaseOk"`
}

type rootFolder struct {
	ID   int64  `json:"id"`
	Path string `json:"path"`
}

type queueRecord struct {
	ID                    int64   `json:"id"`
	AlbumID               int64   `json:"albumId"`
	Size                  float64 `json:"size"`
	SizeLeft              float64 `json:"sizeleft"`
	Status                string  `json:"status"`
	TrackedDownloadState  string  `json:"trackedDownloadState"`
	TrackedDownloadStatus string  `json:"trackedDownloadStatus"`
	ErrorMessage          string  `json:"errorMessage"`
	Title                 string  `json:"title"`
}

type queuePage struct {
	Records []queueRecord `json:"records"`
}

type commandRequest struct {
	Name     string  `json:"name"`
	AlbumIDs []int64 `json:"albumIds,omitempty"`
	ArtistID int64   `json:"artistId,omitempty"`
}

type commandResponse struct {
	ID int64 `json:"id"`
}

type monitorRequest struct {
	AlbumIDs  []int64 `json:"albumIds"`
	Monitored bool    `json:"monitored"`
}

// imageURL picks the cover art URL for a given list of Lidarr images,
// preferring the absolute remote URL so clients do not need Lidarr access.
func imageURL(images []lidarrImage, base string) string {
	for _, want := range []string{"cover", "poster", "fanart"} {
		for _, img := range images {
			if img.CoverType != want {
				continue
			}
			if img.RemoteURL != "" {
				return img.RemoteURL
			}
			if img.URL != "" {
				if strings.HasPrefix(img.URL, "http://") || strings.HasPrefix(img.URL, "https://") {
					return img.URL
				}
				return base + "/" + strings.TrimLeft(img.URL, "/")
			}
		}
	}
	return ""
}

func yearFromReleaseDate(s string) *int {
	if len(s) < 4 {
		return nil
	}
	t, err := time.Parse("2006-01-02", s[:10])
	if err != nil {
		// Some responses carry a full RFC3339 timestamp.
		if t2, err2 := time.Parse(time.RFC3339, s); err2 == nil {
			y := t2.Year()
			return &y
		}
		return nil
	}
	y := t.Year()
	return &y
}
