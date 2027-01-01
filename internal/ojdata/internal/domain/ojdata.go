package domain

import (
	"strings"
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojkit"
	"jufe-algo/internal/platform/problem"
)

// OJD pure rules: platform/verdict normalization, Asia/Shanghai calendar windows,
// LeetCode capability rules, GREATEST aggregation semantics and heatmap folding.
//
// Design sources: 《统计怎么算》 (metrics catalog), 《数据长什么样》 (ojdata tables/checks),
// ADR-018 (canonical keys are normalized at the ingest boundary). No IO here.

// Shanghai is the business time zone. China has had no DST since 1991, so a
// fixed +08:00 zone is exact and avoids a global location cache (no package
// state, 《测试怎么做》). Never use time.Local: servers may run anywhere.
var Shanghai = time.FixedZone("Asia/Shanghai", 8*60*60)

// Platforms is the stable platform order used by the per-platform response (from ojcatalog).
func Platforms() []ojkit.Platform {
	specs := ojcatalog.All()
	out := make([]ojkit.Platform, 0, len(specs))
	for _, spec := range specs {
		out = append(out, spec.Legacy)
	}
	return out
}

// DBPlatform maps an ojkit platform to the stored enum (UPPER_SNAKE, 《数据长什么样》).
func DBPlatform(p ojkit.Platform) string {
	spec, ok := ojcatalog.ByLegacy(p)
	if !ok {
		return ""
	}
	return spec.Code
}

// OJPlatform maps a stored enum back to the ojkit platform.
func OJPlatform(code string) (ojkit.Platform, bool) {
	spec, ok := ojcatalog.ByCode(strings.ToUpper(strings.TrimSpace(code)))
	if !ok {
		return "", false
	}
	return spec.Legacy, true
}

// IsAggregateOnly reports platforms without a submission stream (currently only
// LeetCode, 《统计怎么算》 力扣例外). It decides exactly one thing: whether the platform
// contributes submission rows (window metrics / heatmap / recent list / WEEK
// ranking). CAREER totals still include it through the snapshot view (《统计怎么算》).
func IsAggregateOnly(p ojkit.Platform) bool {
	spec, ok := ojcatalog.ByLegacy(p)
	return ok && spec.AggregateOnly
}

// IsAggregateOnlyCode reports whether a stored platform code has no submission stream.
func IsAggregateOnlyCode(code string) bool { return ojcatalog.IsAggregateOnly(code) }

// SnapshotDeltaWindow is the lookback behind /statistics/platforms delta_24h.
// The baseline is the newest snapshot observed at or before now-window: "近 24h"
// is a fact about observations, never a stored aggregate.
const SnapshotDeltaWindow = 24 * time.Hour

// SnapshotBaselineCutoff returns the newest instant a baseline snapshot may carry.
// A snapshot observed after it is not a valid 24h baseline.
func SnapshotBaselineCutoff(now time.Time) time.Time { return now.Add(-SnapshotDeltaWindow) }

// ExcludedHistoryPlatforms lists platforms that never contribute submission rows.
func ExcludedHistoryPlatforms() []string { return ojcatalog.AggregateOnlyCodes() }

