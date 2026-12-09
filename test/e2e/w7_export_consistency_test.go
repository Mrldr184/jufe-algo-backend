//go:build integration

package e2e_test

// G-25（P2，矩阵 A4/C61）：统计与导出 CSV 的跨面一致性（同一用户 / 同一时间窗）。
//
// 规范来源：08 §1（career_ac/week_ac/submission_count 定义）、08 §2.15-5/6（CSV 只来自
// 真实提交流水、半开区间 [from_at,to_at)）、private.yaml#postExportJob options、08 §2.10-4。
// 真栈：真二进制 serve + 真 PG + 真 River worker（轮询到 SUCCEEDED 后下载文件）。
//
// 断言口径（全部可手算）：
//   · week.period_submits == 导出窗口 [weekStart, to_at) 的 CSV 数据行数；
//   · week.period_ac == 窗口内 CSV 中 AC 行的 distinct(platform,problem_key) 数（排除力扣）；
//   · career.career_ac == 全量 CSV 中 distinct AC 题数（非力扣 solved 行口径）；
//   · [from_at 含 / to_at 不含] 两条边界行分别被包含 / 排除；
//   · only_ac=true 的导出只含 AC 行，且 distinct 数仍等于 week.period_ac。

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

// w7StatWindow is the subset of UserStatistics asserted here.
type w7StatWindow struct {
	UserID        string `json:"user_id"`
	Period        string `json:"period"`
	CareerAC      int    `json:"career_ac"`
	PeriodAC      int    `json:"period_ac"`
	PeriodSubmits int    `json:"period_submits"`
}

// w7ExportCSVRow is one parsed CSV data row (08 §2.15-6 六列).
type w7ExportCSVRow struct {
	SubmittedAt string
	Platform    string
	ProblemKey  string
	ProblemName string
	ProblemURL  string
	Verdict     string
}

// w7ParseExportCSV strips the BOM, validates the fixed header, and returns data rows.
func w7ParseExportCSV(t *testing.T, body []byte) []w7ExportCSVRow {
	t.Helper()
	const header = "提交时间,平台,题号,题名,题目链接,状态"
	text := strings.TrimPrefix(string(body), string([]byte{0xef, 0xbb, 0xbf}))
	reader := csv.NewReader(strings.NewReader(text))
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("parse export CSV: %v\n--- body ---\n%s", err, text)
	}
	if len(records) == 0 || strings.Join(records[0], ",") != header {
		t.Fatalf("CSV header = %v, want %s", records[0], header)
	}
	rows := make([]w7ExportCSVRow, 0, len(records)-1)
	for _, record := range records[1:] {
		if len(record) != 6 {
			t.Fatalf("CSV row has %d columns, want 6: %v", len(record), record)
		}
		rows = append(rows, w7ExportCSVRow{
			SubmittedAt: record[0], Platform: record[1], ProblemKey: record[2],
			ProblemName: record[3], ProblemURL: record[4], Verdict: record[5],
		})
	}
	return rows
}

