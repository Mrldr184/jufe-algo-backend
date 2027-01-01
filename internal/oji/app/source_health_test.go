package app_test

// 数据源新鲜度用例（《数据从哪里来》）。
//
// 这里锁五件行为，而不是内部结构：
//   1. 节流：同一个 ProbeInterval 内只向上游探一次（外部请求频率不增加）；
//   2. 周期：每轮扫描都推一轮探测并刷新 checked_at（不依赖有没有同步作业）；
//   3. 判定：连续空窗口达阈值 → stale，并落库（供后台健康接口读）；
//   4. 降级：探测失败 → unknown 且落库 checked_at/last_error，文案固定（不落上游原文/HTML）；
//   5. 日志：只在状态真正变化时 WARN 一次，不刷屏。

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

func (c *mutableClock) Now() time.Time                  { return c.now }
func (c *mutableClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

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

// TestSourceHealthRefreshEverySweepReachesStale covers 线上事故口径：探测跟着扫描跑。
// 没有任何同步作业，只靠周期扫描轮询空窗口，三轮后必须升级成 stale。
func TestSourceHealthRefreshEverySweepReachesStale(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	for round := 1; round <= 3; round++ {
		// 三轮都落在同一个 TTL 内：既证明扫描不节流，也证明空窗口照常升级 stale。
		rig.clock.now = sourceNow.Add(time.Duration(round) * 10 * time.Minute)
		report, err := rig.service.Refresh(context.Background())
		if err != nil {
			t.Fatalf("Refresh round %d: %v", round, err)
		}
		if report.Platforms != 1 || report.Probed != 1 || report.Empty != 1 || report.Failed != 0 {
			t.Fatalf("round %d report = %+v, want 1 platform / 1 probed / 1 empty", round, report)
		}
		row, ok, err := rig.store.GetSourceHealth(context.Background(), "ATCODER")
		if err != nil || !ok {
			t.Fatalf("round %d: stored row missing (ok=%v err=%v)", round, ok, err)
		}
		if row.CheckedAt == nil || !row.CheckedAt.Equal(rig.clock.now) {
			t.Fatalf("round %d: checked_at = %v, want %v（每轮扫描都要刷新）", round, row.CheckedAt, rig.clock.now)
		}
		if round < 3 && row.Status != domain.SourceStatusUnknown {
			t.Fatalf("round %d: status = %q, want unknown（未达阈值）", round, row.Status)
		}
	}
	row, _, _ := rig.store.GetSourceHealth(context.Background(), "ATCODER")
	if row.Status != domain.SourceStatusStale || row.ConsecutiveEmpty != 3 {
		t.Fatalf("stored row = %+v, want stale after 3 empty sweeps", row)
	}
	if rig.probe.calls != 3 {
		t.Fatalf("probe calls = %d, want 1 per sweep", rig.probe.calls)
	}
	if rig.warns.count() != 1 {
		t.Fatalf("WARN records = %d, want exactly 1（unknown→stale 只告警一次）", rig.warns.count())
	}
}

// TestSourceHealthRefreshIgnoresJobThrottle covers 扫描轮不受作业节流钳制：即使距上次探测
// 不足 1h 也必须真的探一次并刷新 checked_at、递增连续空计数——否则心跳会退化成 2h。
func TestSourceHealthRefreshIgnoresJobThrottle(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	for round := 1; round <= 2; round++ {
		rig.clock.now = sourceNow.Add(time.Duration(round) * 10 * time.Minute)
		report, err := rig.service.Refresh(context.Background())
		if err != nil {
			t.Fatalf("Refresh round %d: %v", round, err)
		}
		if report.Platforms != 1 || report.Probed != 1 || report.Empty != 1 {
			t.Fatalf("round %d report = %+v, want 1 platform / 1 probed / 1 empty", round, report)
		}
		row, ok, err := rig.store.GetSourceHealth(context.Background(), "ATCODER")
		if err != nil || !ok {
			t.Fatalf("round %d: stored row missing (ok=%v err=%v)", round, ok, err)
		}
		if row.ConsecutiveEmpty != round {
			t.Fatalf("round %d: consecutive_empty = %d, want %d（扫描轮必须累积）", round, row.ConsecutiveEmpty, round)
		}
		if row.CheckedAt == nil || !row.CheckedAt.Equal(rig.clock.now) {
			t.Fatalf("round %d: checked_at = %v, want %v", round, row.CheckedAt, rig.clock.now)
		}
	}
	if rig.probe.calls != 2 {
		t.Fatalf("probe calls = %d, want 1 per sweep（不足 1h 也要探）", rig.probe.calls)
	}
}

// TestSourceHealthCheckStaysThrottledAfterSweep covers 作业路径仍守 1h 节流：
// 扫描刚写过 checked_at 时，紧接着的作业探测不再打上游。
func TestSourceHealthCheckStaysThrottledAfterSweep(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.clock.now = sourceNow
	if _, err := rig.service.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	rig.clock.now = sourceNow.Add(30 * time.Minute)
	reading, err := rig.service.Check(context.Background(), "ATCODER")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if rig.probe.calls != 1 {
		t.Fatalf("probe calls = %d, want 1（作业探测命中扫描写下的缓存）", rig.probe.calls)
	}
	if reading.CheckedAt == nil || !reading.CheckedAt.Equal(sourceNow) {
		t.Fatalf("checked_at = %v, want the sweep's write %v", reading.CheckedAt, sourceNow)
	}
}

// TestSourceHealthRefreshWritesCheckedAtOnFailure covers 失败路径：状态保持 unknown，
// 但 checked_at 与 last_error（固定文案）必须落库，日志里能看出「跑了但失败」。
func TestSourceHealthRefreshWritesCheckedAtOnFailure(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.probe.err = context.DeadlineExceeded

	report, err := rig.service.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v（探测失败不是基础设施错误）", err)
	}
	if report.Probed != 1 || report.Failed != 1 {
		t.Fatalf("report = %+v, want 1 probed / 1 failed", report)
	}
	row, ok, err := rig.store.GetSourceHealth(context.Background(), "ATCODER")
	if err != nil || !ok {
		t.Fatalf("failure path must still persist a row (ok=%v err=%v)", ok, err)
	}
	if row.Status != domain.SourceStatusUnknown {
		t.Fatalf("status = %q, want unknown（探不懂不等于停更）", row.Status)
	}
	if row.CheckedAt == nil || !row.CheckedAt.Equal(sourceNow) {
		t.Fatalf("checked_at = %v, want %v（失败也刷新）", row.CheckedAt, sourceNow)
	}
	if row.ConsecutiveFailed != 1 {
		t.Fatalf("consecutive_failed = %d, want 1", row.ConsecutiveFailed)
	}
	if row.LastError == nil || !strings.Contains(*row.LastError, "超时") {
		t.Fatalf("last_error = %v, want the fixed timeout message", row.LastError)
	}
	if rig.warns.count() != 1 {
		t.Fatalf("WARN records = %d, want 1「跑了但失败」", rig.warns.count())
	}
}