// NormalizeVerdict maps a raw judge status from any platform to the 9-value
// verdict enum (《数据长什么样》). Matching trims surrounding whitespace and ignores
// ASCII case. The substring rules cover NowCoder Chinese statuses and LeetCode
// A_* codes so they are normalized at the ingest boundary instead of collapsing
// to UNKNOWN; the original text is still stored in raw_status.
func NormalizeVerdict(raw string) string {
	status := strings.TrimSpace(raw)
	if status == "" {
		return "UNKNOWN"
	}
	upper := strings.ToUpper(status)

	// Partial credit must be classified before any "correct" branch: both
	// "部分正确" and "PARTIAL..." contain text that otherwise maps to AC.
	if strings.Contains(status, "部分正确") || strings.Contains(upper, "PARTIAL") {
		return "WRONG_ANSWER"
	}
	// LeetCode's enum is exact; see leetcodeVerdict for A_16/A_30 handling.
	if v, ok := leetcodeVerdict(upper); ok {
		return v
	}
	if upper == "AC" || upper == "ACCEPTED" || upper == "OK" || status == "✓" {
		return "AC"
	}
	if isFullScoreStatus(upper) || strings.Contains(status, "✓") ||
		strings.Contains(status, "正确") || strings.Contains(status, "通过") {
		return "AC"
	}
	switch {
	case upper == "WA" || strings.HasPrefix(upper, "WRONG") || strings.Contains(status, "答案错误"):
		return "WRONG_ANSWER"
	case upper == "TLE" || strings.Contains(upper, "TIME LIMIT") ||
		strings.Contains(upper, "TIME_LIMIT") || strings.Contains(status, "超时"):
		return "TIME_LIMIT_EXCEEDED"
	case upper == "MLE" || strings.Contains(upper, "MEMORY LIMIT") ||
		strings.Contains(upper, "MEMORY_LIMIT") || strings.Contains(status, "超内存") ||
		strings.Contains(status, "内存超限"):
		return "MEMORY_LIMIT_EXCEEDED"
	case upper == "RE" || strings.Contains(upper, "RUNTIME") || strings.Contains(status, "运行错误") ||
		strings.Contains(status, "浮点错误") || strings.Contains(status, "段错误") || strings.Contains(status, "执行出错"):
		return "RUNTIME_ERROR"
	case upper == "CE" || strings.Contains(status, "编译错误") ||
		(strings.Contains(upper, "COMPIL") && !strings.HasPrefix(upper, "COMPILING")):
		return "COMPILE_ERROR"
	case upper == "OLE" || strings.Contains(upper, "OUTPUT LIMIT") ||
		strings.Contains(upper, "OUTPUT_LIMIT") || strings.Contains(status, "输出超限"):
		return "OUTPUT_LIMIT_EXCEEDED"
	case upper == "PE" || strings.Contains(upper, "PRESENTATION") || strings.Contains(status, "格式错误"):
		return "PRESENTATION_ERROR"
	default:
		return "UNKNOWN"
	}
}

// PendingStatus reports a raw judge status the platform has not finished judging yet
// (CodeForces omits the verdict while a submission is queued, NowCoder renders
// 正在评测/评测中, ...). The set matches the pending-status vocabulary of the
// platform parsers so a status that means "judging" is never mistaken for final.
//
// 为什么必须单独判定：评测中的行要**立刻入库可见**（用户能看到这条提交），但 ingest
// 以 UNKNOWN 落库后不会被下一次首写重复覆盖；只有靠增量抓取再次拿到它、再按条件
// upsert 改正 verdict，才能从 UNKNOWN 变成真实结论（《数据从哪里来》）。所以 checkpoint 必须
// 认得这类行、停在它下面，否则下一轮抓不到它，UNKNOWN 就永远改不回来。
func PendingStatus(raw string) bool {
	status := strings.TrimSpace(raw)
	if status == "" {
		// CodeForces 评测中会省略 verdict 字段；空串只可能是「还没有结果」。
		return true
	}
	switch status {
	case "正在评测", "评测中", "等待评测", "排队中", "判题中":
		return true
	}
	switch strings.ToUpper(status) {
	case "TESTING", "PENDING", "JUDGING", "IN_QUEUE", "IN QUEUE", "WAITING", "WJ", "QUEUE":
		return true
	default:
		// 牛客 VOJ 网络请求失败是平台瞬态，仍待出结果；Compiling/Compiling...
		// 是评测前的编译阶段（COMPILE_ERROR/Compile Error 已是终态，前缀不误伤）。
		if strings.EqualFold(status, "VOJ网络请求失败") || strings.HasPrefix(strings.ToUpper(status), "COMPILING") {
			return true
		}
		return false
	}
}

// isFullScoreStatus reports an exact full-score status (input already upper).
// A "100" prefix is NOT a full score: "100/200" is partial credit, never AC.
func isFullScoreStatus(upper string) bool {
	switch upper {
	case "100", "100/100", "100 PTS", "100 分", "100分":
		return true
	default:
		return false
	}
}

// leetcodeVerdict maps LeetCode's SubmissionStatus enum (《统计怎么算》 力扣 CN
// GraphQL). A_16 (internal error) and A_30 (platform queue timeout) are not
// judge verdicts, so they are pinned to UNKNOWN instead of AC/TLE; pinning
// them also keeps later substring rules from reinterpreting these codes.
func leetcodeVerdict(upper string) (string, bool) {
	switch upper {
	case "A_10":
		return "AC", true
	case "A_11":
		return "WRONG_ANSWER", true
	case "A_12":
		return "MEMORY_LIMIT_EXCEEDED", true
	case "A_13":
		return "OUTPUT_LIMIT_EXCEEDED", true
	case "A_14":
		return "TIME_LIMIT_EXCEEDED", true
	case "A_15":
		return "RUNTIME_ERROR", true
	case "A_16", "A_30":
		return "UNKNOWN", true
	case "A_20":
		return "COMPILE_ERROR", true
	default:
		return "", false
	}
}

