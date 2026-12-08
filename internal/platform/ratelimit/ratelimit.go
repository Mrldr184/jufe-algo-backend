// Package ratelimit implements the keyed in-process token bucket from
// 03 §1.5 / 06 W1-B16 (login 5r/m per IP+account, claim 5r/m per IP, plugin
// 5r/m per IP, exports 10/h per user). A background sweep drops buckets that
// have been idle for TTL, so the map cannot grow without bound.
package ratelimit

import (
	"context"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"jufe-algo/internal/platform/clock"
)

// DefaultIdleTTL is how long an unused key keeps its bucket.
const DefaultIdleTTL = 10 * time.Minute

// Config describes one limiter (a rate + burst scoped by caller-provided keys).
type Config struct {
	// Limit is the sustained rate in events per second (e.g. rate.Every(12*time.Second) = 5/min).
	Limit rate.Limit
	// Burst is the maximum bucket size (how many events may happen back-to-back).
	Burst int
	// IdleTTL overrides DefaultIdleTTL when positive.
	IdleTTL time.Duration
	// Clock is the time source; defaults to clock.System.
	Clock clock.Clock
}

// Limiter is a concurrency-safe map of per-key token buckets.
type Limiter struct {
	limit   rate.Limit
	burst   int
	idleTTL time.Duration
	clk     clock.Clock

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	lim      *rate.Limiter
	lastSeen time.Time
}

// New builds a keyed limiter.
func New(cfg Config) *Limiter {
	if cfg.IdleTTL <= 0 {
		cfg.IdleTTL = DefaultIdleTTL
	}
	if cfg.Clock == nil {
		cfg.Clock = clock.System{}
	}
	return &Limiter{
		limit:   cfg.Limit,
		burst:   cfg.Burst,
		idleTTL: cfg.IdleTTL,
		clk:     cfg.Clock,
		buckets: make(map[string]*bucket),
	}
}

// Allow consumes one token for key.
func (l *Limiter) Allow(key string) bool { return l.AllowN(key, 1) }

// AllowN consumes n tokens for key. n <= 0 always succeeds without consuming.
func (l *Limiter) AllowN(key string, n int) bool {
	if n <= 0 {
		return true
	}
	now := l.clk.Now()
	b := l.bucket(key, now)
	return b.lim.AllowN(now, n)
}

// bucket returns the key's bucket, creating it on first use and refreshing lastSeen.
func (l *Limiter) bucket(key string, now time.Time) *bucket {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{lim: rate.NewLimiter(l.limit, l.burst)}
		l.buckets[key] = b
	}
	b.lastSeen = now
	return b
}

// Sweep removes buckets idle for longer than the configured TTL and returns the
// number removed. It is safe to call concurrently with Allow.
func (l *Limiter) Sweep() int {
	now := l.clk.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	removed := 0
	for key, b := range l.buckets {
		if now.Sub(b.lastSeen) >= l.idleTTL {
			delete(l.buckets, key)
			removed++
		}
	}
	return removed
}

// Len reports the number of live buckets (tests and metrics).
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// RunSweeper calls Sweep every interval until ctx is cancelled. The composition
// root starts it once per limiter; tests can call Sweep directly.
func (l *Limiter) RunSweeper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			l.Sweep()
		}
	}
}