// w7DistinctAC returns the sorted distinct "platform/key" set of AC rows.
func w7DistinctAC(rows []w7ExportCSVRow) []string {
	set := map[string]bool{}
	for _, row := range rows {
		if row.Verdict == "AC" {
			set[row.Platform+"/"+row.ProblemKey] = true
		}
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// w7RunUserExport creates one USER CSV export, waits for the worker, and returns rows.
func w7RunUserExport(t *testing.T, client *w4Client, userID, idempotencyKey string, options map[string]any) []w7ExportCSVRow {
	t.Helper()
	body := map[string]any{"target_type": "USER", "format": "CSV"}
	if options != nil {
		body["options"] = options
	}
	status, headers, payload := client.requestWith(http.MethodPost, "/api/export-jobs", body, clientCSRF(t, client),
		map[string]string{"Idempotency-Key": idempotencyKey})
	mustW5Status(t, status, headers, payload, http.StatusAccepted, "POST /api/export-jobs")
	job := decodeW4JSON[w5ExportJob](t, payload)
	if job.ID == "" || job.TargetType != "USER" || job.Format != "CSV" {
		t.Fatalf("created export job = %+v", job)
	}
	finished := w5WaitExport(t, client, job.ID)
	if finished.Status != "SUCCEEDED" || !finished.Downloadable {
		t.Fatalf("export job = %+v, want SUCCEEDED/downloadable", finished)
	}
	status, headers, payload = client.request(http.MethodGet, "/api/export-jobs/"+job.ID+"/file", nil, "")
	mustW5Status(t, status, headers, payload, http.StatusOK, "GET export file")
	rows := w7ParseExportCSV(t, payload)
	if int64(len(rows)) != finished.Rows {
		t.Fatalf("CSV data rows = %d, job.rows = %d", len(rows), finished.Rows)
	}
	return rows
}

// clientCSRF fetches the CSRF token of an existing client session.
func clientCSRF(t *testing.T, client *w4Client) string {
	t.Helper()
	status, _, payload := client.request(http.MethodGet, "/api/auth/session", nil, "")
	requireW4Status(t, status, payload, http.StatusOK, "GET /api/auth/session")
	var session struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(payload, &session); err != nil || session.CSRFToken == "" {
		t.Fatalf("session csrf: %v (%s)", err, payload)
	}
	return session.CSRFToken
}

// TestW7StatisticsExportConsistencyG25 covers statistics ↔ CSV cross-surface equality.
func TestW7StatisticsExportConsistencyG25(t *testing.T) {
	dsn, conn := newW4Database(t)
	fx := seedW4Base(t, conn)
	stack := startW4Stack(t, dsn)
	student := stack.newClient("g25-student")
	student.login("w4_student_one", w4Password)

	now := time.Now().UTC().Truncate(time.Second)
	weekStart := w4WeekStart(now)
	// 本周窗口必须至少已过去若干时间；用「已过去区间」的中点构造窗口内时间，凌晨跑也稳定。
	elapsed := now.Sub(weekStart)
	if elapsed < 10*time.Minute {
		t.Fatalf("test needs >=10m into the Asia/Shanghai week; elapsed=%s", elapsed)
	}
	at := func(fraction float64) time.Time {
		return weekStart.Add(time.Duration(float64(elapsed) * fraction)).Truncate(time.Second)
	}
	toAt := now.Add(time.Hour) // 导出上界（半开）；比 stats 的 now 晚 1h，保证窗口内行都在 stats 窗口内
	inWindow := []struct {
		platform, key, verdict string
		at                     time.Time
	}{
		{"CODEFORCES", "g25-a", "AC", at(0.10)},
		{"ATCODER", "g25-b", "AC", at(0.20)},
		{"NOWCODER", "g25-c", "WRONG_ANSWER", at(0.30)},
		{"CODEFORCES", "g25-a", "AC", at(0.40)}, // 同题重复 AC：period_ac 与 distinct CSV 都只算 1
		{"LUOGU", "g25-in", "AC", weekStart},    // 左端：from_at 含
	}
	for i, row := range inWindow {
		w4InsertSubmission(t, conn, fx.studentOne, row.platform,
			fmt.Sprintf("g25-in-%d", i), row.key, row.verdict, row.at)
	}
	// 右端：恰好在 to_at 的提交 -> 半开区间排除（导出不含、统计也不含，因为它在未来）。
	w4InsertSubmission(t, conn, fx.studentOne, "QOJ", "g25-out", "g25-out", "AC", toAt)
	// 窗口外（上周）：只进 career。
	oldAt := weekStart.Add(-24 * time.Hour)
	w4InsertSubmission(t, conn, fx.studentOne, "CODEFORCES", "g25-old", "g25-old", "AC", oldAt)

	// career_ac = 非力扣 solved 行数；为本窗口的每个 distinct AC 题写 solved 行。
	for _, row := range inWindow {
		if row.verdict == "AC" {
			w4InsertSolved(t, conn, fx.studentOne, row.platform, row.key, row.at)
		}
	}
	w4InsertSolved(t, conn, fx.studentOne, "QOJ", "g25-out", toAt)
	w4InsertSolved(t, conn, fx.studentOne, "CODEFORCES", "g25-old", oldAt)

	// ---- 统计面 ----
	status, _, payload := student.request(http.MethodGet,
		"/api/users/"+fx.studentOne+"/statistics?period=WEEK", nil, "")
	requireW4Status(t, status, payload, http.StatusOK, "GET week statistics")
	week := decodeW4JSON[w7StatWindow](t, payload)
	requireW4Equal(t, week.Period, "WEEK", "week.period")
	status, _, payload = student.request(http.MethodGet,
		"/api/users/"+fx.studentOne+"/statistics?period=CAREER", nil, "")
	requireW4Status(t, status, payload, http.StatusOK, "GET career statistics")
	career := decodeW4JSON[w7StatWindow](t, payload)
	requireW4Equal(t, career.Period, "CAREER", "career.period")

	// 手算期望：窗口内 5 行提交、AC distinct 3 题；career 5 行 solved。
	requireW4Equal(t, week.PeriodSubmits, 5, "week.period_submits（窗口内提交行数）")
	requireW4Equal(t, week.PeriodAC, 3, "week.period_ac（distinct AC，排除力扣）")
	requireW4Equal(t, career.CareerAC, 5, "career.career_ac（非力扣 solved 行数）")

	// ---- 导出面：同窗口（from 含 / to 不含，全部判定） ----
	options := map[string]any{
		"from_at": weekStart.Format(time.RFC3339),
		"to_at":   toAt.Format(time.RFC3339),
	}
	windowRows := w7RunUserExport(t, student, fx.studentOne, "g25-window-key", options)
	if len(windowRows) != week.PeriodSubmits {
		t.Fatalf("CSV 窗口行数 = %d，statistics period_submits = %d（同一窗口必须一致）",
			len(windowRows), week.PeriodSubmits)
	}
	acKeys := w7DistinctAC(windowRows)
	if len(acKeys) != week.PeriodAC {
		t.Fatalf("CSV distinct AC = %d %v，statistics period_ac = %d", len(acKeys), acKeys, week.PeriodAC)
	}
	for _, row := range windowRows {
		if row.Platform == "QOJ" && row.ProblemKey == "g25-out" {
			t.Fatalf("to_at 恰好相等的提交必须被半开区间排除（08 §2.15 options）: %+v", row)
		}
	}
	foundBoundaryIn := false
	for _, row := range windowRows {
		if row.Platform == "LUOGU" && row.ProblemKey == "g25-in" {
			foundBoundaryIn = true
		}
	}
	if !foundBoundaryIn {
		t.Fatalf("from_at 恰好相等的提交必须被包含（半开区间左闭）: %+v", windowRows)
	}

	// ---- 导出面：only_ac=true 只含 AC 行，distinct 仍等于 period_ac ----
	onlyACRows := w7RunUserExport(t, student, fx.studentOne, "g25-onlyac-key", map[string]any{
		"from_at": weekStart.Format(time.RFC3339),
		"to_at":   toAt.Format(time.RFC3339),
		"only_ac": true,
	})
	for _, row := range onlyACRows {
		if row.Verdict != "AC" {
			t.Fatalf("only_ac 导出含非 AC 行: %+v", row)
		}
	}
	onlyACKeys := w7DistinctAC(onlyACRows)
	if len(onlyACKeys) != week.PeriodAC {
		t.Fatalf("only_ac distinct = %d %v，statistics period_ac = %d", len(onlyACKeys), onlyACKeys, week.PeriodAC)
	}
	if len(onlyACRows) != 4 { // a 两行 + b + in
		t.Fatalf("only_ac 行数 = %d，want 4（a 重复 AC 保留行、distinct 仍为 3）", len(onlyACRows))
	}

	// ---- 导出面：全量（career）distinct AC == career_ac ----
	careerRows := w7RunUserExport(t, student, fx.studentOne, "g25-career-key", nil)
	if len(careerRows) != 7 {
		t.Fatalf("全量 CSV 行数 = %d，want 7（窗口 5 + out + old）", len(careerRows))
	}
	careerKeys := w7DistinctAC(careerRows)
	if len(careerKeys) != career.CareerAC {
		t.Fatalf("全量 CSV distinct AC = %d %v，career_ac = %d", len(careerKeys), careerKeys, career.CareerAC)
	}
}
