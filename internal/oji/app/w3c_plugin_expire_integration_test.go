//go:build integration

package app_test

// 插件同步会话 TTL 清理的 L3 集成测试（08 §2.9-4；真 PostgreSQL，-p 1）。
//
// 证明四件事：
//   1. 过期 ACTIVE 会话被置 TERMINATED，且其 RUNNING 审计行一并置终态
//      （completion_reason=expired，finished_at 落库）；
//   2. 未过期会话与其运行行完全不动；
//   3. 重复执行幂等（第二次不再改任何行，CAS 不重复写终态）；
//   4. 自愈：上一轮只终止了会话、运行行仍 RUNNING 时，下一轮按状态补收尾；
//      全程只 UPDATE，不删除任何行。

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/repo"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/test/testutil"
)

const (
	expireUserID  = "0192f0c4-7a3b-7c4d-8e9f-0000000e1001"
	expireAuthID  = "0192f0c4-7a3b-7c4d-8e9f-0000000e1002"
	expireNowTime = "now"
)

// expireStack is one scratch database with the real plugin-sync repository.
type expireStack struct {
	ctx     context.Context
	pool    *pgxpool.Pool
	service *app.PluginSyncService
	now     time.Time
}

// expireOpen builds the stack and the single authorization row (sessions FK it).
func expireOpen(t *testing.T) *expireStack {
	t.Helper()
	testutil.RequirePostgres(t, "插件同步会话 TTL 清理（真 PostgreSQL）")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("db.New: %v", err)
	}
	t.Cleanup(database.Close)

	syncRepo := repo.NewPluginSyncRepo(database.Pool())
	service := app.NewPluginSyncService(syncRepo, syncRepo, nil, database, clock.System{}, ids.New(clock.System{}))
	stack := &expireStack{ctx: ctx, pool: database.Pool(), service: service, now: time.Now().UTC()}
	stack.exec(t, `INSERT INTO oj.plugin_authorizations (id, user_id, platform, status)
		VALUES ($1, $2, 'LUOGU', 'ACTIVE')`, uuid.MustParse(expireAuthID), uuid.MustParse(expireUserID))
	return stack
}

// exec runs one statement.
func (s *expireStack) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := s.pool.Exec(s.ctx, query, args...); err != nil {
		t.Fatalf("exec (%s): %v", query, err)
	}
}

// seed inserts one session + its audit run.
func (s *expireStack) seed(t *testing.T, id string, sessionStatus string,
	expiresAt time.Time, runStatus string) uuid.UUID {
	t.Helper()
	sessionID := uuid.MustParse(id)
	s.exec(t, `INSERT INTO oj.plugin_sync_sessions
		(id, authorization_id, user_id, platform, request_id_hash, status, expected_page, per_page,
		 remote_count, expires_at)
		VALUES ($1, $2, $3, 'LUOGU', $4, $5, 1, 20, 100, $6)`,
		sessionID, uuid.MustParse(expireAuthID), uuid.MustParse(expireUserID),
		"req-"+id[len(id)-6:], sessionStatus, expiresAt)
	s.exec(t, `INSERT INTO oj.plugin_sync_runs
		(id, authorization_id, user_id, platform, status, remote_count)
		VALUES ($1, $2, $3, 'LUOGU', $4, 100)`,
		sessionID, uuid.MustParse(expireAuthID), uuid.MustParse(expireUserID), runStatus)
	return sessionID
}

// sessionState reads the session status.
func (s *expireStack) sessionState(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var status string
	if err := s.pool.QueryRow(s.ctx,
		"SELECT status FROM oj.plugin_sync_sessions WHERE id = $1", id).Scan(&status); err != nil {
		t.Fatalf("read session %s: %v", id, err)
	}
	return status
}

// runState reads one audit row.
type runState struct {
	Status   string
	Reason   *string
	Finished *time.Time
}

func (s *expireStack) runState(t *testing.T, id uuid.UUID) runState {
	t.Helper()
	var state runState
	if err := s.pool.QueryRow(s.ctx, `SELECT status, completion_reason, finished_at
		FROM oj.plugin_sync_runs WHERE id = $1`, id).
		Scan(&state.Status, &state.Reason, &state.Finished); err != nil {
		t.Fatalf("read run %s: %v", id, err)
	}
	return state
}

