package httpapi

import (
	"context"
	"sync"
	"time"
)

// refreshReplay holds, for the length of the reuse grace window, the session a
// refresh produced, keyed by the hash of the token that was presented to get
// it.
//
// It exists because the server cannot reconstruct that answer. A refresh token
// is persisted only as a SHA-256, by design, so the one moment its plaintext
// exists is the moment it is written to a response. A client whose concurrent
// refreshes raced — the bug this fixes — needs *that* answer: minting a second
// session per racing request would multiply live chains and make rotation
// meaningless.
//
// Deliberately in memory and deliberately not persisted. Writing plaintext
// refresh tokens to the database for ten seconds would undo the reason only
// hashes are stored there. The cost is that a restart inside the window
// forgets an in-flight answer, and the handler then returns 401 without
// revoking anything — the client's newest token still works, so the session
// survives.
type refreshReplay struct {
	mu      sync.Mutex
	entries map[string]*replayEntry
	now     func() time.Time
}

// replayEntry is one refresh in flight, and then the session it produced.
//
// It is claimed *before* the rotation is attempted, so that a sibling request
// racing the first one has something to wait on instead of finding an empty
// cache and failing. Which of the siblings performs the rotation is decided by
// the database, not by who got here first, so any of them may be the one to
// settle the entry — hence the settled guard, which makes settle idempotent and
// close(done) happen exactly once.
type replayEntry struct {
	done     chan struct{}
	deadline time.Time

	settled bool
	session sessionResponse
	ok      bool
}

func newRefreshReplay() *refreshReplay {
	return &refreshReplay{entries: make(map[string]*replayEntry), now: time.Now}
}

// claim returns the entry for key, creating it if this is the first request to
// present that token. created tells the caller it owns the cleanup: if it turns
// out to be neither the rotation nor a replay, it must settle the entry so a
// sibling is not left waiting for an answer that will never come.
//
// A zero ttl means the grace window is off, and the cache goes unused.
func (c *refreshReplay) claim(key string, ttl time.Duration) (e *replayEntry, created bool) {
	if ttl <= 0 {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictLocked()

	if existing, ok := c.entries[key]; ok {
		return existing, false
	}
	e = &replayEntry{done: make(chan struct{}), deadline: c.now().Add(ttl)}
	c.entries[key] = e
	return e, true
}

// settle publishes the outcome of a rotation to any sibling waiting on it.
// Settling with ok false drops the entry, so a sibling learns immediately
// rather than waiting out the window for an answer that is not coming.
//
// It is idempotent: the first call wins and later ones do nothing.
func (c *refreshReplay) settle(key string, e *replayEntry, s sessionResponse, ok bool) {
	if e == nil {
		return
	}
	c.mu.Lock()
	if e.settled {
		c.mu.Unlock()
		return
	}
	e.settled = true
	e.session, e.ok = s, ok
	if !ok {
		delete(c.entries, key)
	}
	c.mu.Unlock()
	close(e.done)
}

// await returns the session the refresh that claimed this entry produced,
// waiting while that refresh is still in flight.
//
// The wait is what makes genuinely simultaneous refreshes work: a sibling can
// reach this point microseconds before the winner has an answer to publish.
//
// The caller must not await an entry it created itself — there would be nobody
// to settle it.
func (c *refreshReplay) await(ctx context.Context, e *replayEntry) (sessionResponse, bool) {
	if e == nil {
		return sessionResponse{}, false
	}

	select {
	case <-e.done:
	case <-ctx.Done():
		return sessionResponse{}, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	return e.session, e.ok
}

// evictLocked drops settled entries whose window has passed. The map only ever
// holds one window's worth of refreshes, so there is nothing to sweep on a
// timer.
func (c *refreshReplay) evictLocked() {
	now := c.now()
	for k, e := range c.entries {
		if e.settled && now.After(e.deadline) {
			delete(c.entries, k)
		}
	}
}
