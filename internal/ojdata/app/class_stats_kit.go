package app

// Class statistics kit (W3b-02, 《统计怎么算》 class_detail  #3).
//
// These are the contract-shape-independent pieces of GET /api/classes/{id}/statistics:
// member eligibility comes from ORG's app Reader, the class ranking/totals reuse
// the ranking read model (RankClass SQL), and the 365-day series is generated here
// with explicit availability semantics (LeetCode is aggregate-only and must NOT be
// rendered as a zero line: the client shows "no complete history" instead).
//
// The HTTP shape (members/daily_series/teams) is intentionally NOT defined here
// while task-63 extends the contract; only the reusable machinery lives in this file.

import (
	"context"
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/platform/problem"
)

// ClassBrief is the minimal class projection needed by stats (ORG app Reader shape).
type ClassBrief struct {
	ID     string
	Name   string
	Type   string // ADMIN / ELECTIVE
	Status string // ACTIVE / ARCHIVED
}

// ClassMemberSource resolves a class and its current member user ids through ORG.
//
// Implemented by an adapter over internal/org/app Reader in the composition root
// (OJD must not read org.memberships directly).
type ClassMemberSource interface {
	ClassBrief(ctx context.Context, classID string) (ClassBrief, bool, error)
	ListClassMembers(ctx context.Context, classID, classType string) ([]string, error)
}

// ClassRanking is the narrow slice of RankingRepo used by class statistics.
type ClassRanking interface {
	RankClass(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]RankSourceRow, error)
}

// DailyPoint is one zero-filled day of the 365-day series (Asia/Shanghai date).
type DailyPoint struct {
	Date        string `json:"date"`
	AC          int    `json:"ac"`
	ActiveUsers int    `json:"active_users"`
}

// DailyAvailability tells the client whether the series is complete.
//
// LeetCode has no trustworthy per-day AC history (aggregate-only platform), so a
// complete-stream series explicitly declares what was excluded instead of silently
// drawing zeros. Contract task-63 is expected to carry this as availability info.
type DailyAvailability struct {
	// IncludesAggregateOnly is false: aggregate-only platforms are excluded.
	IncludesAggregateOnly bool `json:"includes_aggregate_only"`
	// ExcludedPlatforms lists platforms left out of the series (e.g. LEETCODE).
	ExcludedPlatforms []string `json:"excluded_platforms,omitempty"`
}

// ClassDailySeries is the zero-filled series plus its availability declaration.
type ClassDailySeries struct {
	Points       []DailyPoint      `json:"points"`
	Availability DailyAvailability `json:"availability"`
}

// ClassSummary is the aggregate block shared by class statistics.
type ClassSummary struct {
	Members       int
	TotalAC       int
	WeekAC        int
	AvgAC         float64
	ActiveMembers int
}

// CompleteStreamAvailability is the availability of a complete-stream-only series.
func CompleteStreamAvailability() DailyAvailability {
	return DailyAvailability{IncludesAggregateOnly: false, ExcludedPlatforms: ojcatalog.AggregateOnlyCodes()}
}

// ZeroFillDailySeries builds exactly `days` points ending at `end` (Shanghai date),
// filling missing days with 0. Counts are keyed by Shanghai date "2006-01-02".
//
// Zero fill is about gaps in complete-stream data; it is NOT used to fake
// aggregate-only platforms — callers pass CompleteStreamAvailability with it so the
// client can distinguish "0 AC that day" from "no trustworthy daily data".
func ZeroFillDailySeries(end time.Time, days int, counts map[string]int, active map[string]int) ClassDailySeries {
	if days <= 0 {
		days = 365
	}
	shanghai := time.FixedZone("Asia/Shanghai", 8*60*60)
	endLocal := end.In(shanghai)
	endDate := time.Date(endLocal.Year(), endLocal.Month(), endLocal.Day(), 0, 0, 0, 0, shanghai)
	points := make([]DailyPoint, 0, days)
	for offset := days - 1; offset >= 0; offset-- {
		day := endDate.AddDate(0, 0, -offset)
		key := day.Format("2006-01-02")
		points = append(points, DailyPoint{
			Date: key, AC: counts[key], ActiveUsers: active[key],
		})
	}
	return ClassDailySeries{Points: points, Availability: CompleteStreamAvailability()}
}

// SummarizeClass aggregates the ranking rows for one class.
//
// Same口径 as team statistics: Score = career AC (LeetCode GREATEST), WeekScore =
// this-week distinct AC excluding LeetCode, active = submitted since Shanghai Monday.
func SummarizeClass(rows []RankSourceRow, weekStart time.Time) ClassSummary {
	summary := ClassSummary{Members: len(rows)}
	for _, row := range rows {
		summary.TotalAC += int(row.Score)
		summary.WeekAC += int(row.WeekScore)
		if row.LastSubmit != nil && !row.LastSubmit.Before(weekStart) {
			summary.ActiveMembers++
		}
	}
	if summary.Members > 0 {
		summary.AvgAC = float64(summary.TotalAC) / float64(summary.Members)
	}
	return summary
}

// LoadClass resolves the class and its members through ORG (unknown -> NOT_FOUND).
func LoadClass(ctx context.Context, source ClassMemberSource, classID string) (ClassBrief, []string, error) {
	brief, ok, err := source.ClassBrief(ctx, classID)
	if err != nil {
		return ClassBrief{}, nil, err
	}
	if !ok {
		return ClassBrief{}, nil, problem.ErrNotFound("班级不存在。")
	}
	members, err := source.ListClassMembers(ctx, brief.ID, brief.Type)
	if err != nil {
		return ClassBrief{}, nil, err
	}
	return brief, members, nil
}
