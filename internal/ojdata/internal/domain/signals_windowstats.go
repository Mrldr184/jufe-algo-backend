package domain

// Sliding-window, daily and streak aggregates for achievement signals
// (SIGNALS-SPEC §2). Pure functions only: no IO and no package-level state.

import (
	"sort"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
)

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
