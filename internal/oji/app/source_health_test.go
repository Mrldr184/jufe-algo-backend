package app_test

// 数据源新鲜度用例（08 §2.7-8）。
//
// 这里锁四件行为，而不是内部结构：
//   1. 节流：同一个 ProbeInterval 内只向上游探一次（外部请求频率不增加）；
//   2. 判定：连续空窗口达阈值 → stale，并落库（供后台健康接口读）；
//   3. 降级：探测失败 → unknown，last_error 只放固定文案（不落上游原文/HTML）；
//   4. 日志：只在状态真正变化时 WARN 一次，不刷屏。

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

// sourceNow is the fixed instant the use case clock reports.
var sourceNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// fakeSourceStore is an in-memory oj.source_health table.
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

// fakeProbe is one scripted upstream window.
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

// warnCounter counts WARN records (one per real status change expected).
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

func (h *warnCounter) WithGroup(string) slog.Handler { return h }

func (h *warnCounter) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.embeds)
}

// sourceRig bundles the use case and its fakes.
type sourceRig struct {
	service *app.SourceHealthService
	store   *fakeSourceStore
	probe   *fakeProbe
	clock   *mutableClock
	warns   *warnCounter
}

// mutableClock lets a test advance time between checks.
type mutableClock struct{ now time.Time }

func (c *mutableClock) Now() time.Time { return c.now }

func newSourceRig(t *testing.T, cfg domain.SourceHealthConfig, probes ...app.SourceProbe) *sourceRig {
	t.Helper()
	store := newFakeSourceStore()
	probe := &fakeProbe{}
	warns := &warnCounter{}
	clock := &mutableClock{now: sourceNow}
	if len(probes) == 0 {
		probes = []app.SourceProbe{probe}
	}
	service := app.NewSourceHealthService(store, app.NewSourceProbeRegistry(probes...), clock,
		slog.New(warns), cfg)
	return &sourceRig{service: service, store: store, probe: probe, clock: clock, warns: warns}
}

// TestSourceHealthCheckProbesOncePerInterval covers 外部请求频率：一个 TTL 只探一次。
func TestSourceHealthCheckProbesOncePerInterval(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.probe.newest = sourceNow.Add(-5 * time.Minute)
	rig.probe.rows = 40

	for i := 0; i < 5; i++ {
		reading, err := rig.service.Check(context.Background(), "ATCODER")
		if err != nil {
			t.Fatalf("Check #%d: %v", i, err)
		}
		if reading.Status != domain.SourceStatusOK {
			t.Fatalf("Check #%d status = %q, want ok", i, reading.Status)
		}
	}
	if rig.probe.calls != 1 {
		t.Fatalf("probe calls = %d, want 1（同一 TTL 内只探一次，不能按用户数放大）", rig.probe.calls)
	}
	if rig.store.writes != 1 {
		t.Fatalf("store writes = %d, want 1（缓存命中不重复落库）", rig.store.writes)
	}

	// 过了 TTL：恢复探测（停更恢复也要能被发现）。
	rig.clock.now = sourceNow.Add(90 * time.Minute)
	if _, err := rig.service.Check(context.Background(), "ATCODER"); err != nil {
		t.Fatalf("Check after TTL: %v", err)
	}
	if rig.probe.calls != 2 {
		t.Fatalf("probe calls = %d, want 2 after the interval elapsed", rig.probe.calls)
	}
}

// TestSourceHealthCheckMarksStaleAndWarnsOnce covers 连续空窗口 → stale + 落库 + 单次告警。
func TestSourceHealthCheckMarksStaleAndWarnsOnce(t *testing.T) {
	rig := newSourceRig(t, domain.SourceHealthConfig{
		Window: 2 * time.Hour, LagThreshold: 6 * time.Hour, EmptyThreshold: 3, ProbeInterval: time.Minute,
	})
	for round := 0; round < 3; round++ {
		rig.clock.now = sourceNow.Add(time.Duration(round) * 2 * time.Minute)
		if _, err := rig.service.Check(context.Background(), "ATCODER"); err != nil {
			t.Fatalf("Check round %d: %v", round, err)
		}
	}
	row, ok, err := rig.store.GetSourceHealth(context.Background(), "ATCODER")
	if err != nil || !ok {
		t.Fatalf("stored row = %v, ok=%v, err=%v", row, ok, err)
	}
	if row.Status != domain.SourceStatusStale || row.ConsecutiveEmpty != 3 {
		t.Fatalf("stored row = %+v, want stale with consecutive_empty=3", row)
	}
	if row.LastError == nil || !strings.Contains(*row.LastError, "空窗口") {
		t.Fatalf("last_error = %v, want the fixed empty-window message", row.LastError)
	}
	if rig.probe.calls != 3 {
		t.Fatalf("probe calls = %d, want 3（每轮一次）", rig.probe.calls)
	}
	if rig.warns.count() != 1 {
		t.Fatalf("WARN records = %d, want exactly 1（状态变化才告警）", rig.warns.count())
	}

	// 继续 stale：不再重复告警（不刷屏）。
	rig.clock.now = sourceNow.Add(10 * time.Minute)
	if _, err := rig.service.Check(context.Background(), "ATCODER"); err != nil {
		t.Fatalf("Check while stale: %v", err)
	}
	if rig.warns.count() != 1 {
		t.Fatalf("WARN records = %d, want still 1（同一状态不重复告警）", rig.warns.count())
	}
}

// TestSourceHealthCheckFailureIsUnknownAndSanitized covers 探测失败 → unknown + 脱敏。
func TestSourceHealthCheckFailureIsUnknownAndSanitized(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.probe.err = errors.New("atcoder: probe http 403: <html>blocked by cloudflare</html>")

	reading, err := rig.service.Check(context.Background(), "ATCODER")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if reading.Status != domain.SourceStatusUnknown {
		t.Fatalf("status = %q, want unknown（探不懂不等于停更）", reading.Status)
	}
	if reading.LastError == nil {
		t.Fatal("last_error must record the failure reason")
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
	rig.service = app.NewSourceHealthService(rig.store, app.NewSourceProbeRegistry(),
		rig.clock, slog.New(rig.warns), domain.DefaultSourceHealthConfig())

	reading, err := rig.service.Check(context.Background(), "CODEFORCES")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if reading.Status != domain.SourceStatusUnknown {
		t.Fatalf("status = %q, want unknown（该平台没有探测接线）", reading.Status)
	}
	if rig.store.writes != 0 || rig.probe.calls != 0 {
		t.Fatalf("writes=%d probeCalls=%d, want 0/0", rig.store.writes, rig.probe.calls)
	}
}

// TestSourceHealthSnapshotIsReadOnly covers 读接口：只读存库状态，不在请求路径探测。
func TestSourceHealthSnapshotIsReadOnly(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.store.rows["ATCODER"] = domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusStale}

	readings, err := rig.service.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(readings) != 1 || readings[0].Platform != "ATCODER" || readings[0].Status != domain.SourceStatusStale {
		t.Fatalf("readings = %+v, want the stored stale row", readings)
	}
	if rig.probe.calls != 0 {
		t.Fatalf("probe calls = %d, want 0（健康接口不触发上游请求）", rig.probe.calls)
	}

	// 未落库的接线平台按 unknown 返回，不冒充 ok。
	delete(rig.store.rows, "ATCODER")
	readings, err = rig.service.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(readings) != 1 || readings[0].Status != domain.SourceStatusUnknown {
		t.Fatalf("readings = %+v, want one unknown entry", readings)
	}
}
