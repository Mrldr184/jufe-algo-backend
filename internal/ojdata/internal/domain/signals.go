package domain

// Achievement Signals: pure per-user aggregation + site-wide distribution
// (SIGNALS-SPEC §2). Calendar boundaries use Asia/Shanghai; time-window
// fields only cover complete-stream platforms (LeetCode samples excluded).
//
// This file keeps the shared types, canonical-verdict normalization and the
// per-user totals entry point. Sliding-window/streak rules live in
// signals_windowstats.go and the boolean flag rules in signals_flags.go.

import (
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojdata/internal/achievement"
)

// Event is one stored submission (complete-stream platforms only).
type Event struct {
	ProblemKey string
	Verdict    string
	At         time.Time
}

// PlatformTotal is one platform's lifetime aggregate (GREATEST inputs).
type PlatformTotal struct {
	Platform    string
	Solved      int64
	TotalAC     int64
	TotalSubmit int64
	ACSubmit    int64
}

// TeamAgg is the current team's AC/WA aggregate for the user.
type TeamAgg struct {
	TeamAC int64
	TeamWA int64
}

// UserInput is everything the pure computation needs for one user.
type UserInput struct {
	UserID              string
	PasswordChangeCount int
	Platforms           []PlatformTotal
	Events              []Event
	Team                TeamAgg
}

// Canonical verdicts of the 9-value ojdata.submissions enum (《数据长什么样》). Stored
// values are always resolved through NormalizeVerdict first; comparing a column
// against a platform spelling such as "WA" silently under-counts every WA rule.
const (
	verdictAC           = "AC"
	verdictWrongAnswer  = "WRONG_ANSWER"
	verdictCompileError = "COMPILE_ERROR"
)

// normalizeEvents maps every raw verdict through NormalizeVerdict, the single
// normalization entry point for stored judge statuses (domain/ojdata.go), so all
// aggregation below switches on the canonical enum only. The input is not mutated.
func normalizeEvents(events []Event) []Event {
	if len(events) == 0 {
		return nil
	}
	out := make([]Event, len(events))
	for i, event := range events {
		event.Verdict = NormalizeVerdict(event.Verdict)
		out[i] = event
	}
	return out
}

// ComputeUser derives the per-user Signals plus the raw facts needed by the
// site-wide distribution pass (signals themselves must stay IO-free).
func ComputeUser(input UserInput, now time.Time) (achievement.Signals, Facts) {
	events := normalizeEvents(input.Events)
	signals := achievement.Signals{PasswordChangeCount: input.PasswordChangeCount}
	totals := lifetimeTotals(input.Platforms, events)
	signals.TotalAC = totals.totalAC
	signals.PlatformCount = totals.platformCount
	signals.TotalSubmit = totals.totalSubmit
	signals.AcRate = acRate(totals)
	signals.TotalWA = totals.totalWA
	signals.TotalCE = totals.totalCE
	// Team badges (G#45-#47) compare one member against the team totals, so the
	// numerator must use the same sources as the team aggregate query (《统计怎么算》
	// team_stats): career AC (GREATEST rule), lifetime WA and total submissions.
	signals.MemberAC = totals.totalAC
	signals.MemberWA = totals.totalWA
	signals.MemberSubmit = totals.totalSubmit
	signals.TeamAC = int(input.Team.TeamAC)
	signals.TeamWA = int(input.Team.TeamWA)
	computeSequences(&signals, events)
	computeDaily(&signals, events)
	computeFlags(&signals, events)
	signals.TodaySubmit = factsTodaySubmit(events, now)
	return signals, buildFacts(events, signals)
}

type totalsResult struct {
	totalAC, totalSubmit, totalWA, totalCE, platformCount int
	acSubmits                                             int
}

func lifetimeTotals(platforms []PlatformTotal, events []Event) totalsResult {
	var result totalsResult
	// Lifetime WA/CE come from complete-stream submission rows only: LeetCode has
	// no history (《统计怎么算》 力扣例外), and the caller's event slice already excludes it.
	for _, event := range events {
		switch event.Verdict {
		case verdictWrongAnswer:
			result.totalWA++
		case verdictCompileError:
			result.totalCE++
		}
	}
	for _, platform := range platforms {
		ac := platform.Solved
		if ojcatalog.IsAggregateOnly(platform.Platform) {
			if platform.TotalAC > ac {
				ac = platform.TotalAC
			}
		}
		result.acSubmits += int(platform.ACSubmit)
		result.totalAC += int(ac)
		if ac > 0 {
			result.platformCount++
		}
		result.totalSubmit += int(platform.TotalSubmit)
	}
	return result
}

func acRate(totals totalsResult) float64 {
	if totals.totalSubmit == 0 {
		return 0
	}
	return float64(totals.acSubmits) / float64(totals.totalSubmit) * 100
}
