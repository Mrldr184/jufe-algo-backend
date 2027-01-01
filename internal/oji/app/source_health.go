package app

// 数据源新鲜度编排（《数据从哪里来》）。
//
// 两条入口共用同一段「节流 → 探测 → 折叠 → 落库 → 日志」：
//
//   · Check：同步管线抓取前问一句「上游还在更新吗」。命中缓存直接返回存库状态，
//     到期才探一次；探测失败只记 unknown，闸门不把整条同步链路拖死。
//   · Refresh：周期扫描（每小时）把所有接线平台推一轮，与「有没有到期账号」无关。
//     闸门失效的事故就是只有作业触发才探：一次「成功但 0 条」的抓取会把账号从到期
//     集合里挪走 6h，探测于是从每小时退化成每 6h，连续空计数永远走不到阈值。
//
// **进程内串行**：多个用户作业同轮并发时只有一个真的发请求，其余读到刚写入的
// checked_at 直接命中缓存——外部请求频率 = 每平台每 ProbeInterval 一次。
//
// Snapshot：只读存库状态，绝不在请求路径上探测（后台健康接口要快、要能离线）。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"jufe-algo/internal/oji/internal/domain"

	"jufe-algo/internal/platform/clock"
)

// SourceRefreshReport 是一轮周期探测的计数：日志里要能区分「没跑」与「跑了但空/失败」。
type SourceRefreshReport struct {
	// Platforms is how many wired platforms the sweep visited.
	Platforms int
	// Probed is how many upstream requests it really sent（其余命中节流）.
	Probed int
	// Observed counts probes that returned rows in the window.
	Observed int
	// Empty counts probes that reached the source but saw an empty window.
	Empty int
	// Failed counts probes that failed（超时 / 非 200 / 解析失败）.
	Failed int
	// Stale is how many platforms are stale after the sweep.
	Stale int
}

// SourceHealthService is the freshness use case for every server-scraped platform.
type SourceHealthService struct {
	store  SourceHealthStore
	probes SourceProbeRegistry
	clock  clock.Clock
	logger *slog.Logger
	config domain.SourceHealthConfig
	// mu serializes in-process probes so one sync round cannot fan out N upstream calls.
	mu sync.Mutex
}

// NewSourceHealthService builds the use case; a nil logger falls back to the default.
func NewSourceHealthService(store SourceHealthStore, probes SourceProbeRegistry, clk clock.Clock,
	logger *slog.Logger, config domain.SourceHealthConfig) *SourceHealthService {
	if logger == nil {
		logger = slog.Default()
	}
	return &SourceHealthService{store: store, probes: probes, clock: clk, logger: logger,
		config: config.Normalize()}
}

// Check returns the platform's freshness, probing upstream at most once per interval.
//
// 探测失败不返回业务错误（状态记 unknown 后继续同步）；只有状态读写失败才返回 error，
// 由调用方决定降级——闸门是附加保护，不能把整条同步链路拖死。
func (s *SourceHealthService) Check(ctx context.Context, platform string) (domain.SourceHealth, error) {
	row, _, _, err := s.check(ctx, platform, false)
	return row, err
}

// Refresh probes every wired platform,独立于任何作业与用户，且**不受作业节流钳制**。
//
// 扫描是心跳：它每轮都必须真的问一次上游，checked_at 才会刷新、连续计数才会累积。
// 若沿用作业那条 1h 节流，扫描周期也是 1h，只要上一轮（作业或扫描）的探测时刻比本轮
// 调度时刻晚几秒，整轮就被跳过，节拍退化成 2h——线上事故正是这样发生的。
// 代价可忽略：扫描写下的 checked_at 会把紧接着的作业探测自然节流掉，请求率仍≈1/h/平台。
// 返回的计数只用于日志与断言；单个平台读写失败不阻塞其它平台（join 后返回给 River）。
func (s *SourceHealthService) Refresh(ctx context.Context) (SourceRefreshReport, error) {
	report := SourceRefreshReport{}
	var failures []error
	for _, platform := range s.probes.Platforms() {
		report.Platforms++
		row, probed, obs, err := s.check(ctx, platform, true)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if row.Stale() {
			report.Stale++
		}
		if !probed {
			continue // 节流命中：本轮没有发出上游请求
		}
		report.Probed++
		switch {
		case obs.Failure != "":
			report.Failed++
		case obs.Rows <= 0 || obs.Newest.IsZero():
			report.Empty++
		default:
			report.Observed++
		}
	}
	return report, errors.Join(failures...)
}

