package domain

// Raw per-user facts needed for the site-wide distribution pass
// (SIGNALS-SPEC §3). Kept separate from achievement.Signals because they are
// inputs to statistics, not rule inputs.

import (
	"sort"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
)

// Facts are the distribution-only observations for one eligible user.
type Facts struct {
	UserID      string
	Signals     achievement.Signals
	NightAC     int
	HourHist    [24]int
	ACMinutes   []string
	MaxDailyWA  int
	TodaySubmit int
}

// buildFacts derives distribution facts from the same event stream.
//
// Events are expected to have been normalized by ComputeUser (NormalizeVerdict);
// the distribution facts must use the same canonical verdict enum as Signals.
func buildFacts(events []Event, signals achievement.Signals) Facts {
	facts := Facts{Signals: signals, MaxDailyWA: signals.MaxDailyWA,
		TodaySubmit: signals.TodaySubmit}
	minutes := make(map[string]struct{})
	for _, event := range events {
		local := event.At.In(Shanghai)
		facts.HourHist[local.Hour()]++
		if local.Hour() < 5 && event.Verdict == verdictAC {
			facts.NightAC++
		}
		if event.Verdict == verdictAC {
			minutes[local.Format("2006-01-02 15:04")] = struct{}{}
		}
	}
	facts.ACMinutes = make([]string, 0, len(minutes))
	for minute := range minutes {
		facts.ACMinutes = append(facts.ACMinutes, minute)
	}
	sort.Strings(facts.ACMinutes)
	return facts
}

func factsTodaySubmit(events []Event, now time.Time) int {
	day := now.In(Shanghai).Format("2006-01-02")
	count := 0
	for _, event := range events {
		if event.At.In(Shanghai).Format("2006-01-02") == day {
			count++
		}
	}
	return count
}

// ApplyDistribution fills the SIGNALS-SPEC §3 site-wide fields on every user.
// Percentiles use strict-less semantics with the documented minimum samples;
// an insufficient sample writes 0 (never a fabricated 100).
func ApplyDistribution(all []Facts) []achievement.Signals {
	out := make([]achievement.Signals, 0, len(all))
	submitValues := make([]float64, 0, len(all))
	rateValues := make([]float64, 0, len(all))
	for _, facts := range all {
		submitValues = append(submitValues, float64(facts.Signals.TotalSubmit))
		rateValues = append(rateValues, facts.Signals.AcRate)
	}
	sort.Float64s(submitValues)
	sort.Float64s(rateValues)
	submitMedian := achievement.Median(submitValues)
	rateMedian := achievement.Median(rateValues)
	// 「第一」= 唯一最大：并列时谁都不解锁（G#41/#42）。先算全站唯一最大，
	// 再逐人按 index 比较，不需要额外一次数据访问。
	dailyWALeader := uniqueMaxIndex(all, func(facts Facts) int { return facts.MaxDailyWA })
	todaySubmitLeader := uniqueMaxIndex(all, func(facts Facts) int { return facts.TodaySubmit })
	uniqueMinutes := uniqueMinuteSignatures(all)
	offPeak := offPeakDistances(all)
	for i, facts := range all {
		signals := facts.Signals
		signals.NightAcPercentile = percentileOf(all, func(other Facts) float64 {
			return float64(other.NightAC)
		}, float64(facts.NightAC), 11)
		signals.SubmitPercentile = percentileOf(all, func(other Facts) float64 {
			return float64(other.Signals.TotalSubmit)
		}, float64(facts.Signals.TotalSubmit), 1)
		signals.AcRatePercentile = percentileOf(all, func(other Facts) float64 {
			return other.Signals.AcRate
		}, facts.Signals.AcRate, 1)
		signals.SiteSubmitMedian = submitMedian
		signals.SiteAcRateMedian = rateMedian
		offPeakValues := make([]float64, 0, len(offPeak))
		for _, value := range offPeak {
			offPeakValues = append(offPeakValues, value)
		}
		signals.OffPeakPercentile = percentileValue(offPeak[facts.UserID], offPeakValues, 21)
		signals.UniqueAcMinute = uniqueMinutes[facts.UserID]
		signals.SiteDailyWAFirst = i == dailyWALeader
		signals.SiteTodaySubmitFirst = i == todaySubmitLeader
		signals.TodaySubmit = facts.TodaySubmit
		signals.TodayAcRatePercentile = todayRatePercentile(all, facts)
		out = append(out, signals)
	}
	return out
}
