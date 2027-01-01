// Package achievement implements the 48 badge rules of appendix G as pure
// functions, plus the eligibility/percentile filters they share with ranking.
//
// Design rules (《成就规则目录》, 《成就规则目录》):
//   - no IO, no clock reads: time windows are already resolved by the caller
//     into Signals, and the Asia/Shanghai calendar boundaries are the caller's
//     responsibility (app/worker);
//   - values come from the OJD read model (same source as ranking): total AC uses
//     the GREATEST aggregate rule, time-window rules exclude aggregate-only
//     platforms (LeetCode) — Signals are built upstream with exactly that rule;
//   - rule_version is bumped whenever a threshold/semantic changes; existing
//     unlock rows stay valid (they keep the version that produced them).
package achievement

import (
	"jufe-algo/internal/platform/authz"
)

// RuleVersion is the current rule-set version written to
// ojdata.achievement_unlocks.rule_version (integer column, 《数据长什么样》).
//
// Bump on any threshold/semantic change; do not rewrite history.
// Rule 2: G#41/#42「全站第一」仅唯一最大才解锁，并列不算第一。
const RuleVersion = 2

// RuleVersionName is the human-readable rule-set id exposed by the API
// (contract AchievementsResponse.rule_version is a string).
const RuleVersionName = "2026-12-14-v2"

// Category mirrors the appendix G grouping.
type Category string

// Rule categories (《成就规则目录》: 总量 6 / 时序 29 / 全站 9 / 团队 3 / 账号 1).
const (
	CategoryTotal   Category = "TOTAL"
	CategoryTiming  Category = "TIMING"
	CategorySite    Category = "SITE"
	CategoryTeam    Category = "TEAM"
	CategoryAccount Category = "ACCOUNT"
)

// Signals is the precomputed per-user aggregate fed to the rules.
//
// Every field is produced by the OJD read-model job from full history; the rules
// themselves never query anything. Percentiles are 0..100 site-wide values with
// strict-less semantics (《成就规则目录》: 比例 = 严格小于该用户指标的人数 / 全站有效人数).
type Signals struct {
	// Lifetime totals (ranking口径: GREATEST aggregate for LeetCode).
	TotalAC       int
	PlatformCount int
	TotalSubmit   int
	TotalWA       int
	TotalCE       int
	AcRate        float64 // AC submits / total submits, percent (0..100)

	// Streaks / sequences over full history (complete-stream platforms only).
	MaxConsecutiveAC int
	MaxConsecutiveWA int
	MaxAcIn1h        int
	MaxWAIn1h        int
	MaxWAIn5m        int
	// MaxSameProblemIn30m is the largest number of submissions to one problem
	// inside a 30-minute window (rule 9: 红温战士 needs >= 8).
	MaxSameProblemIn30m int

	// Daily aggregates (Asia/Shanghai), complete-stream platforms only.
	MaxDailyAC        int
	MaxDailyWA        int
	MaxDailySubmit    int
	StreakAc7Days     bool // 7 consecutive days each with >=1 AC
	StreakSubmit30    bool // 30 consecutive days each with >=1 submit
	Had3Days20Submits bool

	// Event flags resolved from full history (window semantics in the name).
	HadWA10ThenAC       bool // same problem, >=10 WA before final AC
	HadWA7ThenAC        bool // same problem, >=7 consecutive failures before AC
	FirstTryAC          bool // some problem's first submission is AC
	WAtoACOver24h       bool
	WAtoACOver30d       bool
	WAtoACOver100d      bool
	MidnightACIn10m     bool // AC in 00:00-00:10
	SubmitAt4           bool // submit in 04:00-05:00
	NewYearHourAC       bool // Jan 1 00:00-01:00 AC
	ThreeLoveLetterDays bool // same year: 3/14, 5/20, Qixi all have AC
	Retirement30dThenAC bool // >30d without submit, then AC
	NoSubmit14dThenAC   bool
	NoAC30dThenAC       bool
	FishingMonth        bool // a month: >=10 submit days but longest submit streak <=2
	MidnightSubmitCount int  // 00:00-05:00 total submits
	UniqueAcMinute      bool // site-unique AC minute signature

	// Site-wide percentiles/medians/rankings (strict-less denominator).
	NightAcPercentile     float64
	SubmitPercentile      float64
	AcRatePercentile      float64
	SiteSubmitMedian      float64
	SiteAcRateMedian      float64
	OffPeakPercentile     float64
	SiteDailyWAFirst      bool
	SiteTodaySubmitFirst  bool
	TodaySubmit           int
	TodayAcRatePercentile float64

	// Team context (TEAM Reader + OJD aggregation).
	TeamAC       int
	TeamWA       int
	MemberAC     int
	MemberWA     int
	MemberSubmit int

	// Account events (IAM).
	PasswordChangeCount int
}

