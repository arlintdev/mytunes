package video

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// errJobGone is the sidecar not knowing a job: it restarted, or forgot a
// finished one past its retention.
var errJobGone = errors.New("the download service no longer knows that job")

// client speaks to the mytunes-ytdl sidecar (server/ytdl/README.md): its
// search, and its "video" jobs.
type client struct {
	base  string
	token string
	hc    *http.Client
}

func newClient(base, token string) *client {
	return &client{
		base:  strings.TrimRight(base, "/"),
		token: token,
		hc:    &http.Client{Timeout: 90 * time.Second},
	}
}

type job struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Progress *float64 `json:"progress"`
	Error    string   `json:"error"`
	Path     string   `json:"path"`
	Video    *struct {
		Width    int `json:"width"`
		Height   int `json:"height"`
		Duration int `json:"duration"`
	} `json:"video"`
}

func (c *client) search(ctx context.Context, query string) ([]Candidate, error) {
	var out struct {
		Results []Candidate `json:"results"`
	}
	q := url.Values{"q": {query}, "limit": {"10"}, "kind": {"videos"}}
	err := c.do(ctx, http.MethodGet, "/search?"+q.Encode(), nil, &out)
	return out.Results, err
}

func (c *client) start(ctx context.Context, videoID string, maxHeight int) (job, error) {
	body := map[string]any{"kind": "video", "video_id": videoID}
	if maxHeight > 0 {
		body["max_height"] = maxHeight
	}
	var j job
	err := c.do(ctx, http.MethodPost, "/jobs", body, &j)
	return j, err
}

func (c *client) job(ctx context.Context, id string) (job, error) {
	var j job
	err := c.do(ctx, http.MethodGet, "/jobs/"+url.PathEscape(id), nil, &j)
	return j, err
}

func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("download service: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	limited := io.LimitReader(resp.Body, 4<<20)
	if resp.StatusCode >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(limited).Decode(&e)
		if resp.StatusCode == http.StatusNotFound && strings.HasPrefix(path, "/jobs/") {
			return errJobGone
		}
		msg := strings.TrimSpace(e.Error)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("download service: HTTP %d: %s", resp.StatusCode, msg)
	}
	return json.NewDecoder(limited).Decode(out)
}
