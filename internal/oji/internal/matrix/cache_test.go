package matrix

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jufe-algo/internal/platform/clock"
)

// newFakeClock is the platform clock.Fixed test seam (Now/Advance).
func newFakeClock(now time.Time) *clock.Fixed { return clock.NewFixed(now) }

func TestTTLCacheLoadsOnceWithinTTL(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	cache := NewTTLCache[int](clock, 8)
	var loads int32
	load := func(context.Context) (int, error) {
		atomic.AddInt32(&loads, 1)
		return 42, nil
	}
	for i := 0; i < 3; i++ {
		value, err := cache.GetOrLoad(context.Background(), "k", time.Minute, load)
		if err != nil || value != 42 {
			t.Fatalf("GetOrLoad = %v/%v, want 42/nil", value, err)
		}
	}
	if got := atomic.LoadInt32(&loads); got != 1 {
		t.Fatalf("loader calls = %d, want 1 (TTL not applied)", got)
	}
	if cache.Len() != 1 {
		t.Fatalf("cache len = %d, want 1", cache.Len())
	}
}

func TestTTLCacheReloadsAfterExpiry(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	cache := NewTTLCache[int](clock, 8)
	var loads int32
	load := func(context.Context) (int, error) {
		return int(atomic.AddInt32(&loads, 1)), nil
	}
	_, _ = cache.GetOrLoad(context.Background(), "k", time.Minute, load)
	clock.Advance(59 * time.Second)
	if value, _ := cache.GetOrLoad(context.Background(), "k", time.Minute, load); value != 1 {
		t.Fatalf("within TTL value = %d, want cached 1", value)
	}
	clock.Advance(2 * time.Second)
	if value, _ := cache.GetOrLoad(context.Background(), "k", time.Minute, load); value != 2 {
		t.Fatalf("after expiry value = %d, want reloaded 2", value)
	}
}

func TestTTLCacheDoesNotCacheFailures(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	cache := NewTTLCache[int](clock, 8)
	var loads int32
	load := func(context.Context) (int, error) {
		atomic.AddInt32(&loads, 1)
		return 0, errors.New("upstream down")
	}
	for i := 0; i < 2; i++ {
		if _, err := cache.GetOrLoad(context.Background(), "k", time.Hour, load); err == nil {
			t.Fatalf("call %d: expected an error", i)
		}
	}
	if got := atomic.LoadInt32(&loads); got != 2 {
		t.Fatalf("loader calls = %d, want 2 (failures must not be cached)", got)
	}
	if cache.Len() != 0 {
		t.Fatalf("cache len = %d, want 0 after failures", cache.Len())
	}
}

func TestTTLCacheEvictsEarliestExpiry(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	cache := NewTTLCache[string](clock, 2)
	load := func(value string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return value, nil }
	}
	_, _ = cache.GetOrLoad(context.Background(), "a", 10*time.Minute, load("a"))
	_, _ = cache.GetOrLoad(context.Background(), "b", 20*time.Minute, load("b"))
	_, _ = cache.GetOrLoad(context.Background(), "c", 5*time.Minute, load("c"))
	if cache.Len() != 2 {
		t.Fatalf("cache len = %d, want bounded 2", cache.Len())
	}
	var reloads int32
	if _, _ = cache.GetOrLoad(context.Background(), "a", time.Minute, func(context.Context) (string, error) {
		atomic.AddInt32(&reloads, 1)
		return "a2", nil
	}); reloads != 1 {
		t.Fatalf("key a was not evicted (earliest expiry); reloads = %d", reloads)
	}
}

func TestTTLCacheCoalescesConcurrentMisses(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	cache := NewTTLCache[int](clock, 8)
	var loads int32
	release := make(chan struct{})
	load := func(context.Context) (int, error) {
		atomic.AddInt32(&loads, 1)
		<-release
		return 7, nil
	}
	const workers = 10
	var start sync.WaitGroup
	start.Add(workers)
	results := make(chan int, workers)
	for i := 0; i < workers; i++ {
		go func() {
			start.Done()
			value, err := cache.GetOrLoad(context.Background(), "k", time.Minute, load)
			if err == nil {
				results <- value
			}
		}()
	}
	start.Wait()
	time.Sleep(20 * time.Millisecond) // let the first loader enter
	close(release)
	for i := 0; i < workers; i++ {
		select {
		case value := <-results:
			if value != 7 {
				t.Fatalf("value = %d, want 7", value)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("missing result %d", i)
		}
	}
	if got := atomic.LoadInt32(&loads); got != 1 {
		t.Fatalf("loader calls = %d, want 1 (single-flight)", got)
	}
}
