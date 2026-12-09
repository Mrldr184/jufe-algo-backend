package metrics

// The sampler is the only code that keeps the pull-based gauges (pgxpool + River
// queue depth) fresh. These tests pin that injected snapshots reach the expected
// series, that a failing River query does not kill the loop, and that the loop
// returns when ctx is cancelled (no leaked goroutine).

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// sampleValue returns the value of one exposition line, e.g.
// 'jufe_river_queue_depth{queue="oj"}'.
func sampleValue(t *testing.T, m *Metrics, series string) float64 {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want 200", rec.Code)
	}
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		if !strings.HasPrefix(line, series+" ") {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimPrefix(line, series+" "), 64)
		if err != nil {
			t.Fatalf("parse %q: %v", line, err)
		}
		return value
	}
	t.Fatalf("series %q missing from /metrics:\n%s", series, rec.Body.String())
	return 0
}

// waitClosed fails unless ch closes within the deadline.
func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not finish within 2s (leaked goroutine?)", what)
	}
}

func TestSamplerPublishesPoolAndRiverSnapshots(t *testing.T) {
	m := New()
	var poolCalls atomic.Int64
	sampled := make(chan struct{}, 1)
	sources := SampleSources{
		DBPool: func() DBPoolStats {
			poolCalls.Add(1)
			return DBPoolStats{MaxConns: 10, TotalConns: 3, IdleConns: 2, AcquiredConns: 1,
				AcquireCount: 7, AcquireDuration: 1500 * time.Millisecond}
		},
		RiverQueueDepth: func(context.Context) (map[string]float64, error) {
			select {
			case sampled <- struct{}{}:
			default:
			}
			return map[string]float64{"oj": 4, "ops": 0}, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.RunSampler(ctx, 2*time.Millisecond, nil, sources)
		close(done)
	}()

	select {
	case <-sampled:
	case <-time.After(2 * time.Second):
		t.Fatal("sampler never sampled the River queue depth")
	}
	cancel()
	waitClosed(t, done, "sampler")

	// Gauges: one pool_conns series per pgxpool state.
	for state, want := range map[string]float64{
		"max": 10, "total": 3, "idle": 2, "acquired": 1, "constructing": 0,
	} {
		series := `jufe_db_pool_conns{state="` + state + `"}`
		if got := sampleValue(t, m, series); got != want {
			t.Errorf("%s = %v, want %v", series, got, want)
		}
	}
	// Cumulative counters: the first snapshot (AcquireCount=7) is published as 7;
	// later identical snapshots add a zero delta.
	if got := sampleValue(t, m, "jufe_db_pool_acquires_total"); got != 7 {
		t.Errorf("jufe_db_pool_acquires_total = %v, want 7", got)
	}
	if got := sampleValue(t, m, "jufe_db_pool_acquire_duration_seconds_total"); got != 1.5 {
		t.Errorf("jufe_db_pool_acquire_duration_seconds_total = %v, want 1.5", got)
	}
	// River depth, including the explicit zero for a drained queue.
	if got := sampleValue(t, m, `jufe_river_queue_depth{queue="oj"}`); got != 4 {
		t.Errorf("queue_depth{oj} = %v, want 4", got)
	}
	if got := sampleValue(t, m, `jufe_river_queue_depth{queue="ops"}`); got != 0 {
		t.Errorf("queue_depth{ops} = %v, want 0", got)
	}

	// The loop must not keep sampling after it returned.
	after := poolCalls.Load()
	time.Sleep(15 * time.Millisecond)
	if calls := poolCalls.Load(); calls != after {
		t.Errorf("sampler sampled %d more time(s) after returning", calls-after)
	}
}

func TestSamplerRecoversFromRiverDepthErrors(t *testing.T) {
	m := New()
	var calls atomic.Int64
	sources := SampleSources{
		RiverQueueDepth: func(context.Context) (map[string]float64, error) {
			if calls.Add(1) == 1 {
				return nil, errors.New("river query failed")
			}
			return map[string]float64{"oj": 2}, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	// Materialise the series so the loop below can read it before the first
	// successful sample (a failed sample publishes nothing).
	m.SetRiverQueueDepth("oj", 0)
	go func() {
		m.RunSampler(ctx, time.Millisecond, nil, sources)
		close(done)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for sampleValue(t, m, `jufe_river_queue_depth{queue="oj"}`) != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("sampler stopped after the failing query (calls=%d)", calls.Load())
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	waitClosed(t, done, "sampler")
}

func TestSamplerWithNoSourcesStopsOnCancel(t *testing.T) {
	m := New()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.RunSampler(ctx, 0, nil, SampleSources{})
		close(done)
	}()
	cancel()
	waitClosed(t, done, "sampler")
}
