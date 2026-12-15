package ojd_test

// W3 第二批 —— contests/matrix 与赛历（《统计怎么算》：matrix 不落库、official_rank 缺失为
// false/null；《数据从哪里来》：赛历只 upsert，旧场次保留）。

import (
	"context"
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/problem"
)

// orgClass builds one ORG class projection.
func orgClass(name string) orgapp.ClassBrief {
	return orgapp.ClassBrief{ID: "class-1", Name: name}
}

// fakeContestRepo serves one contest + its matrix inputs; it has no write method.
type fakeContestRepo struct {
	contest  app.ContestRow
	problems []app.MatrixProblem
	rows     []app.MatrixRow
}

func (f *fakeContestRepo) ListContests(ctx context.Context, query app.ContestQuery, now time.Time) ([]app.ContestRow, error) {
	return []app.ContestRow{f.contest}, nil
}
func (f *fakeContestRepo) GetContest(ctx context.Context, id string) (app.ContestRow, error) {
	if id != f.contest.ID {
		return app.ContestRow{}, problem.ErrNotFound("比赛不存在。")
	}
	return f.contest, nil
}
func (f *fakeContestRepo) ContestMatrixProblems(ctx context.Context, platform, externalContestID string) ([]app.MatrixProblem, error) {
	return f.problems, nil
}
func (f *fakeContestRepo) ContestMatrixRows(ctx context.Context, platform, externalContestID string) ([]app.MatrixRow, error) {
	return f.rows, nil
}

// fakeCalendarRepo records upserts; the interface deliberately has no delete.
type fakeCalendarRepo struct {
	upserts int
	entries []app.CalendarEntry
}

func (f *fakeCalendarRepo) ListCalendar(ctx context.Context, query app.CalendarQuery, now time.Time) ([]app.CalendarEntry, error) {
	return f.entries, nil
}
func (f *fakeCalendarRepo) UpsertCalendarEntry(ctx context.Context, entry app.CalendarEntry, now time.Time) error {
	f.upserts++
	f.entries = append(f.entries, entry)
	return nil
}

// fakeUserReader returns the IAM projection used by the aggregate reader.
type fakeUserReader struct {
	users []app.UserSummary
	err   error
}

func (f *fakeUserReader) GetUsersByIDs(context.Context, []string) ([]app.UserSummary, error) {
	return f.users, f.err
}

// fakeOrgReader returns the ORG projection used by the aggregate reader.
type fakeOrgReader struct {
	orgs map[string]app.UserOrg
	err  error
}

func (f *fakeOrgReader) GetUserOrgs(context.Context, []string) (map[string]app.UserOrg, error) {
	return f.orgs, f.err
}

// TestContestAggregatesEnrichRows 覆盖站内聚合：题目 AC 人数、行按 AC 排序、展示
// 字段来自 IAM/ORG Reader（官方名次已归 OJI，矩阵不再伪造 false/rank）。
func TestContestAggregatesEnrichRows(t *testing.T) {
	class := orgClass("软件2401")
	repo := &fakeContestRepo{
		contest: app.ContestRow{ID: "contest-1", Platform: "CODEFORCES", ExternalContestID: "1900"},
		problems: []app.MatrixProblem{
			{ProblemKey: "1900-A", ProblemName: "A", ACCount: 3},
			{ProblemKey: "1900-B", ProblemName: "B", ACCount: 1},
		},
		rows: []app.MatrixRow{
			{UserID: "u1", ACCount: 2},
			{UserID: "u2", ACCount: 1},
			{UserID: "u3", ACCount: 0},
		},
	}
	users := &fakeUserReader{users: []app.UserSummary{
		{ID: "u1", Username: "alice", Name: "Alice"},
		{ID: "u2", Username: "bob", Name: "Bob"},
		{ID: "u3", Username: "carol", Name: "Carol"},
	}}
	orgs := &fakeOrgReader{orgs: map[string]app.UserOrg{"u1": {UserID: "u1", AdminClass: &class}}}
	aggregates, err := app.NewContestAggregateService(repo, users, orgs).
		GetContestAggregates(context.Background(), "contest-1")
	if err != nil {
		t.Fatalf("GetContestAggregates: %v", err)
	}
	if len(aggregates.Problems) != 2 || aggregates.Problems[0].ACCount != 3 {
		t.Fatalf("problems = %+v, want 2 columns / 3 AC", aggregates.Problems)
	}
	if len(aggregates.Rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(aggregates.Rows))
	}
	if aggregates.Rows[0].Username != "alice" || aggregates.Rows[0].Name != "Alice" {
		t.Errorf("row 0 display = %+v, want the IAM projection", aggregates.Rows[0])
	}
	if aggregates.Rows[0].ClassName == nil || *aggregates.Rows[0].ClassName != "软件2401" {
		t.Errorf("row 0 class = %v, want the ORG projection", aggregates.Rows[0].ClassName)
	}
	if aggregates.Rows[0].ACCount != 2 || aggregates.Rows[2].ACCount != 0 {
		t.Errorf("row AC counts = %d/%d, want 2/0", aggregates.Rows[0].ACCount, aggregates.Rows[2].ACCount)
	}
}

