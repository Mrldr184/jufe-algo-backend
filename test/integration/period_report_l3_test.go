//go:build integration

package integration_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"testing"
	"time"

	admapp "jufe-algo/internal/adm/app"
)

func prGenerate(t *testing.T, f *prFixture, period string) admapp.PeriodReport {
	t.Helper()
	resp, body := f.do(http.MethodGet, "/api/admin/period-reports?period="+period+"&anchor="+prAnchor, nil, f.csrf)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET period report (%s) = %d: %s", period, resp.StatusCode, body)
	}
	var rep admapp.PeriodReport
	if err := json.Unmarshal(body, &rep); err != nil {
		t.Fatalf("decode period report: %v", err)
	}
	return rep
}

func prSection(t *testing.T, rep admapp.PeriodReport, key string) admapp.ReportSection {
	t.Helper()
	for _, s := range rep.Sections {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("section %q missing", key)
	return admapp.ReportSection{}
}

func prMetric(t *testing.T, sec admapp.ReportSection, key string) admapp.ReportMetric {
	t.Helper()
	if sec.Metrics == nil {
		t.Fatalf("section %s has no metrics", sec.Key)
	}
	for _, m := range *sec.Metrics {
		if m.Key == key {
			return m
		}
	}
	t.Fatalf("metric %s/%s missing", sec.Key, key)
	return admapp.ReportMetric{}
}

func prNum(t *testing.T, sec admapp.ReportSection, key string, want float64) {
	t.Helper()
	m := prMetric(t, sec, key)
	if m.Value == nil || *m.Value != want {
		t.Fatalf("%s/%s = %v, want %v", sec.Key, key, m.Value, want)
	}
}

func prBar(t *testing.T, sec admapp.ReportSection, key string) int64 {
	t.Helper()
	if sec.Bars == nil {
		t.Fatalf("section %s has no bars", sec.Key)
	}
	for _, b := range *sec.Bars {
		if b.Key == key {
			return b.Value
		}
	}
	t.Fatalf("bar %s/%s missing", sec.Key, key)
	return 0
}

func prCell(row admapp.ReportTableRow, index int) string {
	if index >= len(row.Cells) || row.Cells[index] == nil {
		return ""
	}
	return *row.Cells[index]
}

// prCellByColumn resolves a table cell by the section's declared column key so
// assertions track buildMembers' column order (including admin_class) exactly.
func prCellByColumn(t *testing.T, sec admapp.ReportSection, row admapp.ReportTableRow, key string) string {
	t.Helper()
	if sec.Columns == nil {
		t.Fatalf("section %s has no columns", sec.Key)
	}
	for i, col := range *sec.Columns {
		if col.Key == key {
			return prCell(row, i)
		}
	}
	t.Fatalf("column %s/%s missing", sec.Key, key)
	return ""
}

func prRow(t *testing.T, sec admapp.ReportSection, first string) admapp.ReportTableRow {
	t.Helper()
	if sec.Rows == nil {
		t.Fatalf("section %s has no rows", sec.Key)
	}
	for _, row := range *sec.Rows {
		if prCell(row, 0) == first {
			return row
		}
	}
	t.Fatalf("row %s/%s missing", sec.Key, first)
	return admapp.ReportTableRow{}
}

func (f *prFixture) tableCounts() map[string]int64 {
	f.t.Helper()
	tables := []string{
		"iam.users", "org.classes", "org.memberships", "org.students", "org.roster_imports",
		"team.teams", "team.team_members", "team.team_applications", "task.tasks", "task.task_items", "task.task_targets", "task.task_checks",
		"ojdata.submissions", "ojdata.platform_snapshots", "ojdata.contests", "ojdata.contest_participations",
		"ojdata.achievement_unlocks", "oj.platform_accounts", "oj.plugin_authorizations", "oj.sync_jobs",
		"oj.plugin_sync_runs", "oj.source_health", "culture.articles", "culture.likes", "culture.favorites",
		"culture.honors", "content.bulletins", "export.export_jobs", "ops.operation_logs",
	}
	out := make(map[string]int64, len(tables))
	for _, table := range tables {
		var n int64
		if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
			f.t.Fatalf("count %s: %v", table, err)
		}
		out[table] = n
	}
	return out
}

