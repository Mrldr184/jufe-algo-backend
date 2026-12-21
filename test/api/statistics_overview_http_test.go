package api_test

// L3 HTTP：GET /api/users/{id}/statistics/overview 的六项数值、上期对比与权限。

import (
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/test/testutil"
)

type overviewComparisonResponse struct {
	AcSubmits         int      `json:"ac_submits"`
	PreviousAcSubmits int      `json:"previous_ac_submits"`
	Delta             int      `json:"delta"`
	DeltaPercent      *float64 `json:"delta_percent"`
	Direction         string   `json:"direction"`
}

type overviewResponse struct {
	UserID               string                     `json:"user_id"`
	CareerAcSubmits      int                        `json:"career_ac_submits"`
	CareerSolvedProblems int                        `json:"career_solved_problems"`
	TodayAcSubmits       int                        `json:"today_ac_submits"`
	Year                 overviewComparisonResponse `json:"year"`
	Month                overviewComparisonResponse `json:"month"`
	Week                 overviewComparisonResponse `json:"week"`
	Availability         struct {
		SubmitHistoryAvailable bool     `json:"submit_history_available"`
		AcDetailAvailable      bool     `json:"ac_detail_available"`
		ExcludedPlatforms      []string `json:"excluded_platforms"`
	} `json:"availability"`
}

type seededOverviewSubmission struct {
	key, verdict string
	at           time.Time
}

func overviewShanghaiStart(year int, month time.Month, day int) time.Time {
	zone := time.FixedZone("Asia/Shanghai", 8*60*60)
	return time.Date(year, month, day, 0, 0, 0, 0, zone)
}

func overviewWindows(now time.Time) (today, week, month, year, prevWeek, prevMonth, prevYear time.Time) {
	local := now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	today = overviewShanghaiStart(local.Year(), local.Month(), local.Day())
	weekday := (int(local.Weekday()) + 6) % 7
	week = today.AddDate(0, 0, -weekday)
	month = overviewShanghaiStart(local.Year(), local.Month(), 1)
	year = overviewShanghaiStart(local.Year(), 1, 1)
	prevWeek = week.AddDate(0, 0, -7)
	prevMonth = month.AddDate(0, -1, 0)
	prevYear = year.AddDate(-1, 0, 0)
	return
}

func countOverviewAC(rows []seededOverviewSubmission, from, to time.Time, endInclusive bool) int {
	count := 0
	for _, row := range rows {
		if row.verdict != "AC" || row.at.Before(from) {
			continue
		}
		if endInclusive {
			if row.at.After(to) {
				continue
			}
		} else if !row.at.Before(to) {
			continue
		}
		count++
	}
	return count
}

func requireOverviewComparison(t *testing.T, label string, got overviewComparisonResponse, current, previous int) {
	t.Helper()
	delta := current - previous
	wantDirection := "FLAT"
	if delta > 0 {
		wantDirection = "UP"
	} else if delta < 0 {
		wantDirection = "DOWN"
	}
	if got.AcSubmits != current || got.PreviousAcSubmits != previous || got.Delta != delta || got.Direction != wantDirection {
		t.Fatalf("%s = %+v, want current=%d previous=%d delta=%d direction=%s",
			label, got, current, previous, delta, wantDirection)
	}
	if previous == 0 {
		if got.DeltaPercent != nil {
			t.Fatalf("%s delta_percent = %v, want null when previous is 0", label, *got.DeltaPercent)
		}
		return
	}
	wantPercent := math.Round(float64(delta)/float64(previous)*1000) / 10
	if got.DeltaPercent == nil || math.Abs(*got.DeltaPercent-wantPercent) > 0.0001 {
		t.Fatalf("%s delta_percent = %v, want %v", label, got.DeltaPercent, wantPercent)
	}
}

