package domain

// 上游数据源新鲜度（08 §2.7-8）。
//
// 「同步成功」只说明我们的抓取链路跑通了，不说明上游还有新数据：第三方镜像停更时
// 抓取照样返回 200 + 空页，断点不动，oj.sync_states.last_success_at 却照写，页面于是
// 显示「上次同步 刚刚」——用户以为同步正常，实际上游已停更。这里把「上游本身是否
// 还在更新」独立成一条状态，由同步管线每轮抓取前判定；判定为 stale 时本轮按失败
// 处理，不再写成功时间（08 §2.7-8）。
//
// 本文件是纯规则：不碰网络、不碰数据库、不读时钟（now 由调用方传入）。

import (
	"fmt"
	"time"
)

// SourceStatus 是上游数据源的新鲜度（oj.source_health.status）。
//
// 取值与 health 接口的 status 同一套词表（ok/degraded/down 家族），不另造翻译层。
type SourceStatus string

const (
	// SourceStatusUnknown：还没有可用观测（首次探测之前，或最近一次探测失败）。
	SourceStatusUnknown SourceStatus = "unknown"
	// SourceStatusOK：上游仍在更新，且最新数据没有超过滞后阈值。
	SourceStatusOK SourceStatus = "ok"
	// SourceStatusStale：上游停更（连续空窗口达阈值，或最新数据滞后超阈值）。
	SourceStatusStale SourceStatus = "stale"
)

// 固定的对外文案：只放本仓编译期字符串，绝不放上游响应体/HTML/用户名/token
// （08 §2.7-5 的脱敏要求；last_error 会给后台页面看，也会进日志）。
const (
	sourceMessageStaleEmpty = "上游连续 %d 次返回空窗口，数据源疑似停更。"
	sourceMessageStaleLag   = "上游最新数据滞后超过阈值，数据源疑似停更。"
	sourceMessageStaleProbe = "上游探测连续 %d 次失败，数据源疑似停更。"
	// 停更理由后面必须能看出「上次有数据」是什么时候：空窗口/失败都不产生可用的
	// 上游时间，只能引用上一次真实观测。
	sourceClauseLastData = "上次有数据：%s。"
	sourceClauseNoData   = "至今未观测到上游数据。"
)

// SourceHealthConfig 是闸门的阈值与节奏；零值经 Normalize 补默认值。
type SourceHealthConfig struct {
	// Window：探测窗口，向上游要「now-Window 之后」的全局数据。
	Window time.Duration
	// LagThreshold：上游最新数据比 now 旧超过它就判 stale。
	LagThreshold time.Duration
	// EmptyThreshold：连续空窗口达到它就判 stale。
	EmptyThreshold int
	// FailureThreshold：连续探测失败达到它就判 stale（探测成功即清零）。
	// 「一直探不通」与「探通了但没数据」都是停更的证据，但失败本身只记 unknown，
	// 要连续失败到阈值才升级——单次超时不能把同步停掉。
	FailureThreshold int
	// ProbeInterval：同一平台两次探测的最小间隔（外部请求频率上限）。
	// 0/负值按默认 1h 处理：忘了配置不能变成「每个作业探一次」。
	ProbeInterval time.Duration
}

// DefaultSourceHealthConfig 是生产默认值：2h 窗口 / 6h 滞后 / 连续 3 次空或失败 / 1h 探测间隔。
//
// 6h 对齐同步周期（SyncDueWindow），1h 保证「每轮或每小时最多一次探测」；
// 周期扫描每小时一轮，因此接线的平台每 1~2h 必定被探一次（见 app.SourceHealthService.Refresh）。
func DefaultSourceHealthConfig() SourceHealthConfig {
	return SourceHealthConfig{
		Window:           2 * time.Hour,
		LagThreshold:     6 * time.Hour,
		EmptyThreshold:   3,
		FailureThreshold: 3,
		ProbeInterval:    time.Hour,
	}
}

// Normalize replaces unset fields with the defaults (ProbeInterval 0 keeps "always probe").
func (c SourceHealthConfig) Normalize() SourceHealthConfig {
	defaults := DefaultSourceHealthConfig()
	if c.Window <= 0 {
		c.Window = defaults.Window
	}
	if c.LagThreshold <= 0 {
		c.LagThreshold = defaults.LagThreshold
	}
	if c.EmptyThreshold < 1 {
		c.EmptyThreshold = defaults.EmptyThreshold
	}
	if c.FailureThreshold < 1 {
		c.FailureThreshold = defaults.FailureThreshold
	}
	if c.ProbeInterval <= 0 {
		c.ProbeInterval = defaults.ProbeInterval
	}
	return c
}

// SourceHealth 是一行 oj.source_health（平台级，不是用户级）。
type SourceHealth struct {
	Platform string
	Status   SourceStatus
	// LastUpstreamAt 是上游全局最新数据的时间；nil = 还从未确认过。
	LastUpstreamAt *time.Time
	// CheckedAt 是最近一次成功落库的探测时间（缓存判据）。
	CheckedAt *time.Time
	// ConsecutiveEmpty 是连续空窗口次数（观测到数据即清零）。
	ConsecutiveEmpty int
	// ConsecutiveFailed 是连续探测失败次数（探通一次即清零）。
	ConsecutiveFailed int
	// LastError 是最近一次探测失败或停更判定的固定文案；nil = 无异常。
	LastError *string
}

// Stale reports whether the source is known to be stale.
func (s SourceHealth) Stale() bool { return s.Status == SourceStatusStale }

