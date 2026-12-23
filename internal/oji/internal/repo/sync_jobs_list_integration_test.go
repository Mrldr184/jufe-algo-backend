//go:build integration

package repo_test

// L3: 同步作业列表的候选用户过滤、user_id 交集、游标与 limit+1 取数（真 PG）。

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	"jufe-algo/test/testutil"
)

func TestIntegrationListSyncJobsFiltersByCandidatesAndLimit(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI sync job list filters")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	u1, u2, u3 := uuid.NewString(), uuid.NewString(), uuid.NewString()
	jobs := repo.NewSyncJobRepo(pool)
	seed := func(userID, platform string, createdAt time.Time) string {
		t.Helper()
		id := uuid.NewString()
		platformCopy := platform
		if _, ok, err := jobs.Insert(ctx, app.SyncJob{ID: id, UserID: userID, Platform: &platformCopy, Kind: "MANUAL"}); err != nil || !ok {
			t.Fatalf("insert job for %s: ok=%v err=%v", userID, ok, err)
		}
		if _, err := pool.Exec(ctx, "UPDATE oj.sync_jobs SET created_at = $2 WHERE id = $1", id, createdAt); err != nil {
			t.Fatalf("set created_at: %v", err)
		}
		return id
	}
	t0 := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	j1 := seed(u1, "CODEFORCES", t0)
	j2 := seed(u2, "ATCODER", t0.Add(-time.Hour))
	j3 := seed(u1, "NOWCODER", t0.Add(-2*time.Hour))
	_ = seed(u3, "LUOGU", t0.Add(-3*time.Hour))

	// Candidate ids from a name/username lookup: limit+1 raw rows (3 for limit 2).
	rows, err := jobs.List(ctx, app.SyncJobFilter{UserIDs: []string{u1, u2}, Limit: 2})
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if len(rows) != 3 || rows[0].ID != j1 || rows[1].ID != j2 || rows[2].ID != j3 {
		t.Fatalf("candidate rows = %v, want [%s %s %s] (limit+1, newest first)", jobIDs(rows), j1, j2, j3)
	}

	// Exact user_id AND candidate set are intersected in SQL.
	rows, err = jobs.List(ctx, app.SyncJobFilter{UserID: &u1, UserIDs: []string{u2}, Limit: 20})
	if err != nil || len(rows) != 0 {
		t.Fatalf("intersection rows = %v (%v), want none", jobIDs(rows), err)
	}
	rows, err = jobs.List(ctx, app.SyncJobFilter{UserIDs: []string{}, Limit: 20})
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty candidate rows = %v (%v), want none", jobIDs(rows), err)
	}

	// Cursor after j2 keeps the candidate filter and order.
	cursorAt := t0.Add(-time.Hour)
	rows, err = jobs.List(ctx, app.SyncJobFilter{UserIDs: []string{u1, u2}, Limit: 1,
		CursorCreatedAt: &cursorAt, CursorID: &j2})
	if err != nil {
		t.Fatalf("list after cursor: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != j3 {
		t.Fatalf("after-cursor rows = %v, want only %s", jobIDs(rows), j3)
	}

	// No candidate filter: admin sees every job (limit+1 = 5 requested for limit 4).
	rows, err = jobs.List(ctx, app.SyncJobFilter{Limit: 100})
	if err != nil || len(rows) != 4 {
		t.Fatalf("unfiltered rows = %v (%v), want 4", jobIDs(rows), err)
	}
}

func jobIDs(rows []app.SyncJob) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.ID)
	}
	return out
}
