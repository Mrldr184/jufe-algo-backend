//go:build integration

package app_test

// 插件同步会话 TTL 清理的 L3 集成测试（《数据从哪里来》；真 PostgreSQL）：
// 过期 ACTIVE 会话与 RUNNING 运行一并收尾（expired/finished_at）；未过期不动；
// 重复执行幂等；已 TERMINATED 但运行仍 RUNNING 的按状态自愈；全程只 UPDATE 不删行。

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
	expireUserID = "0192f0c4-7a3b-7c4d-8e9f-0000000e1001"
	expireAuthID = "0192f0c4-7a3b-7c4d-8e9f-0000000e1002"
)

type expireStack struct {
	ctx     context.Context
	pool    *pgxpool.Pool
	service *app.PluginSyncService
	now     time.Time
}

func expireOpen(t *testing.T) *expireStack {
	t.Helper()
	testutil.RequirePostgres(t, "插件同步会话 TTL 清理（真 PostgreSQL）")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	database, err := db.New(ctx, db.Config{URL: dsn}, slog.New(slog.NewTextHandler(io.Discard, nil)))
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

func (s *expireStack) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := s.pool.Exec(s.ctx, query, args...); err != nil {
		t.Fatalf("exec (%s): %v", query, err)
	}
}

func (s *expireStack) seed(t *testing.T, id, sessionStatus string, expiresAt time.Time, runStatus string) uuid.UUID {
	t.Helper()
	sessionID := uuid.MustParse(id)
	s.exec(t, `INSERT INTO oj.plugin_sync_sessions
		(id, authorization_id, user_id, platform, request_id_hash, status, expected_page, per_page, remote_count, expires_at)
		VALUES ($1, $2, $3, 'LUOGU', $4, $5, 1, 20, 100, $6)`,
		sessionID, uuid.MustParse(expireAuthID), uuid.MustParse(expireUserID), "req-"+id[len(id)-6:], sessionStatus, expiresAt)
	s.exec(t, `INSERT INTO oj.plugin_sync_runs
		(id, authorization_id, user_id, platform, status, remote_count)
		VALUES ($1, $2, $3, 'LUOGU', $4, 100)`,
		sessionID, uuid.MustParse(expireAuthID), uuid.MustParse(expireUserID), runStatus)
	return sessionID
}

func (s *expireStack) sessionState(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var status string
	if err := s.pool.QueryRow(s.ctx, "SELECT status FROM oj.plugin_sync_sessions WHERE id = $1", id).Scan(&status); err != nil {
		t.Fatalf("read session %s: %v", id, err)
	}
	return status
}

type runState struct {
	Status   string
	Reason   *string
	Finished *time.Time
}

func (s *expireStack) runState(t *testing.T, id uuid.UUID) runState {
	t.Helper()
	var state runState
	if err := s.pool.QueryRow(s.ctx, `SELECT status, completion_reason, finished_at
		FROM oj.plugin_sync_runs WHERE id = $1`, id).Scan(&state.Status, &state.Reason, &state.Finished); err != nil {
		t.Fatalf("read run %s: %v", id, err)
	}
	return state
}

func (s *expireStack) countRows(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(s.ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func (s *expireStack) expire(t *testing.T, want int) {
	t.Helper()
	expired, err := s.service.ExpireSessions(s.ctx, s.now)
	if err != nil || expired != want {
		t.Fatalf("ExpireSessions = (%d, %v), want (%d, nil)", expired, err, want)
	}
}

func TestIntegrationExpireTerminatesSessionAndRun(t *testing.T) {
	stack := expireOpen(t)
	expiredID := stack.seed(t, "0192f0c4-7a3b-7c4d-8e9f-0000000e1101", domain.PluginSyncSessionActive,
		stack.now.Add(-time.Minute), domain.PluginSyncRunRunning)
	aliveID := stack.seed(t, "0192f0c4-7a3b-7c4d-8e9f-0000000e1102", domain.PluginSyncSessionActive,
		stack.now.Add(20*time.Minute), domain.PluginSyncRunRunning)
	stack.expire(t, 1)
	run := stack.runState(t, expiredID)
	if stack.sessionState(t, expiredID) != domain.PluginSyncSessionTerminated ||
		run.Status != domain.PluginSyncRunTerminated || run.Reason == nil ||
		*run.Reason != domain.PluginSyncTerminationExpired || run.Finished == nil {
		t.Fatalf("expired session=%s run=%+v, want TERMINATED/expired/finished_at", stack.sessionState(t, expiredID), run)
	}
	if stack.sessionState(t, aliveID) != domain.PluginSyncSessionActive ||
		stack.runState(t, aliveID).Status != domain.PluginSyncRunRunning {
		t.Fatal("未过期会话/运行必须不动")
	}
	if stack.countRows(t, "oj.plugin_sync_sessions") != 2 || stack.countRows(t, "oj.plugin_sync_runs") != 2 {
		t.Fatal("清理不得删除会话或运行行")
	}
}

func TestIntegrationExpireIsIdempotent(t *testing.T) {
	stack := expireOpen(t)
	expiredID := stack.seed(t, "0192f0c4-7a3b-7c4d-8e9f-0000000e1201", domain.PluginSyncSessionActive,
		stack.now.Add(-time.Minute), domain.PluginSyncRunRunning)
	stack.expire(t, 1)
	first := stack.runState(t, expiredID)
	if first.Finished == nil {
		t.Fatal("finished_at = nil after first sweep")
	}
	stack.expire(t, 0)
	second := stack.runState(t, expiredID)
	if second.Status != domain.PluginSyncRunTerminated || second.Reason == nil ||
		*second.Reason != domain.PluginSyncTerminationExpired ||
		second.Finished == nil || !second.Finished.Equal(*first.Finished) {
		t.Fatalf("run after replay = %+v, want unchanged TERMINATED/expired and finished_at %v", second, first.Finished)
	}
}

func TestIntegrationExpireRepairsTerminatedSessionWithRunningRun(t *testing.T) {
	stack := expireOpen(t)
	halfDoneID := stack.seed(t, "0192f0c4-7a3b-7c4d-8e9f-0000000e1301",
		domain.PluginSyncSessionTerminated, stack.now.Add(20*time.Minute), domain.PluginSyncRunRunning)
	stack.expire(t, 0)
	if run := stack.runState(t, halfDoneID); run.Status != domain.PluginSyncRunTerminated ||
		run.Reason == nil || *run.Reason != domain.PluginSyncTerminationExpired {
		t.Fatalf("run = %+v, want TERMINATED/expired repaired by status", run)
	}
}
