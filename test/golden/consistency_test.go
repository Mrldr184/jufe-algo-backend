package golden_test

// W3b-08 — cross-interface metric consistency (profile/rank/class/team/export).
//
// The same read model feeds four surfaces; this test asserts they agree instead of
// trusting each response in isolation:
//   personal /statistics  == ranking GLOBAL row == class member row == team rows
//   class summary         == sum(member rows) == sum(CLASS ranking rows)
//   team summary          == sum(TEAM ranking rows)
//   class team block      == the team's own /statistics response
// The export leg was moved out of this golden stack (it does not assemble the EXP
// module/River worker) to test/e2e/w7_export_consistency_test.go, which compares the
// same statistics numbers with the CSV produced by the real export pipeline.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// consistencyStatistics mirrors the three-metric contract (《统计怎么算》): the period's
// 已解决题数 / AC 次数 / 提交次数. The retired career_ac / period_ac / period_submits /
// period_ac_rate members are gone; decoding into this struct would leave them at
// zero if they ever came back, so the golden documents below pin the exact shape.
type consistencyStatistics struct {
	SolvedProblems int     `json:"solved_problems"`
	ACSubmits      int     `json:"ac_submits"`
	Submits        int     `json:"submits"`
	LastSubmitAt   *string `json:"last_submit_at"`
}

type consistencyRankingRow struct {
	UserID       string  `json:"user_id"`
	Score        int     `json:"score"`
	WeekScore    *int    `json:"week_score"`
	LastSubmitAt *string `json:"last_submit_at"`
}

type consistencyRankingPage struct {
	Items []consistencyRankingRow `json:"items"`
}

type consistencyClass struct {
	MemberCount int     `json:"member_count"`
	TotalAC     int     `json:"total_ac"`
	WeekAC      int     `json:"week_ac"`
	AvgAC       float64 `json:"avg_ac"`
	Members     []struct {
		UserID       string  `json:"user_id"`
		TotalAC      int     `json:"total_ac"`
		WeekAC       int     `json:"week_ac"`
		LastSubmitAt *string `json:"last_submit_at"`
	} `json:"members"`
	Teams []struct {
		TeamID  string  `json:"team_id"`
		Members int     `json:"members"`
		TotalAC int     `json:"total_ac"`
		WeekAC  int     `json:"week_ac"`
		AvgAC   float64 `json:"avg_ac"`
	} `json:"teams"`
}

type consistencyTeam struct {
	Members       int     `json:"members"`
	TotalAC       int     `json:"total_ac"`
	WeekAC        int     `json:"week_ac"`
	AvgAC         float64 `json:"avg_ac"`
	ActiveMembers *int    `json:"active_members"`
}

func decodeResponse[T any](t *testing.T, status int, body []byte, path string) T {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body=%s", path, status, body)
	}
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode %s: %v (%s)", path, err, body)
	}
	return out
}