// Definition is one badge rule: display metadata plus the pure evaluator.
type Definition struct {
	Key      string
	Name     string
	Category Category
	Hidden   bool
	// Target is the progress denominator (0 for binary badges).
	Target int
	// Evaluate returns (unlocked, progress). Progress is capped at Target when
	// Target > 0; binary badges report 1/0.
	Evaluate func(Signals) (bool, int)
}

// Result is one evaluated badge.
type Result struct {
	Key         string
	Unlocked    bool
	Progress    int
	Target      int
	RuleVersion int
}

// EvaluateAll runs every rule and returns the results in registry order.
func EvaluateAll(signals Signals) []Result {
	defs := All()
	out := make([]Result, 0, len(defs))
	for _, def := range defs {
		unlocked, progress := def.Evaluate(signals)
		out = append(out, Result{
			Key: def.Key, Unlocked: unlocked, Progress: progress,
			Target: def.Target, RuleVersion: RuleVersion,
		})
	}
	return out
}

// countResult builds a threshold result with capped progress.
func countResult(value, target int) (bool, int) {
	if value >= target {
		return true, target
	}
	return false, value
}

// ratioPercent returns member/team*100 rounded down (《成就规则目录》: 恰好 70% 边界).
func ratioPercent(member, team int) float64 {
	if team <= 0 {
		return 0
	}
	return float64(member) * 100 / float64(team)
}

// All returns every badge definition in appendix G order (#1..#48).
//
// The order is part of the contract-ish surface (front end renders definitions in
// this order) and is asserted by tests.
func All() []Definition {
	defs := make([]Definition, 0, 48)
	defs = append(defs, totalRules()...)
	defs = append(defs, submissionRules()...)
	defs = append(defs, timingRules()...)
	defs = append(defs, streakRules()...)
	defs = append(defs, dailyRules()...)
	defs = append(defs, siteRules()...)
	defs = append(defs, teamRules()...)
	defs = append(defs, accountRules()...)
	return defs
}

// DefinitionByKey looks up one badge definition.
func DefinitionByKey(key string) (Definition, bool) {
	for _, def := range All() {
		if def.Key == key {
			return def, true
		}
	}
	return Definition{}, false
}

// Keys returns every badge key in definition order.
func Keys() []string {
	defs := All()
	out := make([]string, 0, len(defs))
	for _, def := range defs {
		out = append(out, def.Key)
	}
	return out
}

// Eligibility and percentile helpers shared with the ranking口径 (《成就规则目录》, 《统计怎么算》).

// User is the minimal eligibility projection (IAM columns).
type User struct {
	Role    string
	Status  string
	IsTest  bool
	Deleted bool
}

// Eligible reports whether a user participates in site-wide distributions.
//
// Same rule as ranking: ACTIVE, not deleted, not a teacher (role
// TEACHER), not a test account. ADMIN/ASSISTANT/STUDENT are all eligible.
func Eligible(user User) bool {
	if user.Deleted || user.IsTest || user.Status != "ACTIVE" {
		return false
	}
	return user.Role != string(authz.RoleTeacher)
}

// minSamples are the appendix 《成就规则目录》 minimum sample sizes for percentile badges.
const (
	MinSampleNight    = 11  // night >= 90 needs >= 11
	MinSampleOffPeak  = 21  // off-peak >= 95 needs >= 21
	MinSampleTodayTop = 101 // today >= 99 needs >= 101
)

// Percentile returns the strict-less percentile (0..100) for one user value.
//
// percentile = count(value' strictly less than value) / total * 100. Ties are
// never counted as "less", which is why 100% requires every other eligible user
// to be strictly below — the old (n-1)/n shortcut is deliberately not used.
// ok=false when total < minSample: the badge must not be produced at all.
func Percentile(lessCount, total, minSample int) (float64, bool) {
	if total <= 0 || total < minSample || lessCount < 0 {
		return 0, false
	}
	if lessCount >= total {
		lessCount = total - 1 // a user is never strictly less than itself
	}
	return float64(lessCount) * 100 / float64(total), true
}

// Median returns the site median for a sorted sample (even count: mean of middles).
func Median(sorted []float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}
