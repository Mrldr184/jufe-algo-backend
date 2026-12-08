package ratelimit

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"jufe-algo/internal/platform/clock"
)

func TestAllowBurstThenRefill(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(base)
	// 5 events per minute, burst 5.
	l := New(Config{Limit: rate.Every(12 * time.Second), Burst: 5, Clock: clk})

	for i := 0; i < 5; i++ {
		if !l.Allow("ip:1.2.3.4") {
			t.Fatalf("allow #%d = false, want true (within burst)", i+1)
		}
	}
	if l.Allow("ip:1.2.3.4") {
		t.Fatal("allow after burst = true, want false")
	}
	// Refill one token after 12 seconds.
	clk.Advance(12 * time.Second)
	if !l.Allow("ip:1.2.3.4") {
		t.Fatal("allow after refill = false, want true")
	}
}

func TestKeysAreIndependent(t *testing.T) {
	t.Parallel()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	l := New(Config{Limit: rate.Every(time.Hour), Burst: 1, Clock: clk})
	if !l.Allow("a") {
		t.Fatal("first allow a = false")
	}
	if l.Allow("a") {
		t.Fatal("second allow a = true, want false")
	}
	if !l.Allow("b") {
		t.Fatal("first allow b = false (keys must be independent)")
	}
}

func TestConcurrentAllowConsumesExactlyBurst(t *testing.T) {
	t.Parallel()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	const burst = 25
	l := New(Config{Limit: rate.Every(time.Hour), Burst: burst, Clock: clk})
	var allowed int64
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.Allow("k") {
				atomic.AddInt64(&allowed, 1)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt64(&allowed); got != burst {
		t.Fatalf("allowed = %d, want exactly %d", got, burst)
	}
	if got := l.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1", got)
	}
}

func TestSweepRemovesIdleBuckets(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(base)
	l := New(Config{Limit: rate.Every(time.Hour), Burst: 1, IdleTTL: time.Minute, Clock: clk})

	l.Allow("old")
	clk.Advance(30 * time.Second)
	l.Allow("fresh")

	// Not yet idle: nothing removed.
	if removed := l.Sweep(); removed != 0 {
		t.Fatalf("Sweep() = %d, want 0", removed)
	}
	clk.Advance(31 * time.Second) // "old" idle 61s, "fresh" idle 31s
	if removed := l.Sweep(); removed != 1 {
		t.Fatalf("Sweep() = %d, want 1", removed)
	}
	if got := l.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1", got)
	}
}

func TestAllowN(t *testing.T) {
	t.Parallel()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	l := New(Config{Limit: rate.Every(time.Hour), Burst: 10, Clock: clk})
	if !l.AllowN("k", 4) {
		t.Fatal("AllowN(4) = false, want true")
	}
	if !l.AllowN("k", 6) {
		t.Fatal("AllowN(6) = false, want true")
	}
	if l.AllowN("k", 1) {
		t.Fatal("AllowN(1) after exhausting burst = true, want false")
	}
	if !l.AllowN("k", 0) {
		t.Fatal("AllowN(0) = false, want true (no-op)")
	}
}

func TestRunSweeperStopsOnCancel(t *testing.T) {
	t.Parallel()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	l := New(Config{Limit: rate.Every(time.Hour), Burst: 1, IdleTTL: time.Millisecond, Clock: clk})
	l.Allow("k")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		l.RunSweeper(ctx, time.Millisecond)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunSweeper did not stop after cancel")
	}
}

// table-driven token-bucket matrix: burst, refill steps and expected allows.
func TestAllowSequenceMatrix(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		burst    int
		perMin   time.Duration
		advance  []time.Duration
		wantEach []bool
	}{
		{
			name:  "burst 2 then refill after interval",
			burst: 2, perMin: 12 * time.Second,
			advance:  []time.Duration{0, 0, 12 * time.Second, 0},
			wantEach: []bool{true, true, true, false},
		},
		{
			name:  "burst 1 refill not yet due",
			burst: 1, perMin: 12 * time.Second,
			advance:  []time.Duration{0, 5 * time.Second, 7 * time.Second},
			wantEach: []bool{true, false, true},
		},
		{
			name:  "burst 3 immediately exhausted",
			burst: 3, perMin: time.Hour,
			advance:  []time.Duration{0, 0, 0, 0},
			wantEach: []bool{true, true, true, false},
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clk := clock.NewFixed(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
			l := New(Config{Limit: rate.Every(tc.perMin), Burst: tc.burst, Clock: clk})
			for i, step := range tc.advance {
				if step > 0 {
					clk.Advance(step)
				}
				if got := l.Allow("key"); got != tc.wantEach[i] {
					t.Fatalf("allow[%d] = %v, want %v", i, got, tc.wantEach[i])
				}
			}
		})
	}
}