// ProbeDue reports whether the cached row is old enough to probe upstream again.
// 未探测过（CheckedAt nil）永远算到期，否则按 ProbeInterval 节流。
func (s SourceHealth) ProbeDue(now time.Time, cfg SourceHealthConfig) bool {
	cfg = cfg.Normalize()
	if s.CheckedAt == nil {
		return true
	}
	return now.Sub(*s.CheckedAt) >= cfg.ProbeInterval
}

// SourceObservation 是一轮探测的观测值。
//
// Failure 是脱敏后的失败原因（调用方把上游错误翻译成本仓固定文案），非空即本轮探测失败。
type SourceObservation struct {
	// Newest 是窗口内最新的上游数据时间；零值 = 窗口为空。
	Newest time.Time
	// Rows 是本轮窗口返回的行数（0 且 Newest 零值 = 空窗口）。
	Rows int
	// Failure 是本轮探测的失败原因；空 = 探测成功。
	Failure string
}

// EvaluateSourceHealth folds one observation into the next stored state.
//
// 判定顺序（08 §2.7-8）：探测失败 → unknown（保留上次时间与连续空计数），连续失败达阈值
// 才升 stale；空窗口 → 连续空 +1，达阈值或既有最新数据滞后超阈值即 stale；
// 有数据 → 清零两个连续计数，最新数据滞后超阈值即 stale，否则 ok。
// **任何路径都写 checked_at**：那是「探测有没有在跑」的唯一证据，失败也必须刷新。
func EvaluateSourceHealth(prev SourceHealth, obs SourceObservation, now time.Time, cfg SourceHealthConfig) SourceHealth {
	cfg = cfg.Normalize()
	checkedAt := now.UTC()
	next := prev
	next.CheckedAt = &checkedAt
	if obs.Failure != "" {
		return evaluateProbeFailure(prev, next, obs, cfg)
	}
	// 探通了（不管有没有数据）：失败计数清零。
	next.ConsecutiveFailed = 0
	if obs.Rows <= 0 || obs.Newest.IsZero() {
		return evaluateEmptyWindow(prev, next, checkedAt, cfg)
	}
	return evaluateObserved(next, obs, checkedAt, cfg)
}

// evaluateProbeFailure handles a probe that never reached the source (timeout /
// non-200 / unparsable body).
func evaluateProbeFailure(prev, next SourceHealth, obs SourceObservation, cfg SourceHealthConfig) SourceHealth {
	next.ConsecutiveFailed = prev.ConsecutiveFailed + 1
	if next.ConsecutiveFailed < cfg.FailureThreshold {
		// 单次探不懂不等于停更：状态保持 unknown，同步照常抓，失败原因先落库。
		next.Status = SourceStatusUnknown
		next.LastError = messagePtr(obs.Failure)
		return next
	}
	next.Status = SourceStatusStale
	next.LastError = messagePtr(fmt.Sprintf(sourceMessageStaleProbe, next.ConsecutiveFailed) +
		lastDataClause(next.LastUpstreamAt))
	return next
}

// evaluateEmptyWindow handles a probe that reached the source but saw no rows.
func evaluateEmptyWindow(prev, next SourceHealth, now time.Time, cfg SourceHealthConfig) SourceHealth {
	next.ConsecutiveEmpty = prev.ConsecutiveEmpty + 1
	// 空窗口不推进「上游最新数据时间」：那个时间只能由真实观测写入。
	switch {
	case next.ConsecutiveEmpty >= cfg.EmptyThreshold:
		next.Status = SourceStatusStale
		next.LastError = messagePtr(fmt.Sprintf(sourceMessageStaleEmpty, next.ConsecutiveEmpty) +
			lastDataClause(next.LastUpstreamAt))
	case next.LastUpstreamAt != nil && now.Sub(*next.LastUpstreamAt) > cfg.LagThreshold:
		next.Status = SourceStatusStale
		next.LastError = messagePtr(sourceMessageStaleLag + lastDataClause(next.LastUpstreamAt))
	case next.LastUpstreamAt != nil:
		// 阈值内还有空窗口是正常的（上游可能确实没人提交）：保持 ok。
		next.Status = SourceStatusOK
		next.LastError = nil
	default:
		// 一次都没观测到数据：不能冒充 ok。
		next.Status = SourceStatusUnknown
		next.LastError = nil
	}
	return next
}

// evaluateObserved handles a probe that saw real rows in the window.
func evaluateObserved(next SourceHealth, obs SourceObservation, now time.Time, cfg SourceHealthConfig) SourceHealth {
	newest := obs.Newest.UTC()
	next.ConsecutiveEmpty = 0
	next.LastUpstreamAt = &newest
	if now.Sub(newest) > cfg.LagThreshold {
		next.Status = SourceStatusStale
		next.LastError = messagePtr(sourceMessageStaleLag + lastDataClause(next.LastUpstreamAt))
		return next
	}
	next.Status = SourceStatusOK
	next.LastError = nil
	return next
}

// lastDataClause appends 「上次有数据：<ts>」 to every staleness reason. A stale source
// must say since when it has been silent; nil means nothing was ever observed.
func lastDataClause(last *time.Time) string {
	if last == nil {
		return sourceClauseNoData
	}
	return fmt.Sprintf(sourceClauseLastData, last.UTC().Format(time.RFC3339))
}

// messagePtr pins one compiled message for storage.
func messagePtr(text string) *string { return &text }
