// Package clock provides the injectable time source required by 《代码怎么组织》 #9:
// business code must never call time.Now() directly.
package clock

import (
	"sync"
	"time"
)

// Clock is the single time seam. Production code uses System; tests use Fixed.
type Clock interface {
	Now() time.Time
	Since(t time.Time) time.Duration
}

// System is the real wall clock. It is the only place in the codebase allowed
// to call time.Now().
type System struct{}

// Now returns the current time.
func (System) Now() time.Time { return time.Now() }

// Since returns the duration elapsed since t.
func (System) Since(t time.Time) time.Duration { return time.Since(t) }

// Fixed is a deterministic clock for tests and golden fixtures. It is safe for
// concurrent use; Advance lets a test move time forward explicitly.
type Fixed struct {
	mu  sync.Mutex
	now time.Time
}

// NewFixed returns a Fixed clock pinned at t.
func NewFixed(t time.Time) *Fixed { return &Fixed{now: t} }

// Now returns the pinned time.
func (c *Fixed) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Since returns the pinned duration elapsed since t.
func (c *Fixed) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

// Advance moves the pinned time forward by d.
func (c *Fixed) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Set moves the pinned time to t.
func (c *Fixed) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

var _ Clock = System{}
var _ Clock = (*Fixed)(nil)