// TestSourceHealthFirstProbeAlreadyStaleWarns covers 首次探测就滞后：也要告警，
// 否则「第一次落库就是 stale」这件事没人知道。
func TestSourceHealthFirstProbeAlreadyStaleWarns(t *testing.T) {
	rig := newSourceRig(t, domain.DefaultSourceHealthConfig())
	rig.probe.newest = sourceNow.Add(-7 * time.Hour)
	rig.probe.rows = 4

	reading, err := rig.service.Check(context.Background(), "ATCODER")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if reading.Status != domain.SourceStatusStale {
		t.Fatalf("status = %q, want stale（最新数据滞后超阈值）", reading.Status)
	}
	if rig.warns.count() != 1 {
		t.Fatalf("WARN records = %d, want 1（首写即停更要告警）", rig.warns.count())
	}
}

// TestRefreshSourcesWarnsWhenNothingIsWired covers 闸门静默失效：注册表为空（没有任何探测
// 接线）时不能只记一行 platforms=0。
func TestRefreshSourcesWarnsWhenNothingIsWired(t *testing.T) {
	warns := &warnCounter{}
	pipeline := app.NewServerSync(app.ServerSyncDeps{
		Sources: &fakeSourceGate{},
		Logger:  slog.New(warns),
	})

	if err := pipeline.RefreshSources(context.Background()); err != nil {
		t.Fatalf("RefreshSources: %v", err)
	}
	if warns.count() != 1 {
		t.Fatalf("WARN records = %d, want exactly 1", warns.count())
	}
	if !strings.Contains(warns.embeds[0], "no upstream source is wired") {
		t.Fatalf("WARN = %q, want the unwired-registry message", warns.embeds[0])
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
