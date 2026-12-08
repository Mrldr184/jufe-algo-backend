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

// verdictAliases normalizes legacy/raw judge results to the 9-value enum.
var verdictAliases = map[string]string{
	"AC": "AC", "ACCEPTED": "AC", "OK": "AC", "答案正确": "AC", "通过": "AC",
	"WA": "WRONG_ANSWER", "WRONG_ANSWER": "WRONG_ANSWER", "WRONG ANSWER": "WRONG_ANSWER",
	"TLE": "TIME_LIMIT_EXCEEDED", "TIME_LIMIT_EXCEEDED": "TIME_LIMIT_EXCEEDED",
	"MLE": "MEMORY_LIMIT_EXCEEDED", "MEMORY_LIMIT_EXCEEDED": "MEMORY_LIMIT_EXCEEDED",
	"RE": "RUNTIME_ERROR", "RUNTIME_ERROR": "RUNTIME_ERROR",
	"CE": "COMPILE_ERROR", "COMPILE_ERROR": "COMPILE_ERROR",
	"OLE": "OUTPUT_LIMIT_EXCEEDED", "OUTPUT_LIMIT_EXCEEDED": "OUTPUT_LIMIT_EXCEEDED",
	"PE": "PRESENTATION_ERROR", "PRESENTATION_ERROR": "PRESENTATION_ERROR",
	"UNKNOWN": "UNKNOWN",
}

// NormalizeVerdict maps a raw verdict to the stored enum; unknown -> UNKNOWN.
func NormalizeVerdict(raw string) string {
	key := strings.ToUpper(strings.TrimSpace(raw))
	if v, ok := verdictAliases[key]; ok {
		return v
	}
	return "UNKNOWN"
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