func TestCrossInterfaceConsistency(t *testing.T) {
	stack := requireStack(t)
	userPath := "/api/users/" + userAlice

	career := getDecoded[consistencyStatistics](t, stack, userPath+"/statistics?period=career")
	week := getDecoded[consistencyStatistics](t, stack, userPath+"/statistics?period=week")
	// 《统计怎么算》 保序：逐平台由构造保证，加法保序 → 每个周期都必须满足
	// solved <= ac_submits <= submits. 任何页面出现「已解决 > 提交」都是回归。
	for _, period := range []string{"today", "week", "month", "year", "career"} {
		got := getDecoded[consistencyStatistics](t, stack, userPath+"/statistics?period="+period)
		assertThreeMetricOrder(t, period, got)
	}

	globalCareer := getDecoded[consistencyRankingPage](t, stack,
		"/api/rankings?scope=GLOBAL&period=CAREER&limit=20")
	globalWeek := getDecoded[consistencyRankingPage](t, stack,
		"/api/rankings?scope=GLOBAL&period=WEEK&limit=20")
	careerRow := findRankingRow(t, globalCareer.Items, userAlice)
	weekRow := findRankingRow(t, globalWeek.Items, userAlice)
	if careerRow.Score != career.SolvedProblems {
		t.Fatalf("career solved_problems: statistics=%d ranking=%d", career.SolvedProblems, careerRow.Score)
	}
	if weekRow.WeekScore == nil || *weekRow.WeekScore != week.SolvedProblems {
		t.Fatalf("week solved_problems: statistics=%d ranking=%v", week.SolvedProblems, weekRow.WeekScore)
	}
	if !sameInstant(career.LastSubmitAt, careerRow.LastSubmitAt) {
		t.Fatalf("last_submit_at: statistics=%v ranking=%v", deref(career.LastSubmitAt), deref(careerRow.LastSubmitAt))
	}

	// Class c1: member row and summary must agree with the personal/ranking views.
	class := getDecoded[consistencyClass](t, stack, "/api/classes/"+classC1+"/statistics")
	var aliceMember *struct {
		UserID       string  `json:"user_id"`
		TotalAC      int     `json:"total_ac"`
		WeekAC       int     `json:"week_ac"`
		LastSubmitAt *string `json:"last_submit_at"`
	}
	var classTotal, classWeek int
	for i := range class.Members {
		classTotal += class.Members[i].TotalAC
		classWeek += class.Members[i].WeekAC
		if class.Members[i].UserID == userAlice {
			aliceMember = &class.Members[i]
		}
	}
	if aliceMember == nil {
		t.Fatalf("alice missing from class members")
	}
	if aliceMember.TotalAC != career.SolvedProblems || aliceMember.WeekAC != week.SolvedProblems {
		t.Fatalf("class member row = %d/%d, statistics = %d/%d",
			aliceMember.TotalAC, aliceMember.WeekAC, career.SolvedProblems, week.SolvedProblems)
	}
	if class.MemberCount != len(class.Members) || class.TotalAC != classTotal || class.WeekAC != classWeek {
		t.Fatalf("class summary = members %d total %d week %d, rows = %d/%d/%d",
			class.MemberCount, class.TotalAC, class.WeekAC, len(class.Members), classTotal, classWeek)
	}
	assertAvg(t, "class", class.AvgAC, classTotal, class.MemberCount)

	classRanking := getDecoded[consistencyRankingPage](t, stack,
		"/api/rankings?scope=CLASS&scope_id="+classC1+"&period=CAREER&limit=20")
	var rankTotal, rankWeek int
	for _, row := range classRanking.Items {
		rankTotal += row.Score
		if row.WeekScore != nil {
			rankWeek += *row.WeekScore
		}
	}
	if rankTotal != class.TotalAC || rankWeek != class.WeekAC {
		t.Fatalf("class ranking sum = %d/%d, class statistics = %d/%d",
			rankTotal, rankWeek, class.TotalAC, class.WeekAC)
	}

	// Team Alpha: /teams/{id}/statistics == TEAM ranking rows == class team block.
	team := getDecoded[consistencyTeam](t, stack, "/api/teams/"+teamAlpha+"/statistics")
	teamRanking := getDecoded[consistencyRankingPage](t, stack,
		"/api/rankings?scope=TEAM&scope_id="+teamAlpha+"&period=CAREER&limit=20")
	var teamTotal, teamWeek int
	for _, row := range teamRanking.Items {
		teamTotal += row.Score
		if row.WeekScore != nil {
			teamWeek += *row.WeekScore
		}
	}
	if team.Members != len(teamRanking.Items) || team.TotalAC != teamTotal || team.WeekAC != teamWeek {
		t.Fatalf("team statistics = members %d total %d week %d, ranking rows = %d/%d/%d",
			team.Members, team.TotalAC, team.WeekAC, len(teamRanking.Items), teamTotal, teamWeek)
	}
	assertAvg(t, "team", team.AvgAC, teamTotal, team.Members)

	var classTeam *struct {
		TeamID  string  `json:"team_id"`
		Members int     `json:"members"`
		TotalAC int     `json:"total_ac"`
		WeekAC  int     `json:"week_ac"`
		AvgAC   float64 `json:"avg_ac"`
	}
	for i := range class.Teams {
		if class.Teams[i].TeamID == teamAlpha {
			classTeam = &class.Teams[i]
		}
	}
	if classTeam == nil {
		t.Fatalf("team Alpha missing from class c1 teams block")
	}
	if classTeam.Members != team.Members || classTeam.TotalAC != team.TotalAC ||
		classTeam.WeekAC != team.WeekAC || classTeam.AvgAC != team.AvgAC {
		t.Fatalf("class team block = %+v, team statistics = %+v", *classTeam, team)
	}

	// Today AC must equal the heatmap's 2026-12-08 AC point (Asia/Shanghai day).
	today := getDecoded[consistencyStatistics](t, stack, userPath+"/statistics?period=today")
	heatmap := getDecoded[consistencyHeatmap](t, stack,
		userPath+"/statistics/heatmap?from=2026-12-08&to=2026-12-08&mode=ac")
	if len(heatmap.Days) != 1 || heatmap.Days[0].AC == nil || *heatmap.Days[0].AC != today.SolvedProblems {
		t.Fatalf("today solved_problems=%d, heatmap=%+v", today.SolvedProblems, heatmap.Days)
	}

	// Export leg: test/e2e/w7_export_consistency_test.go（G-25）在同一 seed 用户上断言
	// statistics week/career 与导出 CSV 的行数/AC distinct 一致；本 golden 栈未装配
	// EXP 模块与 River worker，不能在这里伪造一次导出。
}

type consistencyHeatmap struct {
	Days []struct {
		Date string `json:"date"`
		AC   *int   `json:"ac"`
	} `json:"days"`
}

func getDecoded[T any](t *testing.T, stack *goldenStack, path string) T {
	t.Helper()
	status, body := stack.get(t, path)
	return decodeResponse[T](t, status, body, path)
}

func findRankingRow(t *testing.T, rows []consistencyRankingRow, userID string) consistencyRankingRow {
	t.Helper()
	for _, row := range rows {
		if row.UserID == userID {
			return row
		}
	}
	t.Fatalf("user %s not found in ranking rows", userID)
	return consistencyRankingRow{}
}

// assertThreeMetricOrder pins 《统计怎么算》 on every period: the three numbers can never
// be inverted (solved <= ac_submits <= submits), so no page can show「已解决 > 提交」.
func assertThreeMetricOrder(t *testing.T, period string, got consistencyStatistics) {
	t.Helper()
	if got.SolvedProblems > got.ACSubmits || got.ACSubmits > got.Submits {
		t.Fatalf("%s 三数倒挂：solved_problems=%d ac_submits=%d submits=%d（《统计怎么算》 保序）",
			period, got.SolvedProblems, got.ACSubmits, got.Submits)
	}
}

func deref(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func sameInstant(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	parsedA, errA := time.Parse(time.RFC3339Nano, *a)
	parsedB, errB := time.Parse(time.RFC3339Nano, *b)
	if errA != nil || errB != nil {
		return *a == *b
	}
	return parsedA.Equal(parsedB)
}

func assertAvg(t *testing.T, label string, avg float64, total, members int) {
	t.Helper()
	want := 0.0
	if members > 0 {
		want = float64(total) / float64(members)
	}
	diff := avg - want
	if diff < 0 {
		diff = -diff
	}
	if diff > 1e-6 {
		t.Fatalf("%s avg_ac = %v, want %v (%d/%d)", label, avg, want, total, members)
	}
}
