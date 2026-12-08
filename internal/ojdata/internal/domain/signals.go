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

// ComputeUser derives the per-user Signals plus the raw facts needed by the
// site-wide distribution pass (signals themselves must stay IO-free).
func ComputeUser(input UserInput, now time.Time) (achievement.Signals, Facts) {
	signals := achievement.Signals{PasswordChangeCount: input.PasswordChangeCount}
	totals := lifetimeTotals(input.Platforms)
	signals.TotalAC = totals.totalAC
	signals.PlatformCount = totals.platformCount
	signals.TotalSubmit = totals.totalSubmit
	signals.AcRate = acRate(totals)
	signals.TotalWA = totals.totalWA
	signals.TotalCE = totals.totalCE
	signals.MemberAC = totals.detailAC
	signals.MemberWA = totals.totalWA
	signals.MemberSubmit = totals.detailSubmit
	signals.TeamAC = int(input.Team.TeamAC)
	signals.TeamWA = int(input.Team.TeamWA)
	computeSequences(&signals, input.Events)
	computeDaily(&signals, input.Events)
	computeFlags(&signals, input.Events)
	signals.TodaySubmit = factsTodaySubmit(input.Events, now)
	return signals, buildFacts(input.Events, signals)
}

type totalsResult struct {
	totalAC, totalSubmit, totalWA, totalCE, platformCount int
	detailAC, detailSubmit, acSubmits                     int
}

func lifetimeTotals(platforms []PlatformTotal) totalsResult {
	var result totalsResult
	for _, platform := range platforms {
		ac := platform.Solved
		if platform.Platform == "LEETCODE" {
			if platform.TotalAC > ac {
				ac = platform.TotalAC
			}
		} else {
			result.detailAC += int(platform.Solved)
			result.detailSubmit += int(platform.Solved)
			result.acSubmits += int(platform.ACSubmit)
		}
		result.totalAC += int(ac)
		if ac > 0 {
			result.platformCount++
		}
		if platform.Platform == "LEETCODE" {
			result.totalSubmit += int(platform.TotalSubmit)
			result.acSubmits += int(platform.ACSubmit)
		} else {
			result.totalSubmit += int(platform.TotalSubmit)
		}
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
		if event.Verdict == "AC" {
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
	signals.MaxAcIn1h = maxInWindow(events, time.Hour, func(e Event) bool { return e.Verdict == "AC" })
	signals.MaxWAIn1h = maxInWindow(events, time.Hour, func(e Event) bool { return e.Verdict == "WA" })
	signals.MaxWAIn5m = maxInWindow(events, 5*time.Minute, func(e Event) bool { return e.Verdict == "WA" })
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
		if event.Verdict == "AC" {
			dayAC[day]++
		}
		if event.Verdict == "WA" {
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
		state, ok := states[event.ProblemKey]
		if !ok {
			state = &problemState{first: true}
			states[event.ProblemKey] = state
		}
		if event.Verdict == "AC" {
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
		} else if event.Verdict == "WA" {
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
		if event.Verdict != "AC" {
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
