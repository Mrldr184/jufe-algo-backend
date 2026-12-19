package domain

// Contest/calendar/ranking pure rules (《数据从哪里来》, 《数据长什么样》).

import (
	"cmp"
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

// ContestFinished reports whether a contest is in the finished bucket at the
// snapshot: end_at is set and strictly before it. end_at == snapshot is RUNNING.
func ContestFinished(endAt *time.Time, snapshot time.Time) bool {
	return endAt != nil && endAt.Before(snapshot)
}

// ContestSortKey is the part of a contest that decides the C0 list order.
type ContestSortKey struct {
	StartAt time.Time
	EndAt   *time.Time
	ID      string
}

// CompareContestOrder compares two contests in the C0 order at snapshot:
// not-finished rows first by start_at ASC then id ASC, finished rows last by
// start_at DESC then id DESC. It mirrors the ListContests ORDER BY.
func CompareContestOrder(a, b ContestSortKey, snapshot time.Time) int {
	aFinished, bFinished := ContestFinished(a.EndAt, snapshot), ContestFinished(b.EndAt, snapshot)
	if aFinished != bFinished {
		if aFinished {
			return 1
		}
		return -1
	}
	if c := compareInstant(a.StartAt, b.StartAt); c != 0 {
		if aFinished {
			return -c
		}
		return c
	}
	byID := cmp.Compare(a.ID, b.ID)
	if aFinished {
		return -byID
	}
	return byID
}

// CalendarSortKey is the part of a calendar row that decides the C0 list order.
type CalendarSortKey struct {
	StartAt    time.Time
	EndAt      time.Time
	Platform   string
	ExternalID string
}

// CalendarFinished reports whether a calendar row is in the finished bucket at
// the snapshot (end_at is NOT NULL in that table; equal is still RUNNING).
func CalendarFinished(endAt, snapshot time.Time) bool { return endAt.Before(snapshot) }

// CompareCalendarOrder compares two calendar rows in the C0 order at snapshot:
// not-finished rows by (start_at, platform, external id) ASC, finished rows by
// the same triple DESC. It mirrors the ListCalendar ORDER BY.
func CompareCalendarOrder(a, b CalendarSortKey, snapshot time.Time) int {
	aFinished, bFinished := CalendarFinished(a.EndAt, snapshot), CalendarFinished(b.EndAt, snapshot)
	if aFinished != bFinished {
		if aFinished {
			return 1
		}
		return -1
	}
	c := compareInstant(a.StartAt, b.StartAt)
	if c == 0 {
		c = cmp.Compare(a.Platform, b.Platform)
	}
	if c == 0 {
		c = cmp.Compare(a.ExternalID, b.ExternalID)
	}
	if aFinished {
		return -c
	}
	return c
}

func compareInstant(a, b time.Time) int {
	if a.Before(b) {
		return -1
	}
	if a.After(b) {
		return 1
	}
	return 0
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
