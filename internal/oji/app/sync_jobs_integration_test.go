package app_test

// 同步作业的硬约束（《数据从哪里来》）：业务行与 River 入队同事务、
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

func testActor() authz.Principal {
	return authz.Principal{UserID: testUserID, Role: authz.RoleStudent}
}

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

func newJobService(t *testing.T, enq app.SyncEnqueuer) (*app.SyncJobService, *db.DB, string) {
	t.Helper()
	testutil.RequirePostgres(t, "同步作业事务语义")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("db facade: %v", err)
	}
	t.Cleanup(database.Close)
	return oji.NewSyncJobService(database, enq, logger, nil), database, dsn
}

func countJobs(t *testing.T, database *db.DB) int {
	t.Helper()
	var n int
	if err := database.Pool().QueryRow(context.Background(), "SELECT count(*) FROM oj.sync_jobs").Scan(&n); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	return n
}

func TestSyncJobEnqueueFailureLeavesNoRows(t *testing.T) {
	enq := &w3Enqueuer{err: errors.New("river insert failed")}
	service, database, _ := newJobService(t, enq)
	if _, err := service.Create(context.Background(), testActor(), app.CreateSyncJobInput{
		UserID: testUserID, Kind: "MANUAL",
	}); err == nil {
		t.Fatal("Create must fail when enqueue fails")
	}
	if countJobs(t, database) != 0 || enq.calls != 1 {
		t.Fatalf("rows=%d enqueue=%d, want 0/1", countJobs(t, database), enq.calls)
	}
}

func TestSyncJobCreateStoresRiverID(t *testing.T) {
	service, database, _ := newJobService(t, &w3Enqueuer{id: 42})
	result, err := service.Create(context.Background(), testActor(), app.CreateSyncJobInput{UserID: testUserID, Kind: "MANUAL"})
	if err != nil || !result.Created {
		t.Fatalf("Create = %+v err=%v, want created", result, err)
	}
	var riverID *int64
	var status string
	if err := database.Pool().QueryRow(context.Background(),
		"SELECT river_job_id, status FROM oj.sync_jobs WHERE id = $1", result.Job.ID).Scan(&riverID, &status); err != nil {
		t.Fatalf("read job: %v", err)
	}
	if riverID == nil || *riverID != 42 || status != "QUEUED" {
		t.Fatalf("river_job_id/status = %v/%q, want 42/QUEUED", riverID, status)
	}
}

func TestSyncJobConcurrentCreateOnlyOne(t *testing.T) {
	service, database, _ := newJobService(t, &w3Enqueuer{id: 7})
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
	if created != 1 || results[0].Job.ID != results[1].Job.ID || countJobs(t, database) != 1 {
		t.Fatalf("created=%d ids=%s/%s rows=%d, want 1/same/1",
			created, results[0].Job.ID, results[1].Job.ID, countJobs(t, database))
	}
}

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
		t.Fatal("second Start must fail (CAS)")
	}
	if _, err := service.Succeed(ctx, jobID); err != nil {
		t.Fatalf("Succeed: %v", err)
	}
	if _, err := service.Fail(ctx, jobID, "E_TEST", "late failure"); err == nil {
		t.Fatal("Fail after SUCCEEDED must fail")
	}
	var status string
	if err := database.Pool().QueryRow(ctx, "SELECT status FROM oj.sync_jobs WHERE id=$1", jobID).Scan(&status); err != nil || status != "SUCCEEDED" {
		t.Fatalf("status = %q err=%v, want SUCCEEDED", status, err)
	}
}

func TestSyncJobExpireReleasesUniqueKey(t *testing.T) {
	service, database, _ := newJobService(t, &w3Enqueuer{id: 11})
	ctx := context.Background()
	created, err := service.Create(ctx, testActor(), app.CreateSyncJobInput{UserID: testUserID, Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := database.Pool().Exec(ctx,
		"UPDATE oj.sync_jobs SET created_at = now() - interval '3 hours', updated_at = now() - interval '3 hours' WHERE id=$1",
		created.Job.ID); err != nil {
		t.Fatalf("age job: %v", err)
	}
	expired, err := service.ExpireStale(ctx, time.Minute)
	if err != nil || expired < 1 {
		t.Fatalf("ExpireStale = %d err=%v, want >= 1", expired, err)
	}
	again, err := service.Create(ctx, testActor(), app.CreateSyncJobInput{UserID: testUserID, Kind: "MANUAL"})
	if err != nil || !again.Created {
		t.Fatalf("create after expire = %+v err=%v, want new job", again, err)
	}
}