// TestMatrixHasNoWritePath 覆盖「matrix 不落库」的结构面：
// 计算矩阵的端口上不存在任何写方法，因此矩阵无法被持久化。
func TestMatrixHasNoWritePath(t *testing.T) {
	aggregateType := reflect.TypeOf((*app.ContestAggregateReader)(nil)).Elem()
	if aggregateType.NumMethod() != 1 {
		t.Fatalf("ContestAggregateReader has %d methods, want exactly 1 read method", aggregateType.NumMethod())
	}
	forbidden := map[string]bool{"Insert": true, "Upsert": true, "Delete": true, "Update": true, "Create": true, "Save": true}
	check := func(label string, iface reflect.Type) {
		for i := 0; i < iface.NumMethod(); i++ {
			name := iface.Method(i).Name
			for prefix := range forbidden {
				if len(name) >= len(prefix) && name[:len(prefix)] == prefix {
					t.Errorf("%s has a write method %s; matrix must be computed from reads only（不落库）", label, name)
				}
			}
		}
	}
	check("ContestRepo", reflect.TypeOf((*app.ContestRepo)(nil)).Elem())
	check("ContestAggregateReader", aggregateType)
}

// TestCalendarUpsertOnly 覆盖 《数据从哪里来》「只 upsert 不删」：
// 接口上没有删除方法 + 重复上报不删除旧场次。
func TestCalendarUpsertOnly(t *testing.T) {
	calendarType := reflect.TypeOf((*app.CalendarRepo)(nil)).Elem()
	if calendarType.NumMethod() != 2 {
		t.Fatalf("CalendarRepo has %d methods, want exactly 2 (List + Upsert)", calendarType.NumMethod())
	}
	for i := 0; i < calendarType.NumMethod(); i++ {
		name := calendarType.Method(i).Name
		if name != "ListCalendar" && name != "UpsertCalendarEntry" {
			t.Fatalf("CalendarRepo exposes %s; calendar must only read + upsert（旧场次保留）", name)
		}
	}

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	repo := &fakeCalendarRepo{}
	svc := app.NewContestService(&fakeContestRepo{}, repo, fixedOJDClock{now: now})

	first := []app.CalendarEntry{
		{ID: "c1", Platform: "CODEFORCES", ExternalContestID: "1900", Title: "Round 1900"},
		{ID: "c2", Platform: "ATCODER", ExternalContestID: "abc380", Title: "ABC 380"},
	}
	if err := svc.UpsertCalendar(context.Background(), first); err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	if repo.upserts != 2 {
		t.Fatalf("upserts = %d after first batch, want 2", repo.upserts)
	}
	// 第二轮只上报其中一场 + 一场新比赛：旧场次不得消失（行数只增不减）。
	second := []app.CalendarEntry{
		{ID: "c1", Platform: "CODEFORCES", ExternalContestID: "1900", Title: "Round 1900 (updated)"},
		{ID: "c3", Platform: "LEETCODE", ExternalContestID: "lc-1", Title: "Weekly"},
	}
	if err := svc.UpsertCalendar(context.Background(), second); err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if repo.upserts != 4 {
		t.Fatalf("upserts = %d after second batch, want 4（每次上报都应 upsert）", repo.upserts)
	}
	if len(repo.entries) != 4 {
		t.Fatalf("fake rows = %d, want 4 (upsert-only, nothing deleted)", len(repo.entries))
	}
}

// TestCalendarListRequiresLoginAndValidPhase 覆盖赛历读的鉴权与 phase 白名单。
func TestCalendarListRequiresLoginAndValidPhase(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	svc := app.NewContestService(&fakeContestRepo{}, &fakeCalendarRepo{}, fixedOJDClock{now: now})
	if _, err := svc.ListCalendar(context.Background(), app.Principal{}, app.CalendarQueryView{}); err == nil {
		t.Fatalf("anonymous calendar read must be rejected")
	}
	_, err := svc.ListCalendar(context.Background(), app.Principal{UserID: "user-1", Role: "STUDENT"},
		app.CalendarQueryView{Phase: "ALL"})
	if err == nil {
		t.Fatalf("phase=ALL is not in the whitelist; must be 400")
	}
}