func (f *prFixture) gooseMax() int64 {
	f.t.Helper()
	var n int64
	if err := f.pool.QueryRow(f.ctx, "SELECT max(version_id) FROM goose_db_version").Scan(&n); err != nil {
		f.t.Fatalf("goose version: %v", err)
	}
	return n
}

func TestPeriodReportL3FixtureNumbersAndConservation(t *testing.T) {
	f := newPRFixture(t)
	before := f.tableCounts()
	if v := f.gooseMax(); v != 10 {
		t.Fatalf("goose version=%d, want 10", v)
	}

	first := prGenerate(t, f, "WEEK")
	if len(first.Sections) != 33 {
		t.Fatalf("week sections=%d, want 33", len(first.Sections))
	}
	if _, ok := prKeyLookup(first, "submit_weekday_distribution"); ok {
		t.Fatal("week report must not contain submit_weekday_distribution")
	}
	second := prGenerate(t, f, "WEEK")
	if first.GeneratedAt.IsZero() || second.GeneratedAt.IsZero() {
		t.Fatal("both GETs must carry a real generated_at")
	}
	if !reflect.DeepEqual(prWithoutGeneratedAt(first), prWithoutGeneratedAt(second)) {
		t.Fatal("same fixture and completed-week window must produce identical reports except generated_at")
	}
	month := prGenerate(t, f, "MONTH")
	if len(month.Sections) != 34 {
		t.Fatalf("month sections=%d, want 34", len(month.Sections))
	}
	weekday := prSection(t, month, "submit_weekday_distribution")
	// MONTH anchor 2026-12-09 is Shanghai [12-01, 01-01): Alice's three 12-07
	// submissions are Monday; Bob's boundary `to` 12-14 00:00 is also Monday (+1),
	// while his to-1s 12-13 23:59:59 is Sunday (+1).
	if prBar(t, weekday, "1") != 4 || prBar(t, weekday, "7") != 1 {
		t.Fatalf("month weekday bars = %+v", *weekday.Bars)
	}
	after := f.tableCounts()
	for table, n := range before {
		if after[table] != n {
			t.Fatalf("%s changed during report generation: %d -> %d", table, n, after[table])
		}
	}
	if v := f.gooseMax(); v != 10 {
		t.Fatalf("goose version changed to %d", v)
	}
	if !first.WindowEnd.Equal(f.window.WindowEnd) || !first.StartsAt.Equal(f.window.Start) {
		t.Fatalf("window bounds = %v .. %v", first.StartsAt, first.WindowEnd)
	}

	overview := prSection(t, first, "overview")
	for key, want := range map[string]float64{
		"submits": 4, "ac_submits": 3, "active_members": 2, "new_members": 3,
		"solved_pairs": 3, "first_ac_pairs": 3, "distinct_ac_problems": 3, "ac_members": 2,
		"ac_rate": 75, "active_rate": 50, "avg_submits_per_active": 2, "avg_active_days_per_active": 1,
	} {
		prNum(t, overview, key, want)
	}
	if p := prMetric(t, overview, "submits").Previous; p == nil || *p != 1 {
		t.Fatalf("previous submits=%v want 1", p)
	}
	scope := prSection(t, first, "member_scope")
	for key, want := range map[string]float64{
		"accounts_total": 8, "eligible_members": 4, "zero_active_members": 2,
		"excluded_deleted": 1, "excluded_test": 1, "excluded_teacher": 1, "excluded_non_active": 1,
	} {
		prNum(t, scope, key, want)
	}
	roles := prSection(t, first, "account_roles")
	if prBar(t, roles, "STUDENT") != 5 || prBar(t, roles, "ADMIN") != 1 || prBar(t, roles, "TEACHER") != 1 || prBar(t, roles, "ASSISTANT") != 0 {
		t.Fatalf("role bars=%+v", *roles.Bars)
	}

	days := prSection(t, first, "active_day_distribution")
	if prBar(t, days, "0") != 2 || prBar(t, days, "1") != 2 || prBar(t, days, "2-3") != 0 {
		t.Fatalf("active day bars=%+v", *days.Bars)
	}
	hours := prSection(t, first, "submit_hour_distribution")
	if prBar(t, hours, "00-05") != 3 || prBar(t, hours, "18-23") != 1 {
		t.Fatalf("hour bars=%+v", *hours.Bars)
	}
	daily := prSection(t, first, "daily_activity")
	if daily.Series == nil || len(*daily.Series) != 7 {
		t.Fatalf("daily series len=%v", daily.Series)
	}
	points := *daily.Series
	zone := time.FixedZone("Asia/Shanghai", 8*60*60)
	if want := f.window.Start.In(zone).Format("2006-01-02"); points[0].Date != want || points[0].Submits != 3 || points[0].ACSubmits != 2 || points[0].ActiveUsers != 1 || points[0].SolvedPairs != 2 {
		t.Fatalf("daily[0]=%+v want date %s", points[0], want)
	}
	for i := 1; i < 6; i++ {
		if points[i].Submits != 0 {
			t.Fatalf("daily[%d]=%+v, want zero-filled middle day", i, points[i])
		}
	}
	if want := f.window.WindowEnd.Add(-time.Nanosecond).In(zone).Format("2006-01-02"); points[6].Date != want || points[6].Submits != 1 || points[6].ACSubmits != 1 || points[6].ActiveUsers != 1 || points[6].SolvedPairs != 1 {
		t.Fatalf("daily[6]=%+v want date %s", points[6], want)
	}

	platforms := prSection(t, first, "platform_activity")
	cf := prRow(t, platforms, "Codeforces")
	if prCell(cf, 1) != "2" || prCell(cf, 2) != "3" || prCell(cf, 3) != "2" || prCell(cf, 4) != "66.7%" || prCell(cf, 5) != "2" {
		t.Fatalf("codeforces row=%+v", prCells(cf))
	}
	org := prSection(t, first, "organization")
	for key, want := range map[string]float64{
		"classes_active": 2, "classes_created": 1, "members_without_class": 0,
		"roster_students": 2, "roster_claimed": 1, "roster_unclaimed": 1,
		"roster_imports": 2, "roster_import_failures": 1,
	} {
		prNum(t, org, key, want)
	}
	teams := prSection(t, first, "team_activity")
	for key, want := range map[string]float64{
		"teams_active": 1, "teams_created": 1, "members_joined": 2,
		"applications_created": 1, "applications_approved": 1,
	} {
		prNum(t, teams, key, want)
	}
	taskOverview := prSection(t, first, "task_overview")
	for key, want := range map[string]float64{"tasks_created": 1, "tasks_due": 1, "tasks_archived": 0, "manual_checks": 0} {
		prNum(t, taskOverview, key, want)
	}
	due := prSection(t, first, "tasks_due")
	if due.Status != admapp.SectionOK || due.Rows == nil || len(*due.Rows) != 1 || prCell((*due.Rows)[0], 0) != "报告任务" {
		t.Fatalf("tasks_due=%+v", due.Rows)
	}

	adminClasses := prSection(t, first, "admin_classes")
	if adminClasses.Columns == nil || len(*adminClasses.Columns) != 3 || adminClasses.Rows == nil || len(*adminClasses.Rows) != 1 {
		t.Fatalf("admin classes shape=%+v", adminClasses)
	}
	adminClass := prRow(t, adminClasses, "报告行政班")
	if prCell(adminClass, 0) != "报告行政班" || prCell(adminClass, 1) != "100.0%" || prCell(adminClass, 2) != "3" {
		t.Fatalf("admin class row=%+v", prCells(adminClass))
	}
	electiveClasses := prSection(t, first, "elective_classes")
	if electiveClasses.Columns == nil || len(*electiveClasses.Columns) != 3 || electiveClasses.Rows == nil || len(*electiveClasses.Rows) != 1 {
		t.Fatalf("elective classes shape=%+v", electiveClasses)
	}
	electiveRow := prRow(t, electiveClasses, "报告选修班")
	if prCell(electiveRow, 0) != "报告选修班" || prCell(electiveRow, 1) != "50.0%" || prCell(electiveRow, 2) != "2" {
		t.Fatalf("elective class row=%+v", prCells(electiveRow))
	}
	teamsTable := prSection(t, first, "teams")
	teamRow := prRow(t, teamsTable, "报告队")
	if prCell(teamRow, 1) != "2" || prCell(teamRow, 2) != "2" || prCell(teamRow, 3) != "4" || prCell(teamRow, 4) != "3" || prCell(teamRow, 5) != "3" {
		t.Fatalf("team row=%+v", prCells(teamRow))
	}
	contestRow := prRow(t, prSection(t, first, "contests"), "报告比赛")
	if prCell(contestRow, 3) != "2" || prCell(contestRow, 4) != "4" || prCell(contestRow, 5) != "3" {
		t.Fatalf("contest row=%+v", prCells(contestRow))
	}

	ach := prSection(t, first, "achievements")
	prNum(t, ach, "unlocks", 3)
	prNum(t, ach, "unlocked_members", 2)
	badges := prSection(t, first, "achievement_badges")
	if prBar(t, badges, "first-ac") != 1 || prBar(t, badges, "ten-ac") != 1 || prBar(t, badges, "__other__") != 1 {
		t.Fatalf("achievement badges=%+v", *badges.Bars)
	}
	bindings := prSection(t, first, "oj_bindings")
	cfBind := prRow(t, bindings, "Codeforces")
	if prCell(cfBind, 1) != "2" || prCell(cfBind, 2) != "50.0%" {
		t.Fatalf("oj bindings Codeforces=%+v", prCells(cfBind))
	}
	if prCell(prRow(t, bindings, "AtCoder"), 1) != "1" || prCell(prRow(t, bindings, "洛谷"), 1) != "1" {
		t.Fatalf("oj bindings values=%+v", *bindings.Rows)
	}
	sync := prSection(t, first, "sync_activity")
	for key, want := range map[string]float64{
		"sync_jobs_created": 2, "sync_jobs_succeeded": 1, "sync_jobs_failed": 1,
		"plugin_runs_started": 2, "plugin_runs_failed": 1, "bindings_touched": 2,
	} {
		prNum(t, sync, key, want)
	}
	culture := prSection(t, first, "content_culture")
	for key, want := range map[string]float64{
		"bulletins_created": 1, "articles_published": 1, "articles_created": 1,
		"likes_added": 1, "favorites_added": 1, "honors_added": 1,
	} {
		prNum(t, culture, key, want)
	}
	if prBar(t, prSection(t, first, "culture_categories"), "NOTE") != 1 {
		t.Fatal("culture category NOTE != 1")
	}
	if row := prRow(t, prSection(t, first, "honors"), "报告赛"); prCell(row, 2) != "2026-12-10" {
		t.Fatalf("honor row=%+v", prCells(row))
	}
	if _, ok := prKeyLookup(first, "classes"); ok {
		t.Fatal("legacy classes section must not be emitted")
	}
	exportSec := prSection(t, first, "export_activity")
	for key, want := range map[string]float64{
		"export_jobs_created": 2, "export_jobs_succeeded": 1, "export_jobs_failed": 1, "export_rows": 10, "export_bytes": 100,
	} {
		prNum(t, exportSec, key, want)
	}
	ops := prSection(t, first, "ops_actions")
	if ops.Bars == nil || len(*ops.Bars) != 1 || (*ops.Bars)[0].Key != "action:admin.test" || (*ops.Bars)[0].Value != 2 {
		t.Fatalf("ops bars=%+v", ops.Bars)
	}
	if prSection(t, first, "source_health").Status != admapp.SectionOK {
		t.Fatal("source_health should be OK")
	}
	inactive := prSection(t, first, "inactive_members")
	if inactive.Status != admapp.SectionOK || inactive.Rows == nil || len(*inactive.Rows) != 2 {
		t.Fatal("inactive_members should list two eligible members")
	}
	wantInactiveColumns := []struct{ key, label string }{{"student_id", "学号"}, {"admin_class", "行政班"}, {"last_submit", "最近一次提交"}}
	if inactive.Columns == nil || len(*inactive.Columns) != len(wantInactiveColumns) {
		t.Fatalf("inactive_members columns=%+v", inactive.Columns)
	}
	for i, col := range *inactive.Columns {
		if col.Key != wantInactiveColumns[i].key || col.Label != wantInactiveColumns[i].label {
			t.Fatalf("inactive_members column[%d]=%+v, want %+v", i, col, wantInactiveColumns[i])
		}
	}
	sawCarolID, sawBlankID := false, false
	for _, row := range *inactive.Rows {
		for _, c := range row.Cells {
			if c != nil && (*c == "报告夹具" || *c == "Alice" || *c == "pr_alice" || *c == "pr_carol" || *c == "pr_admin") {
				t.Fatalf("inactive_members leaked identity: %v", prCells(row))
			}
		}
		switch {
		case row.Cells[0] == nil:
			sawBlankID = true
		case *row.Cells[0] == "2026120003":
			sawCarolID = true
		default:
			t.Fatalf("inactive_members unexpected student_id cell=%q", *row.Cells[0])
		}
		if got := prCellByColumn(t, inactive, row, "last_submit"); got != "" {
			t.Fatalf("inactive_members last_submit=%q for never-submitted row", got)
		}
	}
	if !sawCarolID || !sawBlankID {
		t.Fatalf("inactive_members must show carol's student_id and blank for accounts without one: sawCarol=%v sawBlank=%v", sawCarolID, sawBlankID)
	}
	ranking := prSection(t, first, "members")
	if ranking.Rows == nil || len(*ranking.Rows) != 2 {
		t.Fatalf("ranking rows=%d", len(*ranking.Rows))
	}
	top := (*ranking.Rows)[0]
	for key, want := range map[string]string{
		"rank": "1", "admin_class": "报告行政班", "submits": "3",
		"ac_submits": "2", "solved_pairs": "2", "active_days": "1",
	} {
		if got := prCellByColumn(t, ranking, top, key); got != want {
			t.Fatalf("ranking first row %s=%q, want %q (row=%v)", key, got, want, prCells(top))
		}
	}
	for i, row := range *ranking.Rows {
		if got := prCellByColumn(t, ranking, row, "rank"); got != strconv.Itoa(i+1) {
			t.Fatalf("ranking row %d rank=%q, want %d", i, got, i+1)
		}
	}

	// Late arrival after the first read must be included by a same-clock recomputation
	// (the report is always recomputed, never cached).
	prSubmission(f, f.ids["carol"], "CODEFORCES", "pr-late", "cf-late", "AC", "C++", f.window.WindowEnd.Add(-time.Minute))
	recalc := prGenerate(t, f, "WEEK")
	prNum(t, prSection(t, recalc, "overview"), "submits", 5)
	prNum(t, prSection(t, recalc, "overview"), "active_members", 3)
	prNum(t, prSection(t, recalc, "overview"), "ac_submits", 4)
	prNum(t, prSection(t, recalc, "overview"), "solved_pairs", 4)
}

func prKeyLookup(rep admapp.PeriodReport, key string) (admapp.ReportSection, bool) {
	for _, s := range rep.Sections {
		if s.Key == key {
			return s, true
		}
	}
	return admapp.ReportSection{}, false
}

// prWithoutGeneratedAt excludes the only request-scoped field: generated_at is
// the real server clock's response time and the API explicitly derives it per GET.
func prWithoutGeneratedAt(rep admapp.PeriodReport) admapp.PeriodReport {
	rep.GeneratedAt = time.Time{}
	return rep
}

func prCells(row admapp.ReportTableRow) []string {
	out := make([]string, len(row.Cells))
	for i := range row.Cells {
		out[i] = prCell(row, i)
	}
	return out
}