// IsAC reports whether a raw verdict means accepted.
func IsAC(raw string) bool { return NormalizeVerdict(raw) == "AC" }

// StartOfPeriod returns the Asia/Shanghai window [from, to) for a stats period.
// CAREER returns the zero time as from (all history) and now as to.
func StartOfPeriod(period string, now time.Time) (time.Time, time.Time) {
	local := now.In(Shanghai)
	to := local
	switch strings.ToUpper(strings.TrimSpace(period)) {
	case "TODAY":
		from := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, Shanghai)
		return from, to
	case "WEEK":
		// Week starts Monday 00:00 Asia/Shanghai (《统计怎么算》 week_ac).
		weekday := (int(local.Weekday()) + 6) % 7 // Monday=0
		day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, Shanghai)
		return day.AddDate(0, 0, -weekday), to
	case "MONTH":
		return time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, Shanghai), to
	case "YEAR":
		return time.Date(local.Year(), 1, 1, 0, 0, 0, 0, Shanghai), to
	default: // CAREER
		return time.Time{}, to
	}
}

// StartOfDay converts a Shanghai calendar date to the UTC instant of its
// 00:00 Asia/Shanghai boundary.
func StartOfDay(year int, month time.Month, day int) time.Time {
	return time.Date(year, month, day, 0, 0, 0, 0, Shanghai).UTC()
}

// AddDays returns the date shifted by n calendar days in Shanghai.
func AddDays(t time.Time, n int) time.Time { return t.In(Shanghai).AddDate(0, 0, n) }

// ValidateRange rejects heatmap ranges longer than one year (366 days inclusive).
func ValidateRange(from, to time.Time) error {
	if to.Before(from) {
		return ErrInvalidRange
	}
	days := int(to.Sub(from).Hours()/24) + 1
	if days > 366 {
		return ErrRangeTooLong
	}
	return nil
}

// HeatmapCounting folds rows into per-day counts (SUBMIT mode counts rows, AC
// mode counts distinct problems already aggregated in SQL).
func HeatmapCounting(from, to time.Time, rows map[string]int64) []DayCount {
	total := int(to.Sub(from).Hours()/24) + 1
	days := make([]DayCount, 0, total)
	for i := 0; i < total; i++ {
		date := from.AddDate(0, 0, i)
		key := date.Format("2006-01-02")
		days = append(days, DayCount{Date: date, Count: rows[key]})
	}
	return days
}

// DayCount is one heatmap day in Shanghai time.
type DayCount struct {
	Date  time.Time
	Count int64
}

// Availability describes which dimensions are trustworthy (《统计怎么算》 力扣例外).
type Availability struct {
	SubmitHistoryAvailable bool
	ACDetailAvailable      bool
	ExcludedPlatforms      []string
}

// StatisticsAvailability reports the statistics capability.
func StatisticsAvailability() Availability {
	return Availability{SubmitHistoryAvailable: true, ACDetailAvailable: true,
		ExcludedPlatforms: ExcludedHistoryPlatforms()}
}

// OJD domain errors (problem codes per 《接口怎么走》).

var (
	// ErrInvalidRange means heatmap "to" precedes "from".
	ErrInvalidRange = problem.ErrInvalid("热力图区间非法：to 必须不早于 from。")
	// ErrRangeTooLong means the range exceeds 366 days.
	ErrRangeTooLong = problem.ErrInvalid("热力图区间最多 366 天。")
	// ErrForbiddenView means the caller may not read another user's data.
	ErrForbiddenView = problem.ErrForbidden("没有权限查看该用户的数据。")
	// ErrSubmissionNotFound hides existence from unauthorized callers (《权限与可见性》).
	ErrSubmissionNotFound = problem.ErrNotFound("提交记录不存在。")
	// ErrContestNotFound is the 404 for an unknown or malformed contest id.
	ErrContestNotFound = problem.ErrNotFound("比赛不存在。")
	// ErrUnsupportedInput is returned by problems/resolve when nothing is usable.
	ErrUnsupportedInput = problem.ErrInvalid("未提供可解析的题目链接或文本。")
)
