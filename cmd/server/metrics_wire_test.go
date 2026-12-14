package main

// Prometheus wiring tests (06 W1-B03, 《部署与运维》). The River job hook, the pgxpool
// snapshot mapping and the per-queue depth merge are pure functions, so they are
// covered without a live PostgreSQL or a running River client.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"jufe-algo/internal/platform/metrics"
)

// fakePoolStat is a hand-built pgxpool.Stat snapshot: *pgxpool.Stat has no public
// constructor, so the sampler reads through the pgxPoolStat interface instead.
type fakePoolStat struct {
	maxConns, totalConns, idleConns, acquiredConns, constructingConns    int32
	acquireCount, canceledAcquireCount, newConnsCount, emptyAcquireCount int64
	acquireDuration, emptyAcquireWait                                    time.Duration
}

func (s fakePoolStat) MaxConns() int32             { return s.maxConns }
func (s fakePoolStat) TotalConns() int32           { return s.totalConns }
func (s fakePoolStat) IdleConns() int32            { return s.idleConns }
func (s fakePoolStat) AcquiredConns() int32        { return s.acquiredConns }
func (s fakePoolStat) ConstructingConns() int32    { return s.constructingConns }
func (s fakePoolStat) AcquireCount() int64         { return s.acquireCount }
func (s fakePoolStat) CanceledAcquireCount() int64 { return s.canceledAcquireCount }
func (s fakePoolStat) NewConnsCount() int64        { return s.newConnsCount }
func (s fakePoolStat) EmptyAcquireCount() int64    { return s.emptyAcquireCount }
func (s fakePoolStat) AcquireDuration() time.Duration {
	return s.acquireDuration
}
func (s fakePoolStat) EmptyAcquireWaitTime() time.Duration { return s.emptyAcquireWait }

// TestDBPoolStatsMapping pins every field the sampler copies out of pgxpool.Stat.
func TestDBPoolStatsMapping(t *testing.T) {
	stat := fakePoolStat{
		maxConns: 10, totalConns: 4, idleConns: 2, acquiredConns: 2, constructingConns: 0,
		acquireCount: 12, canceledAcquireCount: 1, newConnsCount: 4, emptyAcquireCount: 3,
		acquireDuration: 250 * time.Millisecond, emptyAcquireWait: 40 * time.Millisecond,
	}
	want := metrics.DBPoolStats{
		MaxConns: 10, TotalConns: 4, IdleConns: 2, AcquiredConns: 2, ConstructingConns: 0,
		AcquireCount: 12, CanceledAcquireCount: 1, NewConnsCount: 4, EmptyAcquireCount: 3,
		AcquireDuration: 250 * time.Millisecond, EmptyAcquireWait: 40 * time.Millisecond,
	}
	if got := dbPoolStats(stat); got != want {
		t.Fatalf("dbPoolStats() = %+v, want %+v", got, want)
	}
	if got := dbPoolStats(nil); got != (metrics.DBPoolStats{}) {
		t.Fatalf("dbPoolStats(nil) = %+v, want zero snapshot", got)
	}
}

// TestMergeQueueDepthsZeroFillsDrainedQueues: a drained queue must fall back to 0
// instead of keeping its last non-zero gauge, and unknown queues are kept.
func TestMergeQueueDepthsZeroFillsDrainedQueues(t *testing.T) {
	configured := map[string]river.QueueConfig{"oj": {}, "reporting": {}}
	got := mergeQueueDepths(map[string]int64{"oj": 3, "default": 1}, configured)
	want := map[string]float64{"oj": 3, "reporting": 0, "default": 1}
	if len(got) != len(want) {
		t.Fatalf("mergeQueueDepths() = %v, want %v", got, want)
	}
	for queue, depth := range want {
		if got[queue] != depth {
			t.Fatalf("mergeQueueDepths()[%q] = %v, want %v (all: %v)", queue, got[queue], depth, got)
		}
	}
}

// TestRiverJobStateLabels pins the bounded state label: WorkEnd only sees the work
// result, so a nil error is "completed" and any error is "failed".
func TestRiverJobStateLabels(t *testing.T) {
	if got := riverJobState(nil); got != riverJobStateCompleted {
		t.Fatalf("riverJobState(nil) = %q, want %q", got, riverJobStateCompleted)
	}
	if got := riverJobState(errors.New("worker failed")); got != riverJobStateFailed {
		t.Fatalf("riverJobState(err) = %q, want %q", got, riverJobStateFailed)
	}
}

// TestRiverJobMetricsHookPublishesOutcomes covers the River hook end to end: it is
// a real rivertype.HookWorkEnd, it returns the work error unchanged, and both
// outcomes show up on jufe_river_jobs_total with queue/kind/state labels.
func TestRiverJobMetricsHookPublishesOutcomes(t *testing.T) {
	var _ rivertype.HookWorkEnd = (*riverJobMetricsHook)(nil)

	metricSet := metrics.New()
	hook := newRiverJobMetricsHook(metricSet)
	job := &rivertype.JobRow{Queue: "oj", Kind: "oji_sync"}

	if err := hook.WorkEnd(context.Background(), job, nil); err != nil {
		t.Fatalf("WorkEnd(completed) = %v, want nil", err)
	}
	boom := errors.New("worker failed")
	if err := hook.WorkEnd(context.Background(), job, boom); !errors.Is(err, boom) {
		t.Fatalf("WorkEnd(failed) = %v, want the original error (metrics must not change job outcomes)", err)
	}

	completed := scrapedSeries(t, metricSet,
		`jufe_river_jobs_total{kind="oji_sync",queue="oj",state="completed"}`)
	failed := scrapedSeries(t, metricSet,
		`jufe_river_jobs_total{kind="oji_sync",queue="oj",state="failed"}`)
	if completed != 1 || failed != 1 {
		t.Fatalf("completed = %v, failed = %v, want 1 each", completed, failed)
	}
}

// TestRiverMetricsHooksNilMetricSet: tests that do not exercise metrics must still
// be able to build the River client (no hooks, no nil dereference).
func TestRiverMetricsHooksNilMetricSet(t *testing.T) {
	if hooks := riverMetricsHooks(nil); hooks != nil {
		t.Fatalf("riverMetricsHooks(nil) = %v, want nil", hooks)
	}
	if hooks := riverMetricsHooks(metrics.New()); len(hooks) != 1 {
		t.Fatalf("riverMetricsHooks(metricSet) = %d hooks, want 1", len(hooks))
	}
}

// scrapedSeries returns the value of one exposition line, e.g.
// 'jufe_river_jobs_total{kind="oji_sync",queue="oj",state="completed"}'.
func scrapedSeries(t *testing.T, metricSet *metrics.Metrics, series string) float64 {
	t.Helper()
	rec := httptest.NewRecorder()
	metricSet.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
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
