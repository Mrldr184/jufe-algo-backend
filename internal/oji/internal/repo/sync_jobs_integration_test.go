//go:build integration

package repo_test

// 真实 PostgreSQL 集成测试（W3-A2 / 《数据从哪里来》）：
//   · 并发创建不产生第二行（部分唯一索引）
//   · CAS 不重复推进/不回退
//   · 业务表 + 入队同事务：入队失败则业务表不留痕
//   · 过期清理释放活跃唯一键（且重复执行幂等）
//
// 运行：go test -tags=integration ./internal/oji/internal/repo/ -run Integration
// 需要 JUFE_TEST_POSTGRES_DSN（jufe-pg 容器，127.0.0.1:55432）；自建自删 algo_test_*。

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

// clock/ids fakes keep the integration test deterministic without extra deps.
type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time                  { return c.now }
func (c fixedClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

type seqIDs struct{ mu sync.Mutex }

func (g *seqIDs) New() (uuid.UUID, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return uuid.NewV7()
}

type failingEnqueuer struct{}

func (failingEnqueuer) InsertTx(context.Context, app.SyncJobEnvelope) (int64, error) {
	return 0, errors.New("river insert failed (test double)")
}

type recordingEnqueuer struct {
	mu      sync.Mutex
	calls   int
	riverID int64
}

func (e *recordingEnqueuer) InsertTx(_ context.Context, _ app.SyncJobEnvelope) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls++
	return e.riverID, nil
}

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// integrationPool creates a scratch database (algo_test_*) and applies **every**
// migration in filename order, exactly like a real deployment. Applying only the
// baseline silently breaks every later column (00007 next_retry_at/needs_rebind was
// the first one to surface this). It never touches the shared evidence databases.
func integrationPool(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	return pool, dsn
}

func newDatabase(t *testing.T, dsn string) *db.DB {
	t.Helper()
	database, err := db.New(context.Background(), db.Config{URL: dsn}, testLogger())
	if err != nil {
		t.Fatalf("db.New: %v", err)
	}
	t.Cleanup(database.Close)
	return database
}

func countJobs(t *testing.T, pool *pgxpool.Pool, userID string) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(context.Background(),
		"SELECT count(*) FROM oj.sync_jobs WHERE user_id = $1", uuid.MustParse(userID)).Scan(&count); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	return count
}

func TestIntegrationConcurrentCreateKeepsOneActiveJob(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI sync job concurrency")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	jobs := repo.NewSyncJobRepo(pool)
	userID := uuid.NewString()

	const contenders = 8
	created := make(chan bool, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := jobs.Insert(ctx, app.SyncJob{
				ID: uuid.NewString(), UserID: userID, Kind: "MANUAL",
			})
			if err != nil {
				t.Errorf("concurrent insert: %v", err)
				return
			}
			created <- ok
		}()
	}
	wg.Wait()
	close(created)

	createdCount := 0
	for ok := range created {
		if ok {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("created = %d, want exactly 1 (partial unique index)", createdCount)
	}
	if got := countJobs(t, pool, userID); got != 1 {
		t.Fatalf("rows = %d, want 1", got)
	}
}

func TestIntegrationCASDoesNotAdvanceTwiceOrRegress(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI sync job CAS")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx := context.Background()

	jobs := repo.NewSyncJobRepo(pool)
	userID := uuid.NewString()
	job, ok, err := jobs.Insert(ctx, app.SyncJob{ID: uuid.NewString(), UserID: userID, Kind: "MANUAL"})
	if err != nil || !ok {
		t.Fatalf("insert = (%+v, %v, %v)", job, ok, err)
	}

	if advanced, err := jobs.MarkRunning(ctx, job.ID); err != nil || !advanced {
		t.Fatalf("first MarkRunning = (%v, %v), want (true, nil)", advanced, err)
	}
	if advanced, err := jobs.MarkRunning(ctx, job.ID); err != nil || advanced {
		t.Fatalf("second MarkRunning = (%v, %v), want (false, nil)", advanced, err)
	}
	if advanced, err := jobs.MarkSucceeded(ctx, job.ID); err != nil || !advanced {
		t.Fatalf("MarkSucceeded = (%v, %v), want (true, nil)", advanced, err)
	}
	if advanced, err := jobs.MarkSucceeded(ctx, job.ID); err != nil || advanced {
		t.Fatalf("repeated MarkSucceeded = (%v, %v), want (false, nil)", advanced, err)
	}
	if advanced, err := jobs.MarkFailed(ctx, job.ID, "X", "y"); err != nil || advanced {
		t.Fatalf("MarkFailed after SUCCEEDED = (%v, %v), want (false, nil)", advanced, err)
	}
	stored, err := jobs.GetByID(ctx, job.ID)
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if stored.Status != "SUCCEEDED" {
		t.Fatalf("status = %q, want SUCCEEDED (no regression)", stored.Status)
	}
}

