package matrix

// Bounded in-process TTL cache with single-flight loading (08 §2.16-3).
//
// This is a deliberately local mechanism for the contest matrix sources only:
// it is not a general caching layer, and it never persists anything. A loader
// failure is not cached; a full cache evicts the entry that expires first.

import (
	"context"
	"sync"
	"time"

	"jufe-algo/internal/platform/clock"
)

// TTLCache is one bounded, single-flight TTL cache.
type TTLCache[T any] struct {
	mu         sync.Mutex
	clock      clock.Clock
	maxEntries int
	entries    map[string]cacheEntry[T]
	inflight   map[string]*cacheCall[T]
}

type cacheEntry[T any] struct {
	value     T
	expiresAt time.Time
}

type cacheCall[T any] struct {
	done  chan struct{}
	value T
	err   error
}

// NewTTLCache builds the cache. A nil clock falls back to the system clock and a
// non-positive capacity falls back to the default bound.
func NewTTLCache[T any](clk clock.Clock, maxEntries int) *TTLCache[T] {
	if clk == nil {
		clk = clock.System{}
	}
	if maxEntries <= 0 {
		maxEntries = maxCacheEntries
	}
	return &TTLCache[T]{
		clock: clk, maxEntries: maxEntries,
		entries: make(map[string]cacheEntry[T]), inflight: make(map[string]*cacheCall[T]),
	}
}

// Len reports the number of live entries (tests).
func (c *TTLCache[T]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// GetOrLoad returns the cached value, or loads it once while coalescing
// concurrent misses for the same key. A loader error is returned to every waiter
// and is not stored, so the next call retries.
func (c *TTLCache[T]) GetOrLoad(ctx context.Context, key string, ttl time.Duration,
	load func(context.Context) (T, error)) (T, error) {
	c.mu.Lock()
	if entry, ok := c.entries[key]; ok && c.clock.Now().Before(entry.expiresAt) {
		c.mu.Unlock()
		return entry.value, nil
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		return c.wait(ctx, call)
	}
	call := &cacheCall[T]{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	value, err := load(ctx)
	call.value, call.err = value, err

	c.mu.Lock()
	delete(c.inflight, key)
	if err == nil && ttl > 0 {
		c.store(key, value, ttl)
	}
	c.mu.Unlock()
	close(call.done)
	return value, err
}

// wait blocks until the in-flight call finishes or the caller's context dies.
func (c *TTLCache[T]) wait(ctx context.Context, call *cacheCall[T]) (T, error) {
	select {
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	case <-call.done:
		return call.value, call.err
	}
}

// store inserts one fresh entry, evicting the earliest-expiring one when full.
// The caller must hold c.mu.
func (c *TTLCache[T]) store(key string, value T, ttl time.Duration) {
	if len(c.entries) >= c.maxEntries {
		c.evictFirst()
	}
	c.entries[key] = cacheEntry[T]{value: value, expiresAt: c.clock.Now().Add(ttl)}
}

// evictFirst drops the entry with the earliest expiry. The cache is small
// (default 256), so the linear scan is cheaper than maintaining a heap.
// The caller must hold c.mu.
func (c *TTLCache[T]) evictFirst() {
	var victim string
	var earliest time.Time
	for key, entry := range c.entries {
		if victim == "" || entry.expiresAt.Before(earliest) {
			victim, earliest = key, entry.expiresAt
		}
	}
	if victim != "" {
		delete(c.entries, victim)
	}
}
