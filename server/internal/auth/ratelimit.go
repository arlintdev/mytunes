package auth

import (
	"strings"
	"sync"
	"time"
)

// Login rate limit from §2: 5 failures per username per minute, then 429.
const (
	LoginMaxFailures = 5
	LoginWindow      = time.Minute
)

// LoginLimiter counts recent login failures per username.
//
// It is keyed by username rather than by IP on purpose: the threat is password
// guessing against a specific account, and a NAT'd household shares one IP.
// Keying by username does mean an attacker can lock a known user out for a
// minute at a time, which is the trade the contract asks for.
//
// Counting happens under the normalised (lower-cased) username so that
// alternating case cannot multiply the allowance.
type LoginLimiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
	max      int
	window   time.Duration
	now      func() time.Time
}

// NewLoginLimiter returns a limiter with the contract's thresholds.
func NewLoginLimiter() *LoginLimiter {
	return NewLoginLimiterWith(LoginMaxFailures, LoginWindow, time.Now)
}

// NewLoginLimiterWith allows tests to control the thresholds and the clock.
func NewLoginLimiterWith(max int, window time.Duration, now func() time.Time) *LoginLimiter {
	if now == nil {
		now = time.Now
	}
	return &LoginLimiter{
		failures: make(map[string][]time.Time),
		max:      max,
		window:   window,
		now:      now,
	}
}

func normalise(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

// Allowed reports whether a login attempt for username may proceed, and if not,
// how long until it may. Calling it does not consume anything.
func (l *LoginLimiter) Allowed(username string) (bool, time.Duration) {
	key := normalise(username)
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	times := l.prune(key, now)
	if len(times) < l.max {
		return true, 0
	}
	// Blocked until the oldest failure in the window ages out.
	retry := times[0].Add(l.window).Sub(now)
	if retry < 0 {
		retry = 0
	}
	return false, retry
}

// RecordFailure counts one failed attempt.
func (l *LoginLimiter) RecordFailure(username string) {
	key := normalise(username)
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	times := l.prune(key, now)
	// Cap the slice so a sustained attack cannot grow it without bound.
	if len(times) >= l.max*4 {
		times = times[1:]
	}
	l.failures[key] = append(times, now)
}

// Reset clears the counter for a username after a successful login.
func (l *LoginLimiter) Reset(username string) {
	key := normalise(username)
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}

// prune drops failures outside the window. The caller holds the lock.
func (l *LoginLimiter) prune(key string, now time.Time) []time.Time {
	times := l.failures[key]
	cutoff := now.Add(-l.window)
	i := 0
	for i < len(times) && !times[i].After(cutoff) {
		i++
	}
	if i > 0 {
		times = times[i:]
		if len(times) == 0 {
			delete(l.failures, key)
		} else {
			l.failures[key] = times
		}
	}
	return times
}

// Sweep drops empty and stale entries. Called periodically so that a long-lived
// process does not accumulate a map entry per attempted username.
func (l *LoginLimiter) Sweep() {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for key := range l.failures {
		l.prune(key, now)
	}
}
