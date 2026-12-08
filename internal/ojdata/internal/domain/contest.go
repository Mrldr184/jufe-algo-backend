package domain

// Contest/calendar/ranking pure rules (08 §2.16/§2.20, 07 §3.6).

import (
	"strings"
	"time"

	"jufe-algo/internal/platform/problem"
)

// Contest phases are computed values (never stored).
const (
	PhaseUpcoming = "UPCOMING"
	PhaseRunning  = "RUNNING"
	PhaseFinished = "FINISHED"
)

// ContestPhase derives the phase from start/end (end nil = running/unknown end).
func ContestPhase(startAt time.Time, endAt *time.Time, now time.Time) string {
	if now.Before(startAt) {
		return PhaseUpcoming
	}
	if endAt == nil || !now.After(*endAt) {
		return PhaseRunning
	}
	return PhaseFinished
}

// ValidPhase reports whether phase is a known filter value.
func ValidPhase(phase string) bool {
	switch strings.ToUpper(strings.TrimSpace(phase)) {
	case PhaseUpcoming, PhaseRunning, PhaseFinished:
		return true
	}
	return false
}

// CalendarPhase derives the phase for a calendar row (end_at NOT NULL there).
func CalendarPhase(startAt, endAt time.Time, now time.Time) string {
	return ContestPhase(startAt, &endAt, now)
}

// ErrInvalidScope is returned for a scope/scope_id mismatch (contract 400).
var ErrInvalidScope = problem.ErrInvalid("scope=CLASS/TEAM 必须给 scope_id；scope=GLOBAL 不得给 scope_id。")

// ValidateRankingScope enforces the same rule as the DB CHECK on snapshots.
func ValidateRankingScope(scope, scopeID string) error {
	switch strings.ToUpper(strings.TrimSpace(scope)) {
	case "GLOBAL":
		if scopeID != "" {
			return ErrInvalidScope
		}
	case "CLASS", "TEAM":
		if scopeID == "" {
			return ErrInvalidScope
		}
	default:
		return problem.ErrInvalid("scope 必须是 GLOBAL/CLASS/TEAM。")
	}
	return nil
}

// ValidRankingPeriod reports whether period is CAREER or WEEK.
func ValidRankingPeriod(period string) bool {
	switch strings.ToUpper(strings.TrimSpace(period)) {
	case "CAREER", "WEEK":
		return true
	}
	return false
}