func TestIntegrationEnqueueFailureLeavesNoBusinessRow(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI same-transaction enqueue")
	pool, dsn := integrationPool(t)
	defer pool.Close()
	database := newDatabase(t, dsn)
	ctx := context.Background()
	clock := fixedClock{now: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
	actor := authz.Principal{UserID: uuid.NewString(), Role: authz.RoleAdmin}

	// 1) Enqueue fails -> the business row must not survive the rollback.
	jobs := repo.NewSyncJobRepo(pool)
	failing := app.NewSyncJobService(jobs, database, failingEnqueuer{}, nil, clock, &seqIDs{}, testLogger())
	if _, err := failing.Create(ctx, actor, app.CreateSyncJobInput{UserID: actor.UserID, Kind: "MANUAL"}); err == nil {
		t.Fatal("Create must fail when the enqueuer fails")
	}
	if got := countJobs(t, pool, actor.UserID); got != 0 {
		t.Fatalf("rows after failed enqueue = %d, want 0 (same-transaction rollback)", got)
	}

	// 2) Enqueue succeeds -> row exists and carries the river_job_id.
	recording := &recordingEnqueuer{riverID: 4242}
	okService := app.NewSyncJobService(jobs, database, recording, nil, clock, &seqIDs{}, testLogger())
	result, err := okService.Create(ctx, actor, app.CreateSyncJobInput{UserID: actor.UserID, Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !result.Created || recording.calls != 1 {
		t.Fatalf("created = %v, enqueue calls = %d", result.Created, recording.calls)
	}
	var riverID *int64
	if err := pool.QueryRow(ctx, "SELECT river_job_id FROM oj.sync_jobs WHERE id = $1",
		uuid.MustParse(result.Job.ID)).Scan(&riverID); err != nil {
		t.Fatalf("read river_job_id: %v", err)
	}
	if riverID == nil || *riverID != 4242 {
		t.Fatalf("river_job_id = %v, want 4242", riverID)
	}
}

func TestIntegrationExpireReleasesActiveUniqueKey(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI sync job expiry")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx := context.Background()

	jobs := repo.NewSyncJobRepo(pool)
	userID := uuid.NewString()
	job, ok, err := jobs.Insert(ctx, app.SyncJob{ID: uuid.NewString(), UserID: userID, Kind: "MANUAL"})
	if err != nil || !ok {
		t.Fatalf("insert = (%v, %v)", ok, err)
	}
	// Backdate so the sweep must pick it up.
	if _, err := pool.Exec(ctx,
		"UPDATE oj.sync_jobs SET created_at = now() - interval '2 hours' WHERE id = $1",
		uuid.MustParse(job.ID)); err != nil {
		t.Fatalf("backdate: %v", err)
	}

	expired, err := jobs.ExpireStale(ctx, 30*time.Minute)
	if err != nil || len(expired) != 1 {
		t.Fatalf("first sweep = (%d, %v), want (1, nil)", len(expired), err)
	}
	// The partial unique key is free again: a new active job can be created.
	again, againOK, err := jobs.Insert(ctx, app.SyncJob{ID: uuid.NewString(), UserID: userID, Kind: "MANUAL"})
	if err != nil || !againOK {
		t.Fatalf("insert after expiry = (%v, %v, %v), want created", again, againOK, err)
	}
	// Repeated sweeps are idempotent (the new job is still fresh).
	second, err := jobs.ExpireStale(ctx, 30*time.Minute)
	if err != nil || len(second) != 0 {
		t.Fatalf("second sweep = (%d, %v), want (0, nil)", len(second), err)
	}
	if got := countJobs(t, pool, userID); got != 2 {
		t.Fatalf("rows = %d, want 2 (EXPIRED + QUEUED)", got)
	}
}
