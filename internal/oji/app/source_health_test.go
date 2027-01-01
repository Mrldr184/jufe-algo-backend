package app_test

// 数据源新鲜度用例（《数据从哪里来》）：节流、周期探测、连续空窗口→stale、
// 探测失败→unknown 且脱敏、状态变化才 WARN 一次。

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

var sourceNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

type fakeSourceStore struct {
	mu      sync.Mutex
	rows    map[string]domain.SourceHealth
	writes  int
	readErr error
}

func newFakeSourceStore() *fakeSourceStore {
	return &fakeSourceStore{rows: map[string]domain.SourceHealth{}}
}

func (s *fakeSourceStore) GetSourceHealth(_ context.Context, platform string) (domain.SourceHealth, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readErr != nil {
		return domain.SourceHealth{}, false, s.readErr
	}
	row, ok := s.rows[platform]
	return row, ok, nil
}

func (s *fakeSourceStore) UpsertSourceHealth(_ context.Context, state domain.SourceHealth) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[state.Platform] = state
	s.writes++
	return nil
}

func (s *fakeSourceStore) ListSourceHealth(context.Context) ([]domain.SourceHealth, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.SourceHealth, 0, len(s.rows))
	for _, row := range s.rows {
		out = append(out, row)
	}
	return out, nil
}

type fakeProbe struct {
	calls  int
	newest time.Time
	rows   int
	err    error
}

func (p *fakeProbe) Platform() string { return "AtCoder" }

func (p *fakeProbe) ProbeNewestSince(_ context.Context, _ time.Time) (time.Time, int, error) {
	p.calls++
	return p.newest, p.rows, p.err
}

type warnCounter struct {
	mu     sync.Mutex
	embeds []string
}

func (h *warnCounter) Enabled(context.Context, slog.Level) bool { return true }

func (h *warnCounter) Handle(_ context.Context, record slog.Record) error {
	if record.Level != slog.LevelWarn {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.embeds = append(h.embeds, record.Message)
	return nil
}

func (h *warnCounter) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *warnCounter) WithGroup(string) slog.Handler      { return h }

func (h *warnCounter) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.embeds)
}

type sourceRig struct {
	service *app.SourceHealthService
	store   *fakeSourceStore
	probe   *fakeProbe
	clock   *mutableClock
	warns   *warnCounter
}

type mutableClock struct{ now time.Time }

