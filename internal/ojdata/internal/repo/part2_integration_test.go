//go:build integration

package repo_test

// Part-2 integration: ranking snapshot idempotency and keyset stability.

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/test/testutil"
)

type part2Clock struct{ now time.Time }

func (c part2Clock) Now() time.Time { return c.now }

// newStackWithDB is newStack plus the tx-aware facade needed by snapshot writes.
func newStackWithDB(t *testing.T, now time.Time) (*app.IngestService, *repo.Repo, *pgxpool.Pool, *db.DB) {
	t.Helper()
	_ = testutil.RequirePostgres(t, "OJD part-2 ranking snapshots")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dsn := testutil.NewTestDatabase(t)
	migration := filepath.Join(testutil.ModuleRoot(t), "migrations", "00001_init.sql")
	sqlBytes, err := os.ReadFile(migration)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(database.Close)
	if _, err := database.Pool().Exec(ctx, string(sqlBytes)); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	store := repo.New(database.Pool())
	ingest := app.NewIngestService(store, database, part2Clock{now: now}, itIDs{})
	return ingest, store, database.Pool(), database
}

// TestIntegrationRankingSnapshotIsIdempotent proves RefreshAll twice yields the
// same ranked rows: same count and the same (rank,user,score) sequence.
func TestIntegrationRankingSnapshotIsIdempotent(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, domain.Shanghai) // Monday
	ingest, store, pool, database := newStackWithDB(t, now)
	ctx := context.Background()
	ingestUser := func(offset string, keys ...string) {
		userID := newUser(t, pool)
		subs := make([]app.NewSubmission, 0, len(keys))
		for i, key := range keys {
			subs = append(subs, app.NewSubmission{Platform: "CodeForces",
				ExternalSubmitID: offset + string(rune('a'+i)), ProblemKey: key,
				Verdict: "AC", SubmittedAt: now.Add(-time.Hour)})
		}
		if _, err := ingest.Ingest(ctx, app.IngestInput{UserID: userID, Platform: "CodeForces",
			FullHistory: true, Submissions: subs}); err != nil {
			t.Fatalf("ingest: %v", err)
		}
	}
	ingestUser("u1", "1-A")
	ingestUser("u2", "1-A", "2-B")

	service := app.NewRankingService(store, database, ids.New(clock.System{}), part2Clock{now}, nil)
	if err := service.RefreshAll(ctx); err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	first, err := store.GetLatestSnapshot(ctx, "GLOBAL", "", "CAREER", now)
	if err != nil || first == nil {
		t.Fatalf("snapshot after first refresh: %v %v", first, err)
	}
	rowsFirst, err := store.ListRankingEntries(ctx, first.ID, 0, 100)
	if err != nil {
		t.Fatalf("list first: %v", err)
	}
	if err := service.RefreshAll(ctx); err != nil {
		t.Fatalf("second refresh: %v", err)
	}
	second, err := store.GetLatestSnapshot(ctx, "GLOBAL", "", "CAREER", now)
	if err != nil || second == nil {
		t.Fatalf("snapshot after second refresh: %v %v", second, err)
	}
	rowsSecond, err := store.ListRankingEntries(ctx, second.ID, 0, 100)
	if err != nil {
		t.Fatalf("list second: %v", err)
	}
	if len(rowsFirst) != len(rowsSecond) || len(rowsFirst) == 0 {
		t.Fatalf("row count changed: %d -> %d", len(rowsFirst), len(rowsSecond))
	}
	for i := range rowsFirst {
		if rowsFirst[i].Rank != rowsSecond[i].Rank || rowsFirst[i].UserID != rowsSecond[i].UserID ||
			rowsFirst[i].Score != rowsSecond[i].Score {
			t.Fatalf("row %d changed: %+v vs %+v", i, rowsFirst[i], rowsSecond[i])
		}
	}
	// Keyset stability: the same AfterRank returns identical rows twice.
	pageA, err := store.ListRankingEntries(ctx, second.ID, rowsSecond[0].Rank, 1)
	if err != nil {
		t.Fatalf("page A: %v", err)
	}
	pageB, err := store.ListRankingEntries(ctx, second.ID, rowsSecond[0].Rank, 1)
	if err != nil {
		t.Fatalf("page B: %v", err)
	}
	if len(pageA) != len(pageB) || (len(pageA) == 1 && pageA[0].UserID != pageB[0].UserID) {
		t.Fatalf("keyset page unstable: %+v vs %+v", pageA, pageB)
	}
}
