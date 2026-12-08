package domain

// Achievement Signals: pure per-user aggregation + site-wide distribution
// (SIGNALS-SPEC §2/§3). Calendar boundaries use Asia/Shanghai; time-window
// fields only cover complete-stream platforms (LeetCode samples excluded).

import (
	"sort"
	"time"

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

// Canonical verdicts of the 9-value ojdata.submissions enum (07 §3.6). Stored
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
	// numerator must use the same sources as the team aggregate query (08 §1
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
	// no history (08 §1 力扣例外), and the caller's event slice already excludes it.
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
		if platform.Platform == "LEETCODE" {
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

// computeSequences fills streaks and sliding-window maxima.
func computeSequences(signals *achievement.Signals, events []Event) {
	maxAC, maxWA := 0, 0
	for _, event := range events {
		if event.Verdict == verdictAC {
			maxAC++
			maxWA = 0
		} else {
			maxWA++
			maxAC = 0
		}
		if maxAC > signals.MaxConsecutiveAC {
			signals.MaxConsecutiveAC = maxAC
		}
		if maxWA > signals.MaxConsecutiveWA {
			signals.MaxConsecutiveWA = maxWA
		}
	}
	signals.MaxAcIn1h = maxInWindow(events, time.Hour, func(e Event) bool { return e.Verdict == verdictAC })
	signals.MaxWAIn1h = maxInWindow(events, time.Hour, func(e Event) bool { return e.Verdict == verdictWrongAnswer })
	signals.MaxWAIn5m = maxInWindow(events, 5*time.Minute, func(e Event) bool { return e.Verdict == verdictWrongAnswer })
	signals.MaxSameProblemIn30m = maxSameProblem(events, 30*time.Minute)
}

// maxInWindow is the maximum number of matching events inside any window.
func maxInWindow(events []Event, window time.Duration, match func(Event) bool) int {
	best, left := 0, 0
	for right := range events {
		for events[right].At.Sub(events[left].At) > window {
			left++
		}
		count := 0
		for i := left; i <= right; i++ {
			if match(events[i]) {
				count++
			}
		}
		if count > best {
			best = count
		}
	}
	return best
}

// maxSameProblem is the largest same-problem count inside any window.
func maxSameProblem(events []Event, window time.Duration) int {
	indexes := make(map[string][]int)
	for i, event := range events {
		indexes[event.ProblemKey] = append(indexes[event.ProblemKey], i)
	}
	best := 0
	for _, positions := range indexes {
		left := 0
		for right := range positions {
			for events[positions[right]].At.Sub(events[positions[left]].At) > window {
				left++
			}
			if right-left+1 > best {
				best = right - left + 1
			}
		}
	}
	return best
}

// computeDaily fills Asia/Shanghai daily aggregates and streaks.
func computeDaily(signals *achievement.Signals, events []Event) {
	dayAC := make(map[string]int)
	dayWA := make(map[string]int)
	daySubmit := make(map[string]int)
	for _, event := range events {
		day := event.At.In(Shanghai).Format("2006-01-02")
		daySubmit[day]++
		if event.Verdict == verdictAC {
			dayAC[day]++
		}
		if event.Verdict == verdictWrongAnswer {
			dayWA[day]++
		}
	}
	signals.MaxDailyAC = maxValue(dayAC)
	signals.MaxDailyWA = maxValue(dayWA)
	signals.MaxDailySubmit = maxValue(daySubmit)
	signals.StreakAc7Days = hasStreak(dayAC, 7, 1)
	signals.StreakSubmit30 = hasStreak(daySubmit, 30, 1)
	signals.Had3Days20Submits = hasStreak(daySubmit, 3, 20)
	signals.FishingMonth = fishingMonth(daySubmit)
}

func maxValue(counts map[string]int) int {
	best := 0
	for _, value := range counts {
		if value > best {
			best = value
		}
	}
	return best
}

// hasStreak reports whether consecutive Shanghai dates each reach min.
func hasStreak(counts map[string]int, days, min int) bool {
	for day := range counts {
		if counts[day] < min {
			continue
		}
		start, err := time.Parse("2006-01-02", day)
		if err != nil {
			continue
		}
		ok := true
		for offset := 1; offset < days; offset++ {
			next := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, Shanghai).
				AddDate(0, 0, offset).Format("2006-01-02")
			if counts[next] < min {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// fishingMonth: a month with >=10 submit days and a max run <=2 days.
func fishingMonth(daySubmit map[string]int) bool {
	byMonth := make(map[string][]string)
	for day := range daySubmit {
		byMonth[day[:7]] = append(byMonth[day[:7]], day)
	}
	for _, days := range byMonth {
		if len(days) < 10 {
			continue
		}
		sort.Strings(days)
		longest, run := 1, 1
		for i := 1; i < len(days); i++ {
			prev, errPrev := time.Parse("2006-01-02", days[i-1])
			next, errNext := time.Parse("2006-01-02", days[i])
			if errPrev != nil || errNext != nil {
				continue
			}
			if next.Sub(prev) == 24*time.Hour {
				run++
				if run > longest {
					longest = run
				}
			} else {
				run = 1
			}
		}
		if longest <= 2 {
			return true
		}
	}
	return false
}

// computeFlags fills the event-based boolean flags.
func computeFlags(signals *achievement.Signals, events []Event) {
	type problemState struct {
		waCount, consecutiveFail int
		firstACAt, firstWAAt     *time.Time
		first                    bool
	}
	states := make(map[string]*problemState)
	var prevAny, prevAC *time.Time
	for i := range events {
		event := events[i]
		at := event.At
		// G#14 凌晨四点的武汉: any submission inside [04:00, 05:00) Asia/Shanghai
		// counts, regardless of verdict (the rule says 提交, not AC).
		if at.In(Shanghai).Hour() == 4 {
			signals.SubmitAt4 = true
		}
		state, ok := states[event.ProblemKey]
		if !ok {
			state = &problemState{first: true}
			states[event.ProblemKey] = state
		}
		if event.Verdict == verdictAC {
			if state.first && state.waCount == 0 {
				signals.FirstTryAC = true
			}
			if state.waCount >= 10 {
				signals.HadWA10ThenAC = true
			}
			if state.consecutiveFail >= 7 {
				signals.HadWA7ThenAC = true
			}
			if state.firstWAAt != nil {
				gap := at.Sub(*state.firstWAAt)
				signals.WAtoACOver24h = signals.WAtoACOver24h || gap > 24*time.Hour
				signals.WAtoACOver30d = signals.WAtoACOver30d || gap > 30*24*time.Hour
				signals.WAtoACOver100d = signals.WAtoACOver100d || gap > 100*24*time.Hour
			}
			if prevAny != nil && i > 0 && at.Sub(*prevAny) > 30*24*time.Hour {
				signals.Retirement30dThenAC = true
			}
			if prevAny != nil && at.Sub(*prevAny) >= 14*24*time.Hour {
				signals.NoSubmit14dThenAC = true
			}
			if prevAC != nil && at.Sub(*prevAC) > 30*24*time.Hour {
				signals.NoAC30dThenAC = true
			}
			markClockFlags(signals, at)
			prevAC = &at
			state.consecutiveFail = 0
		} else if event.Verdict == verdictWrongAnswer {
			state.waCount++
			state.consecutiveFail++
			if state.firstWAAt == nil {
				state.firstWAAt = &at
			}
		}
		state.first = false
		prevAny = &at
	}
	signals.ThreeLoveLetterDays = loveLetterDays(events)
	signals.MidnightSubmitCount = midnightCount(events)
}

func markClockFlags(signals *achievement.Signals, at time.Time) {
	local := at.In(Shanghai)
	if local.Hour() == 0 && local.Minute() < 10 {
		signals.MidnightACIn10m = true
	}
	if local.Month() == time.January && local.Day() == 1 && local.Hour() == 0 {
		signals.NewYearHourAC = true
	}
}

func midnightCount(events []Event) int {
	count := 0
	for _, event := range events {
		if event.At.In(Shanghai).Hour() < 5 {
			count++
		}
	}
	return count
}

// loveLetterDays: same year has AC on 3/14, 5/20 and Qixi (lunar 7/7).
func loveLetterDays(events []Event) bool {
	years := make(map[int]map[string]bool)
	for _, event := range events {
		if event.Verdict != verdictAC {
			continue
		}
		local := event.At.In(Shanghai)
		if years[local.Year()] == nil {
			years[local.Year()] = make(map[string]bool)
		}
		years[local.Year()][local.Format("01-02")] = true
	}
	for year, days := range years {
		qixi, ok := qixiDates[year]
		if !ok {
			continue
		}
		if days["03-14"] && days["05-20"] && days[qixi] {
			return true
		}
	}
	return false
}

// qixiDates is the Gregorian date of lunar 7/7 per year (SIGNALS-SPEC §2).
var qixiDates = map[int]string{
	2020: "08-25", 2021: "08-14", 2022: "08-04", 2023: "08-22", 2024: "08-10",
	2025: "08-29", 2026: "08-19", 2027: "08-08", 2028: "08-26", 2029: "08-16", 2030: "08-05",
}
