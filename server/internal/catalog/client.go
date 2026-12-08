package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// UserAgent is sent with every request to a catalog. MusicBrainz requires one
// that names the application and how to reach its maintainers; the others are
// happier with one too. It names the software, never the person running it.
var UserAgent = "myTunes/dev ( https://github.com/arlintdev/mytunes )"

// SetVersion puts the server's version in UserAgent, as MusicBrainz asks.
func SetVersion(v string) {
	if v = strings.TrimSpace(v); v != "" {
		UserAgent = "myTunes/" + strings.TrimPrefix(v, "v") + " ( https://github.com/arlintdev/mytunes )"
	}
}

// maxBody caps a catalog response. The largest real one, a long discography,
// is a few hundred kilobytes.
const maxBody = 4 << 20

// Client is the HTTP side every catalog shares: a timeout, a polite pace, a
// size limit, and errors sorted into ErrNotFound and ErrUnavailable.
type Client struct {
	HTTP *http.Client
	// Interval is the least time between two requests to this service.
	Interval time.Duration

	mu   sync.Mutex
	next time.Time
}

// NewClient returns a client pacing itself to one request per interval.
func NewClient(interval time.Duration) *Client {
	return &Client{HTTP: &http.Client{Timeout: 15 * time.Second}, Interval: interval}
}

// wait blocks until this client may send another request.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	at := c.next
	if at.Before(now) {
		at = now
	}
	c.next = at.Add(c.Interval)
	c.mu.Unlock()
	if d := time.Until(at); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

// GetJSON fetches url and decodes it into out. A service that answers "slow
// down" (429, or 503, which is how MusicBrainz says it) is asked once more
// after a pause.
func (c *Client) GetJSON(ctx context.Context, url string, out any) error {
	err := c.getJSON(ctx, url, out)
	if errors.Is(err, errBusy) {
		t := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
		err = c.getJSON(ctx, url, out)
	}
	if errors.Is(err, errBusy) {
		return fmt.Errorf("%w: the service is busy", ErrUnavailable)
	}
	return err
}

var errBusy = errors.New("busy")

func (c *Client) getJSON(ctx context.Context, url string, out any) error {
	if err := c.wait(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable:
		return errBusy
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusBadRequest:
		return ErrNotFound
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out); err != nil {
		return fmt.Errorf("%w: unreadable answer: %v", ErrUnavailable, err)
	}
	return nil
}
