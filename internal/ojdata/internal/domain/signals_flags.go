package domain

// Boolean achievement flags derived from the submission stream
// (SIGNALS-SPEC §2). Pure functions only. The single-pass event order is
// preserved exactly as before the split: the "first event" and "previous event"
// rules depend on it.

import (
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
)

// computeFlags fills the event-based boolean flags.
func computeFlags(signals *achievement.Signals, events []Event) {
	state := flagsState{problems: make(map[string]*problemState)}
	for i := range events {
		state.apply(signals, events[i], i)
	}
	signals.ThreeLoveLetterDays = loveLetterDays(events)
	signals.MidnightSubmitCount = midnightCount(events)
}

// problemState is the running history of one problem key.
type problemState struct {
	waCount, consecutiveFail int
	firstACAt, firstWAAt     *time.Time
	first                    bool
}

// flagsState is the cross-event memory needed by the flag rules.
type flagsState struct {
	problems map[string]*problemState
	prevAny  *time.Time
	prevAC   *time.Time
}

// apply folds one event into the per-problem and cross-event flag state.
func (s *flagsState) apply(signals *achievement.Signals, event Event, index int) {
	at := event.At
	// G#14 凌晨四点的武汉: any submission inside [04:00, 05:00) Asia/Shanghai
	// counts, regardless of verdict (the rule says 提交, not AC).
	if at.In(Shanghai).Hour() == 4 {
		signals.SubmitAt4 = true
	}
	problem := s.problemState(event.ProblemKey)
	switch event.Verdict {
	case verdictAC:
		s.applyAC(signals, problem, at, index)
	case verdictWrongAnswer:
		applyWA(problem, at)
	}
	problem.first = false
	s.prevAny = &at
}

// problemState returns the running state for a key, creating the first-entry mark.
func (s *flagsState) problemState(key string) *problemState {
	state, ok := s.problems[key]
	if !ok {
		state = &problemState{first: true}
		s.problems[key] = state
	}
	return state
}

// applyAC applies the AC-side rules and advances the last-AC marker.
func (s *flagsState) applyAC(signals *achievement.Signals, problem *problemState, at time.Time, index int) {
	applyFirstACFlags(signals, problem)
	applyWAGapFlags(signals, problem, at)
	s.applyReturnFlags(signals, at, index)
	markClockFlags(signals, at)
	s.prevAC = &at
	problem.consecutiveFail = 0
}

// applyFirstACFlags covers the "first try" and "many WAs before AC" rules.
func applyFirstACFlags(signals *achievement.Signals, problem *problemState) {
	if problem.first && problem.waCount == 0 {
		signals.FirstTryAC = true
	}
	if problem.waCount >= 10 {
		signals.HadWA10ThenAC = true
	}
	if problem.consecutiveFail >= 7 {
		signals.HadWA7ThenAC = true
	}
}

// applyWAGapFlags measures the first-WA to AC gap for one problem.
func applyWAGapFlags(signals *achievement.Signals, problem *problemState, at time.Time) {
	if problem.firstWAAt == nil {
		return
	}
	gap := at.Sub(*problem.firstWAAt)
	signals.WAtoACOver24h = signals.WAtoACOver24h || gap > 24*time.Hour
	signals.WAtoACOver30d = signals.WAtoACOver30d || gap > 30*24*time.Hour
	signals.WAtoACOver100d = signals.WAtoACOver100d || gap > 100*24*time.Hour
}

// applyReturnFlags covers coming back after inactivity between any two events.
func (s *flagsState) applyReturnFlags(signals *achievement.Signals, at time.Time, index int) {
	if s.prevAny != nil && index > 0 && at.Sub(*s.prevAny) > 30*24*time.Hour {
		signals.Retirement30dThenAC = true
	}
	if s.prevAny != nil && at.Sub(*s.prevAny) >= 14*24*time.Hour {
		signals.NoSubmit14dThenAC = true
	}
	if s.prevAC != nil && at.Sub(*s.prevAC) > 30*24*time.Hour {
		signals.NoAC30dThenAC = true
	}
}

// applyWA records one wrong answer for a problem.
func applyWA(problem *problemState, at time.Time) {
	problem.waCount++
	problem.consecutiveFail++
	if problem.firstWAAt == nil {
		problem.firstWAAt = &at
	}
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
