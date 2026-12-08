package clock

import (
	"sync"
	"testing"
	"time"
)

func TestFixedClock(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		advance time.Duration
		set     *time.Time
		want    time.Time
	}{
		{name: "pinned", want: base},
		{name: "advance", advance: 90 * time.Minute, want: base.Add(90 * time.Minute)},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := NewFixed(base)
			if tc.advance != 0 {
				c.Advance(tc.advance)
			}
			if tc.set != nil {
				c.Set(*tc.set)
			}
			if got := c.Now(); !got.Equal(tc.want) {
				t.Fatalf("Now() = %s, want %s", got, tc.want)
			}
			if got := c.Since(base); got != tc.want.Sub(base) {
				t.Fatalf("Since() = %s, want %s", got, tc.want.Sub(base))
			}
		})
	}
}

func TestSystemClockMovesForward(t *testing.T) {
	t.Parallel()
	var c System
	start := c.Now()
	if start.IsZero() {
		t.Fatal("System.Now() returned zero time")
	}
	if c.Since(start) < 0 {
		t.Fatal("System.Since() went backwards")
	}
}

func TestFixedClockConcurrentAdvance(t *testing.T) {
	t.Parallel()
	c := NewFixed(time.Unix(0, 0))
	var wg sync.WaitGroup
	const workers = 8
	const steps = 100
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < steps; j++ {
				c.Advance(time.Millisecond)
			}
		}()
	}
	wg.Wait()
	want := time.Unix(0, 0).Add(time.Duration(workers*steps) * time.Millisecond)
	if got := c.Now(); !got.Equal(want) {
		t.Fatalf("Now() = %s, want %s", got, want)
	}
}
