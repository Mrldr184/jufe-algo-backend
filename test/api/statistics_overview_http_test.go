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

type overviewSubmitComparisonResponse struct {
	Submits         int      `json:"submits"`
	PreviousSubmits int      `json:"previous_submits"`
	Delta           int      `json:"delta"`
	DeltaPercent    *float64 `json:"delta_percent"`
	Direction       string   `json:"direction"`
}

type overviewSubmitsResponse struct {
	Career int                              `json:"career"`
	Today  int                              `json:"today"`
	Year   overviewSubmitComparisonResponse `json:"year"`
	Month  overviewSubmitComparisonResponse `json:"month"`
	Week   overviewSubmitComparisonResponse `json:"week"`
}

type overviewResponse struct {
	UserID               string                     `json:"user_id"`
	CareerAcSubmits      int                        `json:"career_ac_submits"`
	CareerSolvedProblems int                        `json:"career_solved_problems"`
	TodayAcSubmits       int                        `json:"today_ac_submits"`
	Year                 overviewComparisonResponse `json:"year"`
	Month                overviewComparisonResponse `json:"month"`
	Week                 overviewComparisonResponse `json:"week"`
	Submits              overviewSubmitsResponse    `json:"submits"`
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

// countOverviewSubmits counts every verdict: submits includes all submissions.
func countOverviewSubmits(rows []seededOverviewSubmission, from, to time.Time, endInclusive bool) int {
	count := 0
	for _, row := range rows {
		if row.at.Before(from) {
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

func requireOverviewSubmitComparison(t *testing.T, label string, got overviewSubmitComparisonResponse, current, previous int) {
	t.Helper()
	delta := current - previous
	wantDirection := "FLAT"
	if delta > 0 {
		wantDirection = "UP"
	} else if delta < 0 {
		wantDirection = "DOWN"
	}
	if got.Submits != current || got.PreviousSubmits != previous || got.Delta != delta || got.Direction != wantDirection {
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
	if got.Submits.Career != len(rows)+20 {
		t.Fatalf("submits.career = %d, want %d (all submission rows + LeetCode snapshot total_submits=20)",
			got.Submits.Career, len(rows)+20)
	}
	if got.Submits.Today != countOverviewSubmits(rows, today, nowLocal, true) {
		t.Fatalf("submits.today = %d, want %d", got.Submits.Today, countOverviewSubmits(rows, today, nowLocal, true))
	}
	requireOverviewSubmitComparison(t, "year submits", got.Submits.Year,
		countOverviewSubmits(rows, year, nowLocal, true), countOverviewSubmits(rows, prevYear, year, false))
	requireOverviewSubmitComparison(t, "month submits", got.Submits.Month,
		countOverviewSubmits(rows, month, nowLocal, true), countOverviewSubmits(rows, prevMonth, month, false))
	requireOverviewSubmitComparison(t, "week submits", got.Submits.Week,
		countOverviewSubmits(rows, week, nowLocal, true), countOverviewSubmits(rows, prevWeek, week, false))
	if !got.Availability.SubmitHistoryAvailable || !got.Availability.AcDetailAvailable ||
		len(got.Availability.ExcludedPlatforms) != 1 || got.Availability.ExcludedPlatforms[0] != "LEETCODE" {
		t.Fatalf("availability = %+v, want history/ac detail available and LEETCODE excluded", got.Availability)
	}

	// 零数据用户：0 是真实值，不是 null；上期为 0 时 delta_percent 必须为 null，direction FLAT。
	resp, payload = f.doAs(t, "member", http.MethodGet, "/api/users/"+f.users.member+"/statistics/overview", nil)
	requireW4Status(t, resp, payload, http.StatusOK)
	var zero overviewResponse
	if err := json.Unmarshal(payload, &zero); err != nil {
		t.Fatalf("decode zero overview: %v (%s)", err, payload)
	}
	if zero.UserID != f.users.member || zero.Submits.Career != 0 || zero.Submits.Today != 0 {
		t.Fatalf("zero user = %s submits career/today %d/%d, want member/0/0", zero.UserID, zero.Submits.Career, zero.Submits.Today)
	}
	for _, item := range []struct {
		label string
		got   overviewSubmitComparisonResponse
	}{
		{"year", zero.Submits.Year}, {"month", zero.Submits.Month}, {"week", zero.Submits.Week},
	} {
		if item.got.Submits != 0 || item.got.PreviousSubmits != 0 || item.got.Delta != 0 ||
			item.got.Direction != "FLAT" || item.got.DeltaPercent != nil {
			t.Fatalf("zero user %s submits = %+v, want 0/0 delta 0 FLAT null percent", item.label, item.got)
		}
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
