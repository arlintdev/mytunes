package catalog

import (
	"sync"
	"time"
)

// cache keeps answers from outside services, so an artist page opened twice
// costs one round of requests, and only one caller fetches a missing entry
// while the rest wait for it.
type cache struct {
	mu      sync.Mutex
	entries map[string]*entry
	max     int
	now     func() time.Time
}

type entry struct {
	val     any
	err     error
	expires time.Time
	used    time.Time
	ready   chan struct{}
}

func newCache(max int) *cache {
	return &cache{entries: make(map[string]*entry), max: max, now: time.Now}
}

// get returns the cached value for key, or calls fetch once to fill it. A
// failure is kept for a minute, so a service that is down is not asked again
// by every page view.
func (c *cache) get(key string, ttl time.Duration, fetch func() (any, error)) (any, error) {
	c.mu.Lock()
	now := c.now()
	if e, ok := c.entries[key]; ok {
		select {
		case <-e.ready:
			if now.Before(e.expires) {
				e.used = now
				c.mu.Unlock()
				return e.val, e.err
			}
		default:
			c.mu.Unlock()
			<-e.ready
			return e.val, e.err
		}
	}
	e := &entry{ready: make(chan struct{}), used: now}
	c.entries[key] = e
	c.evict()
	c.mu.Unlock()

	val, err := fetch()
	c.mu.Lock()
	e.val, e.err = val, err
	if err != nil {
		e.expires = c.now().Add(time.Minute)
	} else {
		e.expires = c.now().Add(ttl)
	}
	close(e.ready)
	c.mu.Unlock()
	return val, err
}

// evict drops the least recently used finished entries over the limit. Called
// with mu held.
func (c *cache) evict() {
	for len(c.entries) > c.max {
		var oldKey string
		var old *entry
		for k, e := range c.entries {
			select {
			case <-e.ready:
			default:
				continue
			}
			if old == nil || e.used.Before(old.used) {
				oldKey, old = k, e
			}
		}
		if old == nil {
			return
		}
		delete(c.entries, oldKey)
	}
}

// clear empties the cache, for when the set of enabled catalogs changes.
func (c *cache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		select {
		case <-e.ready:
			delete(c.entries, k)
		default:
		}
	}
}