// check is the single probe path: one read-modify-write of one platform row.
//
// force=false 走作业路径：命中 ProbeInterval 缓存直接返回（用户数/作业数不放大请求）；
// force=true 走扫描路径：心跳必须每轮落库，不看上一轮是不是刚探过。
// probed reports whether this call really sent an upstream request.
func (s *SourceHealthService) check(ctx context.Context, platform string, force bool) (domain.SourceHealth,
	bool, domain.SourceObservation, error) {
	code := strings.ToUpper(strings.TrimSpace(platform))
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed, err := s.store.GetSourceHealth(ctx, code)
	if err != nil {
		return domain.SourceHealth{Platform: code, Status: domain.SourceStatusUnknown}, false,
			domain.SourceObservation{}, fmt.Errorf("oji: read source health %s: %w", code, err)
	}
	prev.Platform = code
	if !existed {
		// 表里没有这一行：状态就是 unknown，不是零值 ""。
		prev.Status = domain.SourceStatusUnknown
	}
	now := s.clock.Now().UTC()
	if !force && !prev.ProbeDue(now, s.config) {
		// 「没跑」之一：节流未到期（上一轮探测还在间隔内）。
		s.logger.DebugContext(ctx, "oji: source probe not due", "platform", code,
			"checked_at", logInstant(prev.CheckedAt))
		return prev, false, domain.SourceObservation{}, nil
	}
	probe, ok := s.probes.Lookup(code)
	if !ok {
		// 「没跑」之二：该平台没有接线匿名全局窗口（洛谷/QOJ 只走插件；CF/牛客/力扣无全局口）。
		s.logger.DebugContext(ctx, "oji: source probe not wired", "platform", code)
		return prev, false, domain.SourceObservation{}, nil // 状态保持 unknown，不伪造 ok
	}
	obs, probeErr := s.observe(ctx, probe, now)
	next := domain.EvaluateSourceHealth(prev, obs, now, s.config)
	if err := s.store.UpsertSourceHealth(ctx, next); err != nil {
		return next, true, obs, fmt.Errorf("oji: write source health %s: %w", code, err)
	}
	s.logProbe(ctx, next, obs, probeErr)
	s.logTransition(ctx, prev, existed, next)
	return next, true, obs, nil
}

// Snapshot returns one reading per wired platform (unknown before the first probe).
func (s *SourceHealthService) Snapshot(ctx context.Context) ([]domain.SourceHealth, error) {
	stored, err := s.store.ListSourceHealth(ctx)
	if err != nil {
		return nil, fmt.Errorf("oji: list source health: %w", err)
	}
	byPlatform := make(map[string]domain.SourceHealth, len(stored))
	for _, row := range stored {
		byPlatform[row.Platform] = row
	}
	out := make([]domain.SourceHealth, 0, len(s.probes))
	for _, platform := range s.probes.Platforms() {
		row, ok := byPlatform[platform]
		if !ok {
			row = domain.SourceHealth{Platform: platform, Status: domain.SourceStatusUnknown}
		}
		out = append(out, row)
	}
	return out, nil
}

// observe runs one upstream probe and translates its error into a sanitized observation.
//
// 原始错误单独返回：它只进日志（定位用），落库与接口只放固定文案（《数据从哪里来》）。
func (s *SourceHealthService) observe(ctx context.Context, probe SourceProbe,
	now time.Time) (domain.SourceObservation, error) {
	newest, rows, err := probe.ProbeNewestSince(ctx, now.Add(-s.config.Window))
	if err != nil {
		return domain.SourceObservation{Failure: sourceProbeFailure(err)}, err
	}
	return domain.SourceObservation{Newest: newest, Rows: rows}, nil
}

// logProbe records one finished probe. 三条线互不混淆：有数据 / 空窗口 / 失败；
// 没探测的两种在 check 里记 Debug，所以「日志里没有 probe 行」= 探测没跑。
func (s *SourceHealthService) logProbe(ctx context.Context, next domain.SourceHealth,
	obs domain.SourceObservation, probeErr error) {
	attrs := []any{"platform", next.Platform, "status", string(next.Status),
		"rows", obs.Rows, "consecutive_empty", next.ConsecutiveEmpty,
		"consecutive_failed", next.ConsecutiveFailed, "checked_at", logInstant(next.CheckedAt)}
	switch {
	case probeErr != nil:
		s.logger.WarnContext(ctx, "oji: source probe failed", append(attrs, "error", probeErr)...)
	case obs.Rows <= 0 || obs.Newest.IsZero():
		s.logger.InfoContext(ctx, "oji: source probe saw an empty window", attrs...)
	default:
		s.logger.DebugContext(ctx, "oji: source probe saw data",
			append(attrs, "last_upstream_at", logInstant(&obs.Newest))...)
	}
}

// logTransition WARNs once per real status change（首写不算变化，但首写就是 stale 必须告警）。
func (s *SourceHealthService) logTransition(ctx context.Context, prev domain.SourceHealth,
	existed bool, next domain.SourceHealth) {
	changed := existed && prev.Status != next.Status
	firstStale := !existed && next.Status == domain.SourceStatusStale
	if !changed && !firstStale {
		return
	}
	attrs := []any{"platform", next.Platform, "from", string(prev.Status), "to", string(next.Status),
		"reason", logReason(next.LastError), "last_upstream_at", logInstant(next.LastUpstreamAt),
		"consecutive_empty", next.ConsecutiveEmpty, "consecutive_failed", next.ConsecutiveFailed}
	if next.Status == domain.SourceStatusStale {
		s.logger.WarnContext(ctx, "oji: upstream data source is stale", attrs...)
		return
	}
	s.logger.WarnContext(ctx, "oji: upstream data source recovered", attrs...)
}

// logInstant renders an optional instant for logs (nil = 从未观测到）。
func logInstant(at *time.Time) string {
	if at == nil {
		return "never"
	}
	return at.UTC().Format(time.RFC3339)
}

// logReason renders the stored reason for logs (nil = 无异常）。
func logReason(reason *string) string {
	if reason == nil {
		return "none"
	}
	return *reason
}

// sourceProbeFailure maps a probe error onto a fixed, sanitized message.
func sourceProbeFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "上游探测超时。"
	case errors.Is(err, context.Canceled):
		return "上游探测被取消。"
	default:
		return "上游探测失败。"
	}
}
