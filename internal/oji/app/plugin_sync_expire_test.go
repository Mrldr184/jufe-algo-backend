package app_test

// 插件同步会话 TTL 清理用例（《数据从哪里来》）：过期会话终止 + 其 RUNNING 审计行收尾。
// 真实 SQL/并发由插件过期 L3 集成测试（真 PG）覆盖。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

type expireRig struct {
	store   *fakeSyncStore
	service *app.PluginSyncService
}

func newExpireRig() *expireRig {
	store := newFakeSyncStore()
	return &expireRig{store: store,
		service: newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})}
}

func (r *expireRig) seed(id, status string, expiresAt time.Time, runStatus string) {
	r.store.sessions[id] = app.PluginSyncSession{
		ID: id, AuthorizationID: syncAuthID, UserID: syncUserID, Platform: "LUOGU",
		Status: status, ExpiresAt: expiresAt, RemoteCount: 42,
	}
	r.store.runs[id] = app.PluginSyncRun{
		ID: id, AuthorizationID: syncAuthID, UserID: syncUserID, Platform: "LUOGU",
		Status: runStatus, RemoteCount: 42,
	}
}

func (r *expireRig) expire(t *testing.T, now time.Time, want int) {
	t.Helper()
	expired, err := r.service.ExpireSessions(context.Background(), now)
	if err != nil || expired != want {
		t.Fatalf("ExpireSessions = (%d, %v), want (%d, nil)", expired, err, want)
	}
}

func TestExpireSessionsTerminatesSessionAndRun(t *testing.T) {
	rig := newExpireRig()
	rig.seed("expired-1", domain.PluginSyncSessionActive, syncNow.Add(-time.Minute), domain.PluginSyncRunRunning)
	rig.seed("alive-1", domain.PluginSyncSessionActive, syncNow.Add(10*time.Minute), domain.PluginSyncRunRunning)
	rig.expire(t, syncNow, 1)
	session, run := rig.store.sessions["expired-1"], rig.store.runs["expired-1"]
	if session.Status != domain.PluginSyncSessionTerminated || run.Status != domain.PluginSyncRunTerminated ||
		run.CompletionReason == nil || *run.CompletionReason != domain.PluginSyncTerminationExpired ||
		run.RemoteCount != 42 || run.FetchedCount != 0 {
		t.Fatalf("expired session=%+v run=%+v, want TERMINATED/expired with audit counts", session, run)
	}
	if alive, aliveRun := rig.store.sessions["alive-1"], rig.store.runs["alive-1"]; alive.Status != domain.PluginSyncSessionActive ||
		aliveRun.Status != domain.PluginSyncRunRunning {
		t.Fatalf("unexpired session/run mutated: %+v / %+v", alive, aliveRun)
	}
}

func TestExpireSessionsIsIdempotent(t *testing.T) {
	rig := newExpireRig()
	rig.seed("expired-1", domain.PluginSyncSessionActive, syncNow.Add(-time.Minute), domain.PluginSyncRunRunning)
	rig.expire(t, syncNow, 1)
	finishCalls := len(rig.store.finishRunCalls)
	rig.expire(t, syncNow, 0)
	if got := len(rig.store.finishRunCalls); got != finishCalls {
		t.Fatalf("finishRun calls = %d after replay, want %d", got, finishCalls)
	}
}

func TestExpireSessionsRepairsTerminatedSessionWithRunningRun(t *testing.T) {
	rig := newExpireRig()
	rig.seed("half-done", domain.PluginSyncSessionTerminated, syncNow.Add(10*time.Minute), domain.PluginSyncRunRunning)
	rig.expire(t, syncNow, 0)
	if run := rig.store.runs["half-done"]; run.Status != domain.PluginSyncRunTerminated ||
		run.CompletionReason == nil || *run.CompletionReason != domain.PluginSyncTerminationExpired {
		t.Fatalf("run = %+v, want TERMINATED/expired repaired by status", run)
	}
}

func TestExpireSessionsAlreadyTerminalRunIsUntouched(t *testing.T) {
	rig := newExpireRig()
	rig.seed("done-1", domain.PluginSyncSessionDone, syncNow.Add(-time.Minute), domain.PluginSyncRunSucceeded)
	rig.expire(t, syncNow, 0)
	if run := rig.store.runs["done-1"]; run.Status != domain.PluginSyncRunSucceeded {
		t.Fatalf("run status = %q, want SUCCEEDED untouched", run.Status)
	}
}

func TestExpireSessionsFallsBackToClock(t *testing.T) {
	rig := newExpireRig()
	rig.seed("expired-1", domain.PluginSyncSessionActive, syncNow.Add(-time.Minute), domain.PluginSyncRunRunning)
	rig.expire(t, time.Time{}, 1)
}