func (c *mutableClock) Now() time.Time                  { return c.now }
func (c *mutableClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

func newSourceRig(t *testing.T, cfg domain.SourceHealthConfig, probes ...app.SourceProbe) *sourceRig {
	t.Helper()
	store, probe, warns := newFakeSourceStore(), &fakeProbe{}, &warnCounter{}
	clock := &mutableClock{now: sourceNow}
	if len(probes) == 0 {
		probes = []app.SourceProbe{probe}
	}
	service := app.NewSourceHealthService(store, app.NewSourceProbeRegistry(probes...), clock, slog.New(warns), cfg)
	return &sourceRig{service: service, store: store, probe: probe, clock: clock, warns: warns}
}

func (r *sourceRig) check(t *testing.T, platform string) domain.SourceHealth {
	t.Helper()
	reading, err := r.service.Check(context.Background(), platform)
	if err != nil {
		t.Fatalf("Check(%s): %v", platform, err)
	}
	return reading
}

func (r *sourceRig) stored(t *testing.T) domain.SourceHealth {
	t.Helper()
	row, ok, err := r.store.GetSourceHealth(context.Background(), "ATCODER")
	if err != nil || !ok {
		t.Fatalf("stored row missing: ok=%v err=%v", ok, err)
	}
	return row
}

func (r *sourceRig) wantWarns(t *testing.T, want int) {
	t.Helper()
	if got := r.warns.count(); got != want {
		t.Fatalf("WARN records = %d, want %d", got, want)
	}
}

func TestSourceHealthCheckProbesOncePerInterval(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.probe.newest = sourceNow.Add(-5 * time.Minute)
	rig.probe.rows = 40
	for i := 0; i < 5; i++ {
		if reading := rig.check(t, "ATCODER"); reading.Status != domain.SourceStatusOK {
			t.Fatalf("Check #%d status = %q, want ok", i, reading.Status)
		}
	}
	if rig.probe.calls != 1 || rig.store.writes != 1 {
		t.Fatalf("probe calls=%d writes=%d, want 1/1（同一 TTL 内只探一次）", rig.probe.calls, rig.store.writes)
	}
	rig.clock.now = sourceNow.Add(90 * time.Minute)
	rig.check(t, "ATCODER")
	if rig.probe.calls != 2 {
		t.Fatalf("probe calls = %d, want 2 after TTL", rig.probe.calls)
	}
}

func TestSourceHealthCheckMarksStaleAndWarnsOnce(t *testing.T) {
	rig := newSourceRig(t, domain.SourceHealthConfig{
		Window: 2 * time.Hour, LagThreshold: 6 * time.Hour, EmptyThreshold: 3, ProbeInterval: time.Minute,
	})
	for round := 0; round < 3; round++ {
		rig.clock.now = sourceNow.Add(time.Duration(round) * 2 * time.Minute)
		rig.check(t, "ATCODER")
	}
	row := rig.stored(t)
	if row.Status != domain.SourceStatusStale || row.ConsecutiveEmpty != 3 ||
		row.LastError == nil || !strings.Contains(*row.LastError, "空窗口") {
		t.Fatalf("stored row = %+v, want stale with empty-window error", row)
	}
	if rig.probe.calls != 3 {
		t.Fatalf("probe calls = %d, want 3", rig.probe.calls)
	}
	rig.wantWarns(t, 1)
	rig.clock.now = sourceNow.Add(10 * time.Minute)
	rig.check(t, "ATCODER")
	rig.wantWarns(t, 1)
}

// TestSourceHealthCheckFailureIsUnknownAndSanitized covers 探测失败 → unknown + 脱敏。
func TestSourceHealthCheckFailureIsUnknownAndSanitized(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.probe.err = errors.New("atcoder: probe http 403: <html>blocked by cloudflare</html>")
	reading := rig.check(t, "ATCODER")
	if reading.Status != domain.SourceStatusUnknown || reading.LastError == nil {
		t.Fatalf("reading = %+v, want unknown with last_error", reading)
	}
	for _, forbidden := range []string{"html", "403", "cloudflare", "atcoder:"} {
		if strings.Contains(strings.ToLower(*reading.LastError), forbidden) {
			t.Fatalf("last_error = %q leaks upstream detail %q", *reading.LastError, forbidden)
		}
	}
}

// TestSourceHealthCheckWithoutProbeStaysUnknown covers 未接线平台：不伪造 ok、不写库。
func TestSourceHealthCheckWithoutProbeStaysUnknown(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.service = app.NewSourceHealthService(rig.store, app.NewSourceProbeRegistry(), rig.clock,
		slog.New(rig.warns), domain.DefaultSourceHealthConfig())
	if reading := rig.check(t, "CODEFORCES"); reading.Status != domain.SourceStatusUnknown || rig.store.writes != 0 || rig.probe.calls != 0 {
		t.Fatalf("reading=%+v writes=%d probe=%d, want unknown/0/0", reading, rig.store.writes, rig.probe.calls)
	}
}

// TestSourceHealthRefreshEverySweepReachesStale: 无同步作业，只靠周期扫描三轮后 stale。
func TestSourceHealthRefreshEverySweepReachesStale(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	for round := 1; round <= 3; round++ {
		rig.clock.now = sourceNow.Add(time.Duration(round) * 10 * time.Minute)
		report, err := rig.service.Refresh(context.Background())
		if err != nil || report.Platforms != 1 || report.Probed != 1 || report.Empty != 1 || report.Failed != 0 {
			t.Fatalf("round %d report = %+v err=%v, want 1/1/1/0", round, report, err)
		}
		row := rig.stored(t)
		if row.CheckedAt == nil || !row.CheckedAt.Equal(rig.clock.now) {
			t.Fatalf("round %d checked_at = %v, want %v", round, row.CheckedAt, rig.clock.now)
		}
		if round < 3 && row.Status != domain.SourceStatusUnknown {
			t.Fatalf("round %d status = %q, want unknown", round, row.Status)
		}
	}
	if row := rig.stored(t); row.Status != domain.SourceStatusStale || row.ConsecutiveEmpty != 3 {
		t.Fatalf("stored row = %+v, want stale/3", row)
	}
	if rig.probe.calls != 3 {
		t.Fatalf("probe calls = %d, want 3", rig.probe.calls)
	}
	rig.wantWarns(t, 1)
}

func TestSourceHealthRefreshIgnoresJobThrottle(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	for round := 1; round <= 2; round++ {
		rig.clock.now = sourceNow.Add(time.Duration(round) * 10 * time.Minute)
		report, err := rig.service.Refresh(context.Background())
		if err != nil || report.Platforms != 1 || report.Probed != 1 || report.Empty != 1 {
			t.Fatalf("round %d report = %+v err=%v, want 1/1/1", round, report, err)
		}
		row := rig.stored(t)
		if row.ConsecutiveEmpty != round || row.CheckedAt == nil || !row.CheckedAt.Equal(rig.clock.now) {
			t.Fatalf("round %d row = %+v, want empty=%d and checked_at updated", round, row, round)
		}
	}
	if rig.probe.calls != 2 {
		t.Fatalf("probe calls = %d, want 2（不足 1h 也要探）", rig.probe.calls)
	}
}

func TestSourceHealthCheckStaysThrottledAfterSweep(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.clock.now = sourceNow
	if _, err := rig.service.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	rig.clock.now = sourceNow.Add(30 * time.Minute)
	reading := rig.check(t, "ATCODER")
	if rig.probe.calls != 1 || reading.CheckedAt == nil || !reading.CheckedAt.Equal(sourceNow) {
		t.Fatalf("probe=%d checked_at=%v, want 1/%v", rig.probe.calls, reading.CheckedAt, sourceNow)
	}
}

func TestSourceHealthRefreshWritesCheckedAtOnFailure(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.probe.err = context.DeadlineExceeded
	report, err := rig.service.Refresh(context.Background())
	if err != nil || report.Probed != 1 || report.Failed != 1 {
		t.Fatalf("report = %+v err=%v, want 1 probed / 1 failed", report, err)
	}
	row := rig.stored(t)
	if row.Status != domain.SourceStatusUnknown || row.CheckedAt == nil || !row.CheckedAt.Equal(sourceNow) ||
		row.ConsecutiveFailed != 1 || row.LastError == nil || !strings.Contains(*row.LastError, "超时") {
		t.Fatalf("row = %+v, want unknown with checked_at/failed/超时", row)
	}
	rig.wantWarns(t, 1)
}

func TestSourceHealthFirstProbeAlreadyStaleWarns(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.probe.newest = sourceNow.Add(-7 * time.Hour)
	rig.probe.rows = 4
	if reading := rig.check(t, "ATCODER"); reading.Status != domain.SourceStatusStale {
		t.Fatalf("status = %q, want stale", reading.Status)
	}
	rig.wantWarns(t, 1)
}

func TestRefreshSourcesWarnsWhenNothingIsWired(t *testing.T) {
	warns := &warnCounter{}
	pipeline := app.NewServerSync(app.ServerSyncDeps{Sources: &fakeSourceGate{}, Logger: slog.New(warns)})
	if err := pipeline.RefreshSources(context.Background()); err != nil {
		t.Fatalf("RefreshSources: %v", err)
	}
	if warns.count() != 1 || !strings.Contains(warns.embeds[0], "no upstream source is wired") {
		t.Fatalf("warns = %v, want one unwired-registry warning", warns.embeds)
	}
}

func TestSourceHealthSnapshotIsReadOnly(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.store.rows["ATCODER"] = domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusStale}
	readings, err := rig.service.Snapshot(context.Background())
	if err != nil || len(readings) != 1 || readings[0].Platform != "ATCODER" || readings[0].Status != domain.SourceStatusStale || rig.probe.calls != 0 {
		t.Fatalf("readings = %+v err=%v probe=%d, want stored stale row and no probe", readings, err, rig.probe.calls)
	}
	delete(rig.store.rows, "ATCODER")
	readings, err = rig.service.Snapshot(context.Background())
	if err != nil || len(readings) != 1 || readings[0].Status != domain.SourceStatusUnknown {
		t.Fatalf("readings = %+v err=%v, want one unknown entry", readings, err)
	}
}