// countRows counts rows in one table (nothing may be deleted by the sweep).
func (s *expireStack) countRows(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(s.ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// TestIntegrationExpireTerminatesSessionAndRun covers the main sweep path.
func TestIntegrationExpireTerminatesSessionAndRun(t *testing.T) {
	stack := expireOpen(t)
	expiredID := stack.seed(t, "0192f0c4-7a3b-7c4d-8e9f-0000000e1101", domain.PluginSyncSessionActive,
		stack.now.Add(-time.Minute), domain.PluginSyncRunRunning)
	aliveID := stack.seed(t, "0192f0c4-7a3b-7c4d-8e9f-0000000e1102", domain.PluginSyncSessionActive,
		stack.now.Add(20*time.Minute), domain.PluginSyncRunRunning)

	expired, err := stack.service.ExpireSessions(stack.ctx, stack.now)
	if err != nil {
		t.Fatalf("ExpireSessions: %v", err)
	}
	if expired != 1 {
		t.Fatalf("expired = %d, want 1（只终止过期会话）", expired)
	}
	if got := stack.sessionState(t, expiredID); got != domain.PluginSyncSessionTerminated {
		t.Fatalf("expired session status = %q, want TERMINATED", got)
	}
	run := stack.runState(t, expiredID)
	if run.Status != domain.PluginSyncRunTerminated {
		t.Fatalf("expired run status = %q, want TERMINATED", run.Status)
	}
	if run.Reason == nil || *run.Reason != domain.PluginSyncTerminationExpired {
		t.Fatalf("completion_reason = %v, want %q", run.Reason, domain.PluginSyncTerminationExpired)
	}
	if run.Finished == nil {
		t.Fatalf("finished_at = nil, want a terminal timestamp")
	}
	// 未过期的不动。
	if got := stack.sessionState(t, aliveID); got != domain.PluginSyncSessionActive {
		t.Fatalf("unexpired session status = %q, want ACTIVE", got)
	}
	if aliveRun := stack.runState(t, aliveID); aliveRun.Status != domain.PluginSyncRunRunning {
		t.Fatalf("unexpired run status = %q, want RUNNING", aliveRun.Status)
	}
	// 只 UPDATE 不删。
	if got := stack.countRows(t, "oj.plugin_sync_sessions"); got != 2 {
		t.Fatalf("sessions = %d, want 2（清理不删行）", got)
	}
	if got := stack.countRows(t, "oj.plugin_sync_runs"); got != 2 {
		t.Fatalf("runs = %d, want 2（清理不删行）", got)
	}
}

// TestIntegrationExpireIsIdempotent covers a repeated sweep.
func TestIntegrationExpireIsIdempotent(t *testing.T) {
	stack := expireOpen(t)
	expiredID := stack.seed(t, "0192f0c4-7a3b-7c4d-8e9f-0000000e1201", domain.PluginSyncSessionActive,
		stack.now.Add(-time.Minute), domain.PluginSyncRunRunning)

	if _, err := stack.service.ExpireSessions(stack.ctx, stack.now); err != nil {
		t.Fatalf("first sweep: %v", err)
	}
	first := stack.runState(t, expiredID)
	if first.Finished == nil {
		t.Fatalf("finished_at = nil after the first sweep")
	}

	expired, err := stack.service.ExpireSessions(stack.ctx, stack.now)
	if err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if expired != 0 {
		t.Fatalf("second sweep expired = %d, want 0", expired)
	}
	second := stack.runState(t, expiredID)
	if second.Status != domain.PluginSyncRunTerminated || second.Reason == nil ||
		*second.Reason != domain.PluginSyncTerminationExpired {
		t.Fatalf("run after replay = %+v, want unchanged TERMINATED/expired", second)
	}
	if second.Finished == nil || !second.Finished.Equal(*first.Finished) {
		t.Fatalf("finished_at changed on replay (%v -> %v); CAS must not rewrite it",
			first.Finished, second.Finished)
	}
}

// TestIntegrationExpireRepairsTerminatedSessionWithRunningRun covers the self-healing
// selection: a session already TERMINATED but with a still-RUNNING audit row is fixed
// by the next sweep even though no new session expired.
func TestIntegrationExpireRepairsTerminatedSessionWithRunningRun(t *testing.T) {
	stack := expireOpen(t)
	halfDoneID := stack.seed(t, "0192f0c4-7a3b-7c4d-8e9f-0000000e1301",
		domain.PluginSyncSessionTerminated, stack.now.Add(20*time.Minute), domain.PluginSyncRunRunning)

	expired, err := stack.service.ExpireSessions(stack.ctx, stack.now)
	if err != nil {
		t.Fatalf("ExpireSessions: %v", err)
	}
	if expired != 0 {
		t.Fatalf("expired = %d, want 0（没有新过期会话）", expired)
	}
	run := stack.runState(t, halfDoneID)
	if run.Status != domain.PluginSyncRunTerminated || run.Reason == nil ||
		*run.Reason != domain.PluginSyncTerminationExpired {
		t.Fatalf("run = %+v, want TERMINATED/expired（按状态自愈）", run)
	}
}
