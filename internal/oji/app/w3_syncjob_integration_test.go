package app_test

// task-68 —— 同步作业的硬约束（08 `2.7-1）：业务行与 River 入队同事务、
// 部分唯一键并发只建一行、状态 CAS 不回退、过期清理释放唯一键。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"jufe-algo/internal/oji"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

const testUserID = "0192f0c4-7a3b-7c4d-8e9f-0000000c0001"

// testActor is the owner of the job (students may sync their own account).
func testActor() authz.Principal {
	return authz.Principal{UserID: testUserID, Role: authz.RoleStudent}
}

// w3Enqueuer records calls; err != nil simulates a River insert failure.
type w3Enqueuer struct {
	err   error
	calls int
	id    int64
}

func (f *w3Enqueuer) InsertTx(ctx context.Context, envelope app.SyncJobEnvelope) (int64, error) {
	f.calls++
	if f.err != nil {
		return 0, f.err
	}
	return f.id, nil
}

// newJobService builds the real repo + real tx, with a fake enqueuer.
func newJobService(t *testing.T, enq app.SyncEnqueuer) (*app.SyncJobService, *db.DB, string) {
	t.Helper()
	testutil.RequirePostgres(t, "同步作业事务语义")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	database, err := db.New(ctx, db.Config{URL: dsn}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("db facade: %v", err)
	}
	t.Cleanup(database.Close)
	return oji.NewSyncJobService(database, enq, slog.New(slog.NewTextHandler(io.Discard, nil)), nil), database, dsn
}

// countJobs counts oj.sync_jobs rows.
func countJobs(t *testing.T, database *db.DB) int {
	t.Helper()
	var n int
	if err := database.Pool().QueryRow(context.Background(), "SELECT count(*) FROM oj.sync_jobs").Scan(&n); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	return n
}

// TestSyncJobEnqueueFailureLeavesNoRows 覆盖「入队失败 -> 业务表 0 行」（同事务）。
func TestSyncJobEnqueueFailureLeavesNoRows(t *testing.T) {
	enq := &w3Enqueuer{err: errors.New("river insert failed")}
	service, database, _ := newJobService(t, enq)

	if _, err := service.Create(context.Background(), testActor(), app.CreateSyncJobInput{
		UserID: testUserID, Kind: "MANUAL",
	}); err == nil {
		t.Fatalf("Create must fail when enqueue fails")
	}
	if got := countJobs(t, database); got != 0 {
		t.Fatalf("oj.sync_jobs rows = %d after failed enqueue, want 0（业务表与入队必须同事务）", got)
	}
	if enq.calls != 1 {
		t.Fatalf("enqueuer calls = %d, want 1", enq.calls)
	}
}

// TestSyncJobCreateStoresRiverID 覆盖成功路径：river_job_id 落库。
func TestSyncJobCreateStoresRiverID(t *testing.T) {
	enq := &w3Enqueuer{id: 42}
	service, database, _ := newJobService(t, enq)

	result, err := service.Create(context.Background(), testActor(), app.CreateSyncJobInput{UserID: testUserID, Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !result.Created {
		t.Fatalf("first create must report created=true")
	}
	var riverID *int64
	var status string
	if err := database.Pool().QueryRow(context.Background(),
		"SELECT river_job_id, status FROM oj.sync_jobs WHERE id = $1", result.Job.ID).Scan(&riverID, &status); err != nil {
		t.Fatalf("read job: %v", err)
	}
	if riverID == nil || *riverID != 42 {
		t.Fatalf("river_job_id = %v, want 42", riverID)
	}
	if status != "QUEUED" {
		t.Fatalf("status = %q, want QUEUED", status)
	}
}

// TestSyncJobConcurrentCreateOnlyOne 覆盖部分唯一键：同 user+platform+kind 并发只落一行。
func TestSyncJobConcurrentCreateOnlyOne(t *testing.T) {
	enq := &w3Enqueuer{id: 7}
	service, database, _ := newJobService(t, enq)

	var wg sync.WaitGroup
	results := make([]app.CreateResult, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = service.Create(context.Background(), testActor(),
				app.CreateSyncJobInput{UserID: testUserID, Kind: "MANUAL"})
		}(i)
	}
	wg.Wait()

	created := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("create %d: %v", i, errs[i])
		}
		if results[i].Created {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("created = %d, want exactly 1（活跃作业部分唯一）", created)
	}
	if results[0].Job.ID != results[1].Job.ID {
		t.Fatalf("both calls must return the same active job: %s vs %s", results[0].Job.ID, results[1].Job.ID)
	}
	if got := countJobs(t, database); got != 1 {
		t.Fatalf("rows = %d, want 1", got)
	}
}

// TestSyncJobCASDoesNotRegress 覆盖状态 CAS：重复推进失败、终态不回退。
func TestSyncJobCASDoesNotRegress(t *testing.T) {
	service, database, _ := newJobService(t, &w3Enqueuer{id: 9})
	ctx := context.Background()
	created, err := service.Create(ctx, testActor(), app.CreateSyncJobInput{UserID: testUserID, Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	jobID := created.Job.ID

	if _, err := service.Start(ctx, jobID); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if _, err := service.Start(ctx, jobID); err == nil {
		t.Fatalf("second Start must fail (CAS: 已经在 RUNNING)")
	}
	if _, err := service.Succeed(ctx, jobID); err != nil {
		t.Fatalf("Succeed: %v", err)
	}
	if _, err := service.Fail(ctx, jobID, "E_TEST", "late failure"); err == nil {
		t.Fatalf("Fail after SUCCEEDED must fail (终态不回退)")
	}
	var status string
	if err := database.Pool().QueryRow(ctx, "SELECT status FROM oj.sync_jobs WHERE id=$1", jobID).Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if status != "SUCCEEDED" {
		t.Fatalf("status = %q, want SUCCEEDED", status)
	}
}

// TestSyncJobExpireReleasesUniqueKey 覆盖过期清理释放唯一键并可再建。
func TestSyncJobExpireReleasesUniqueKey(t *testing.T) {
	service, database, _ := newJobService(t, &w3Enqueuer{id: 11})
	ctx := context.Background()
	created, err := service.Create(ctx, testActor(), app.CreateSyncJobInput{UserID: testUserID, Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// 把作业改成很久以前创建，模拟卡死。
	if _, err := database.Pool().Exec(ctx,
		"UPDATE oj.sync_jobs SET created_at = now() - interval '3 hours', updated_at = now() - interval '3 hours' WHERE id=$1",
		created.Job.ID); err != nil {
		t.Fatalf("age job: %v", err)
	}
	expired, err := service.ExpireStale(ctx, time.Minute)
	if err != nil {
		t.Fatalf("ExpireStale: %v", err)
	}
	if expired < 1 {
		t.Fatalf("expired = %d, want >= 1", expired)
	}
	again, err := service.Create(ctx, testActor(), app.CreateSyncJobInput{UserID: testUserID, Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("create after expire: %v", err)
	}
	if !again.Created {
		t.Fatalf("create after expire must be a new job (唯一键已释放)")
	}
}
