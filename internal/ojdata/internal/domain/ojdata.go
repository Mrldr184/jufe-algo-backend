package domain

// OJD pure rules: platform/verdict normalization, Asia/Shanghai calendar windows,
// LeetCode capability rules, GREATEST aggregation semantics and heatmap folding.
//
// Design sources: 08 §1 (metrics catalog), 07 §3.6 (ojdata tables/checks),
// ADR-018 (canonical keys are normalized at the ingest boundary). No IO here.

import (
	"strings"
	"time"

	"jufe-algo/internal/ojkit"
)

// Shanghai is the business time zone. China has had no DST since 1991, so a
// fixed +08:00 zone is exact and avoids a global location cache (no package
// state, 附录 I §1). Never use time.Local: servers may run anywhere.
var Shanghai = time.FixedZone("Asia/Shanghai", 8*60*60)

// Platforms is the stable platform order used by the per-platform response.
func Platforms() []ojkit.Platform { return ojkit.Platforms() }

// DBPlatform maps an ojkit platform to the stored enum (UPPER_SNAKE, 07 §3.6).
func DBPlatform(p ojkit.Platform) string {
	switch p {
	case ojkit.CodeForces:
		return "CODEFORCES"
	case ojkit.AtCoder:
		return "ATCODER"
	case ojkit.NowCoder:
		return "NOWCODER"
	case ojkit.LuoGu:
		return "LUOGU"
	case ojkit.QOJ:
		return "QOJ"
	case ojkit.LeetCode:
		return "LEETCODE"
	}
	return ""
}

// OJPlatform maps a stored enum back to the ojkit platform.
func OJPlatform(code string) (ojkit.Platform, bool) {
	for _, p := range ojkit.Platforms() {
		if DBPlatform(p) == strings.ToUpper(strings.TrimSpace(code)) {
			return p, true
		}
	}
	return "", false
}

// IsAggregateOnly reports platforms with life-time aggregates but no full
// submission history (currently only LeetCode, 08 §1 力扣例外).
func IsAggregateOnly(p ojkit.Platform) bool { return p == ojkit.LeetCode }

// ExcludedHistoryPlatforms lists platforms that never contribute submission rows.
func ExcludedHistoryPlatforms() []string {
	out := make([]string, 0, 1)
	for _, p := range ojkit.Platforms() {
		if IsAggregateOnly(p) {
			out = append(out, DBPlatform(p))
		}
	}
	return out
}

// NormalizeVerdict maps a raw judge status from any platform to the 9-value
// verdict enum (07 §3.6). Matching trims surrounding whitespace and ignores
// ASCII case. The substring rules follow legacy v1 so NowCoder Chinese statuses
// and LeetCode A_* codes are normalized at the ingest boundary instead of
// collapsing to UNKNOWN; the original text is still stored in raw_status.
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
	case upper == "RE" || strings.Contains(upper, "RUNTIME") || strings.Contains(status, "运行错误"):
		return "RUNTIME_ERROR"
	case upper == "CE" || strings.Contains(upper, "COMPIL") || strings.Contains(status, "编译错误"):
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

// leetcodeVerdict maps LeetCode's SubmissionStatus enum (08 §1 力扣 CN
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
		// Week starts Monday 00:00 Asia/Shanghai (08 §1 week_ac).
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

// CareerAC applies the metric catalog rule (08 §1): non-LeetCode solved rows
// plus GREATEST(LeetCode aggregate total_ac, LeetCode solved rows).
func CareerAC(nonLeetCodeSolved int64, leetCodeTotalAC int64, leetCodeSolved int64) int64 {
	leetcode := leetCodeTotalAC
	if leetCodeSolved > leetcode {
		leetcode = leetCodeSolved
	}
	return nonLeetCodeSolved + leetcode
}

// ACRate applies the 08 §1 period_ac_rate caliber: AC submission rows over period
// submission rows (both submit-level). A zero denominator returns nil so the API
// emits null instead of a fabricated 0.
func ACRate(acSubmits, submits int64) *float64 {
	if submits <= 0 {
		return nil
	}
	rate := float64(acSubmits) / float64(submits)
	return &rate
}

// Availability describes which dimensions are trustworthy (08 §1 力扣例外).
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