func TestStatisticsOverviewHTTP(t *testing.T) {
	_ = testutil.RequirePostgres(t, "主页个人统计总览 HTTP")
	f := newW4PermFixture(t)
	now := time.Now().UTC()
	// 力扣只写官方汇总快照：生涯含它，窗口不含它。
	f.exec(t, `INSERT INTO ojdata.platform_snapshots (user_id, platform, observed_at, total_ac, ac_submits, total_submits)
		VALUES ($1::uuid, 'LEETCODE', $2, 5, 7, 20)`, f.users.leader, now)
	rows := []seededOverviewSubmission{
		{"ov-1", "AC", now.Add(-10 * time.Minute)},
		{"ov-2", "AC", now.Add(-20 * time.Minute)},
		{"ov-3", "WRONG_ANSWER", now.Add(-15 * time.Minute)},
		{"ov-4", "AC", now.Add(-8 * 24 * time.Hour)},
		{"ov-5", "AC", now.Add(-16 * 24 * time.Hour)},
		{"ov-6", "AC", now.Add(-40 * 24 * time.Hour)},
		{"ov-7", "AC", now.AddDate(-1, 0, 0)},
		{"ov-8", "AC", now.Add(-400 * 24 * time.Hour)},
	}
	for _, row := range rows {
		f.exec(t, `INSERT INTO ojdata.submissions
			(id, user_id, platform, external_submit_id, problem_key, problem_name, verdict, language, submitted_at, contest_id)
			VALUES ($1::uuid, $2::uuid, 'CODEFORCES', $3, $4, $4, $5, 'cpp', $6, '')`,
			uuid.NewString(), f.users.leader, "ext-"+row.key, row.key, row.verdict, row.at)
	}
	resp, payload := f.doAs(t, "leader", http.MethodGet,
		"/api/users/"+f.users.leader+"/statistics/overview", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var got overviewResponse
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode overview: %v (%s)", err, payload)
	}
	if got.UserID != f.users.leader {
		t.Fatalf("user_id = %q, want %q", got.UserID, f.users.leader)
	}
	distinctAC := map[string]bool{}
	for _, row := range rows {
		if row.verdict == "AC" {
			distinctAC[row.key] = true
		}
	}
	today, week, month, year, prevWeek, prevMonth, prevYear := overviewWindows(time.Now())
	nowLocal := time.Now()
	if got.CareerAcSubmits != len(distinctAC)+7 {
		t.Fatalf("career_ac_submits = %d, want %d (submissions + LeetCode snapshot ac_submits)", got.CareerAcSubmits, len(distinctAC)+7)
	}
	if got.CareerSolvedProblems != len(distinctAC)+5 {
		t.Fatalf("career_solved_problems = %d, want %d (submissions + LeetCode snapshot total_ac)", got.CareerSolvedProblems, len(distinctAC)+5)
	}
	if want := countOverviewAC(rows, today, nowLocal, true); got.TodayAcSubmits != want {
		t.Fatalf("today_ac_submits = %d, want %d", got.TodayAcSubmits, want)
	}
	requireOverviewComparison(t, "year", got.Year, countOverviewAC(rows, year, nowLocal, true), countOverviewAC(rows, prevYear, year, false))
	requireOverviewComparison(t, "month", got.Month, countOverviewAC(rows, month, nowLocal, true), countOverviewAC(rows, prevMonth, month, false))
	requireOverviewComparison(t, "week", got.Week, countOverviewAC(rows, week, nowLocal, true), countOverviewAC(rows, prevWeek, week, false))
	if !got.Availability.SubmitHistoryAvailable || !got.Availability.AcDetailAvailable ||
		len(got.Availability.ExcludedPlatforms) != 1 || got.Availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Fatalf("availability = %+v, want history/ac detail available and LEETCODE excluded", got.Availability)
	}

	resp, payload = f.doAs(t, "other", http.MethodGet, "/api/users/"+f.users.leader+"/statistics/overview", nil)
	requireW4Problem(t, resp, payload, http.StatusForbidden, "PERMISSION_DENIED")
	for _, role := range []string{"assistant", "teacher", "admin"} {
		resp, payload = f.doAs(t, role, http.MethodGet, "/api/users/"+f.users.leader+"/statistics/overview", nil)
		requireW4Status(t, resp, payload, http.StatusOK)
	}
	resp, payload = f.doAnonymous(t, http.MethodGet, "/api/users/"+f.users.leader+"/statistics/overview", nil)
	requireW4Problem(t, resp, payload, http.StatusUnauthorized, "UNAUTHENTICATED")
	resp, payload = f.doAs(t, "leader", http.MethodGet, "/api/users/not-a-uuid/statistics/overview", nil)
	requireW4Status(t, resp, payload, http.StatusBadRequest)
}
