//go:build integration

package repo_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/oji/internal/repo"
)

// overviewQueryTracer counts SELECT statements on the test-only pool's real pgx
// connection config. Production code is untouched: the test builds its own pool.
type overviewQueryTracer struct {
	mu      sync.Mutex
	selects int
}

// isSelectSQL skips sqlc's leading "-- name:" comment lines before classifying the
// statement; pgx receives the generated SQL text verbatim.
func isSelectSQL(sql string) bool {
	for _, line := range strings.Split(sql, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "--") {
			continue
		}
		return strings.HasPrefix(strings.ToUpper(line), "SELECT")
	}
	return false
}

func (t *overviewQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if isSelectSQL(data.SQL) {
		t.mu.Lock()
		t.selects++
		t.mu.Unlock()
	}
	return ctx
}

func (t *overviewQueryTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (t *overviewQueryTracer) reset() {
	t.mu.Lock()
	t.selects = 0
	t.mu.Unlock()
}

func (t *overviewQueryTracer) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.selects
}

func tracedOverviewPool(t *testing.T, dsn string, tracer pgx.QueryTracer) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	cfg.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("open traced pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func insertOverviewJob(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID, platform, status string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status)
		VALUES ($1::uuid, $2::uuid, $3, 'MANUAL', $4)`,
		uuid.NewString(), userID, platform, status); err != nil {
		t.Fatalf("insert sync job %s/%s: %v", platform, status, err)
	}
}

// seedHeavyOverviewRows adds rows for the same user and other users without changing
// the number of platforms: auth history, jobs, runs, accounts and states all grow.
func seedHeavyOverviewRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID string, base time.Time) {
	t.Helper()
	future := base.Add(24 * time.Hour)
	for _, platform := range []string{"ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE"} {
		insertBoundAccount(t, ctx, pool, userID, platform, "heavy_"+platform)
		insertBoundSyncState(t, ctx, pool, userID, platform, boundTime(base.Add(-time.Hour)))
	}
	authIDs := map[string][]string{}
	for _, platform := range ojcatalog.PluginCodes() {
		for index := 0; index < 12; index++ {
			status, expires, revoked := "PENDING", (*time.Time)(nil), (*time.Time)(nil)
			if index%3 == 1 {
				status, expires = "ACTIVE", &future
			}
			if index%3 == 2 {
				status, expires, revoked = "REVOKED", &future, boundTime(base.Add(-time.Hour))
			}
			authIDs[platform] = append(authIDs[platform],
				insertPluginAuthorization(t, ctx, pool, userID, platform, status, expires, revoked))
		}
		for index := 0; index < 15; index++ {
			authID := authIDs[platform][index%len(authIDs[platform])]
			status, finished := "FAILED", boundTime(base.Add(-time.Duration(index+1)*time.Minute))
			if index == 0 {
				status, finished = "SUCCEEDED", boundTime(base.Add(-time.Minute))
			}
			if index == 1 {
				status, finished = "RUNNING", nil
			}
			insertPluginRun(t, ctx, pool, userID, platform, authID, status, finished)
		}
	}
	for _, platform := range ojcatalog.Codes() {
		for index := 0; index < 10; index++ {
			status := "SUCCEEDED"
			if index == 0 {
				status = "FAILED"
			}
			insertOverviewJob(t, ctx, pool, userID, platform, status)
		}
	}
	for other := 0; other < 12; other++ {
		otherUser := uuid.NewString()
		insertBoundAccount(t, ctx, pool, otherUser, "CODEFORCES", "other_"+otherUser[:8])
		insertBoundSyncState(t, ctx, pool, otherUser, "CODEFORCES", boundTime(base.Add(-time.Hour)))
		otherAuth := insertPluginAuthorization(t, ctx, pool, otherUser, "LUOGU", "ACTIVE", &future, nil)
		insertPluginRun(t, ctx, pool, otherUser, "LUOGU", otherAuth, "SUCCEEDED", boundTime(base.Add(-time.Minute)))
		insertOverviewJob(t, ctx, pool, otherUser, "CODEFORCES", "SUCCEEDED")
	}
}

// TestIntegrationOverviewRepoFixedQueryBudget locks F-6: one Load is a constant set
// of bulk SELECTs (six), independent of how many auth rows, runs, jobs, accounts or
// other users exist, and the snapshot still contains every row it must project.
func TestIntegrationOverviewRepoFixedQueryBudget(t *testing.T) {
	pool, dsn := integrationPool(t)
	defer pool.Close()
	ctx := context.Background()
	base := time.Date(2026, 12, 8, 4, 0, 0, 0, time.UTC)
	tracer := &overviewQueryTracer{}
	overviewPool := tracedOverviewPool(t, dsn, tracer)
	overviewRepo := repo.NewOverviewRepo(overviewPool)

	userID := uuid.NewString()
	insertBoundAccount(t, ctx, pool, userID, "CODEFORCES", "fixed_budget_cf")
	insertBoundSyncState(t, ctx, pool, userID, "CODEFORCES", boundTime(base.Add(-time.Hour)))

	tracer.reset()
	baseline, err := overviewRepo.Load(ctx, userID)
	if err != nil {
		t.Fatalf("baseline Load: %v", err)
	}
	baselineQueries := tracer.count()
	if baselineQueries != 6 {
		t.Fatalf("baseline SELECT count = %d, want 6 (accounts, authorizations, states, latest jobs, latest runs, plugin success)", baselineQueries)
	}
	if len(baseline.Accounts) != 1 || len(baseline.Authorizations) != 0 || len(baseline.LatestRuns) != 0 || len(baseline.LatestJobs) != 0 {
		t.Fatalf("baseline snapshot = %+v", baseline)
	}

	seedHeavyOverviewRows(t, ctx, pool, userID, base)

	tracer.reset()
	heavy, err := overviewRepo.Load(ctx, userID)
	if err != nil {
		t.Fatalf("heavy Load: %v", err)
	}
	if got := tracer.count(); got != baselineQueries {
		t.Fatalf("heavy SELECT count = %d, want same fixed budget %d (no N+1)", got, baselineQueries)
	}
	if len(heavy.Accounts) != len(ojcatalog.Codes()) {
		t.Fatalf("heavy accounts = %d, want %d", len(heavy.Accounts), len(ojcatalog.Codes()))
	}
	if len(heavy.Authorizations) != 12*len(ojcatalog.PluginCodes()) {
		t.Fatalf("heavy authorizations = %d, want %d", len(heavy.Authorizations), 12*len(ojcatalog.PluginCodes()))
	}
	if len(heavy.States) != len(ojcatalog.Codes()) {
		t.Fatalf("heavy states = %d, want %d", len(heavy.States), len(ojcatalog.Codes()))
	}
	if len(heavy.LatestJobs) != len(ojcatalog.Codes()) {
		t.Fatalf("latest jobs = %d, want one per platform %d", len(heavy.LatestJobs), len(ojcatalog.Codes()))
	}
	if len(heavy.LatestRuns) != len(ojcatalog.PluginCodes()) {
		t.Fatalf("latest runs = %d, want one per plugin platform %d", len(heavy.LatestRuns), len(ojcatalog.PluginCodes()))
	}
	if len(heavy.PluginSuccessAt) != len(ojcatalog.PluginCodes()) {
		t.Fatalf("plugin success watermarks = %d, want %d", len(heavy.PluginSuccessAt), len(ojcatalog.PluginCodes()))
	}
	seenOwners := map[string]bool{}
	for _, run := range heavy.LatestRuns {
		if run.AuthorizationID == "" {
			t.Fatalf("latest run for %s lost authorization_id", run.Platform)
		}
		seenOwners[run.AuthorizationID] = true
	}
	if len(seenOwners) != len(ojcatalog.PluginCodes()) {
		t.Fatalf("distinct latest-run owners = %d, want %d", len(seenOwners), len(ojcatalog.PluginCodes()))
	}

	// Another (heavily seeded) user sees the same fixed number of queries.
	otherUser := uuid.NewString()
	insertBoundAccount(t, ctx, pool, otherUser, "CODEFORCES", "other_budget_cf")
	insertBoundSyncState(t, ctx, pool, otherUser, "CODEFORCES", boundTime(base.Add(-time.Hour)))
	otherAuth := insertPluginAuthorization(t, ctx, pool, otherUser, "LUOGU", "ACTIVE", boundTime(base.Add(24*time.Hour)), nil)
	insertPluginRun(t, ctx, pool, otherUser, "LUOGU", otherAuth, "FAILED", boundTime(base.Add(-time.Minute)))
	insertOverviewJob(t, ctx, pool, otherUser, "CODEFORCES", "FAILED")
	for index := 0; index < 5; index++ {
		insertPluginAuthorization(t, ctx, pool, otherUser, "QOJ", "PENDING", nil, nil)
	}
	tracer.reset()
	if _, err := overviewRepo.Load(ctx, otherUser); err != nil {
		t.Fatalf("other Load: %v", err)
	}
	if got := tracer.count(); got != baselineQueries {
		t.Fatalf("other user SELECT count = %d, want fixed budget %d", got, baselineQueries)
	}
}
