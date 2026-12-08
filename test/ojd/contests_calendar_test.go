package ojd_test

// W3 第二批 —— contests/matrix 与赛历（08 §1：matrix 不落库、official_rank 缺失为
// false/null；08 §2.16：赛历只 upsert，旧场次保留）。

import (
	"context"
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/problem"
)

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

// TestMatrixRanksAndOfficialAvailability 覆盖 matrix 的排名与官方名次可用性。
func TestMatrixRanksAndOfficialAvailability(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	repo := &fakeContestRepo{
		contest: app.ContestRow{ID: "contest-1", Platform: "CODEFORCES", ExternalContestID: "1900"},
		problems: []app.MatrixProblem{
			{ProblemKey: "1900A", ProblemName: "A", ACCount: 3},
			{ProblemKey: "1900B", ProblemName: "B", ACCount: 1},
		},
		rows: []app.MatrixRow{
			{UserID: "u1", Username: "u1", ACCount: 2},
			{UserID: "u2", Username: "u2", ACCount: 1},
			{UserID: "u3", Username: "u3", ACCount: 0},
		},
	}
	svc := app.NewContestService(repo, &fakeCalendarRepo{}, fixedOJDClock{now: now})
	matrix, err := svc.Matrix(context.Background(), app.Principal{UserID: "user-1", Role: "STUDENT"}, "contest-1")
	if err != nil {
		t.Fatalf("Matrix: %v", err)
	}
	if len(matrix.Problems) != 2 {
		t.Fatalf("problems = %d, want 2", len(matrix.Problems))
	}
	if matrix.Problems[0].ProblemKey != "1900A" || matrix.Problems[0].ACCount != 3 {
		t.Errorf("problem column = %+v, want 1900A/3", matrix.Problems[0])
	}
	for i, row := range matrix.Rows {
		if row.Rank != i+1 {
			t.Errorf("row %d rank = %d, want %d（站点名次按行序 1..n）", i, row.Rank, i+1)
		}
	}
	// 无官方名次：不得伪造，必须显式 false。
	if matrix.OfficialRankAvailable {
		t.Errorf("official_rank_available = true, want false when no official rank exists")
	}
	if !matrix.GeneratedAt.Equal(now) {
		t.Errorf("generated_at = %v, want %v（用注入时钟）", matrix.GeneratedAt, now)
	}
}

// TestMatrixHasNoWritePath 覆盖「matrix 不落库」的结构面：
// 计算矩阵的端口上不存在任何写方法，因此矩阵无法被持久化。
func TestMatrixHasNoWritePath(t *testing.T) {
	contestRepoType := reflect.TypeOf((*app.ContestRepo)(nil)).Elem()
	forbidden := map[string]bool{"Insert": true, "Upsert": true, "Delete": true, "Update": true, "Create": true, "Save": true}
	for i := 0; i < contestRepoType.NumMethod(); i++ {
		name := contestRepoType.Method(i).Name
		for prefix := range forbidden {
			if len(name) >= len(prefix) && name[:len(prefix)] == prefix {
				t.Errorf("ContestRepo has a write method %s; matrix must be computed from reads only（不落库）", name)
			}
		}
	}
}

// TestCalendarUpsertOnly 覆盖 08 §2.16「只 upsert 不删」：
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
