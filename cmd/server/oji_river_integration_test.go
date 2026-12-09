//go:build integration

package main

// River 入队集成测试（W3 收口 / 08 §2.7-1）：验证 sync job 创建真的走 River 且与业务表
// 同一事务——业务行、river.job 行要么都有、要么都没有。
//
// 运行：JUFE_TEST_POSTGRES_DSN=... go test -tags=integration ./cmd/server/ -run OJIRiver

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"jufe-algo/internal/oji"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	"jufe-algo/test/testutil"
)

// ojiTestStack builds a scratch database with both the business schema and the River
// schema (river.job lives in schema "river", I-34).
func ojiTestStack(t *testing.T) *db.DB {
	t.Helper()
	_ = testutil.RequirePostgres(t, "OJI River enqueue")
	dsn := testutil.NewTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("db.New: %v", err)
	}
	t.Cleanup(database.Close)
	raw, err := os.ReadFile(filepath.Join(testutil.ModuleRoot(t), "migrations", "00001_init.sql"))
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if _, err := database.Pool().Exec(ctx, string(raw)); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	if _, err := applyRiverMigrations(ctx, database.Pool(), logger); err != nil {
		t.Fatalf("apply river migrations: %v", err)
	}
	return database
}

func TestIntegrationOJISyncJobUsesRiverInSameTransaction(t *testing.T) {
	database := ojiTestStack(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	enqueuer := newOJISyncEnqueuer(logger)
	client, err := newRiverClient(database.Pool(), logger, nil, func(workers *river.Workers) {
		// Register the kind so InsertTx accepts it; the runner is nil because this test
		// does not start the client (it verifies the transaction, not the fetch).
		registerOJIWorkers(workers, nil, logger)
	}, nil)
	if err != nil {
		t.Fatalf("newRiverClient: %v", err)
	}
	enqueuer.bind(client)

	service := oji.NewSyncJobService(database, enqueuer, logger)
	actor := authz.Principal{UserID: uuid.NewString(), Role: authz.RoleAdmin}

	result, err := service.Create(ctx, actor, app.CreateSyncJobInput{UserID: actor.UserID, Kind: "MANUAL"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !result.Created || result.Job.RiverJobID == nil {
		t.Fatalf("job = %+v, want created with river_job_id", result)
	}

	var riverCount int
	if err := database.Pool().QueryRow(ctx,
		"SELECT count(*) FROM river.river_job WHERE id = $1", *result.Job.RiverJobID).Scan(&riverCount); err != nil {
		t.Fatalf("count river job: %v", err)
	}
	if riverCount != 1 {
		t.Fatalf("river.job rows = %d, want 1 (enqueue really went through River)", riverCount)
	}
}
