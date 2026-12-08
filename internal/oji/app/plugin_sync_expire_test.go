package app_test

// 插件同步会话 TTL 清理用例（08 §2.9-4）：过期会话终止 + 其 RUNNING 审计行收尾。
//
// 纯 fake 端口，覆盖四条行为：过期终止、运行行终态+原因、重复执行幂等、未过期不动；
// 真实 SQL/并发由 w3c_plugin_expire_integration_test.go（真 PG）覆盖。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

// expireRig builds the service over the shared fake store.
type expireRig struct {
	store   *fakeSyncStore
	service *app.PluginSyncService
}

// newExpireRig seeds nothing; callers add sessions/runs.
func newExpireRig() *expireRig {
	store := newFakeSyncStore()
	return &expireRig{store: store,
		service: newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})}
}

// seedSession inserts one session (status per caller) and one audit run.
func (r *expireRig) seed(t *testing.T, id string, status string, expiresAt time.Time, runStatus string) {
	t.Helper()
	r.store.sessions[id] = app.PluginSyncSession{
		ID: id, AuthorizationID: syncAuthID, UserID: syncUserID, Platform: "LUOGU",
		Status: status, ExpiresAt: expiresAt, RemoteCount: 42,
	}
	r.store.runs[id] = app.PluginSyncRun{
		ID: id, AuthorizationID: syncAuthID, UserID: syncUserID, Platform: "LUOGU",
		Status: runStatus, RemoteCount: 42,
	}
}

// TestExpireSessionsTerminatesSessionAndRun covers 过期会话与其 RUNNING 运行行一起收尾。
func TestExpireSessionsTerminatesSessionAndRun(t *testing.T) {
	rig := newExpireRig()
	rig.seed(t, "expired-1", domain.PluginSyncSessionActive, syncNow.Add(-time.Minute), domain.PluginSyncRunRunning)
	rig.seed(t, "alive-1", domain.PluginSyncSessionActive, syncNow.Add(10*time.Minute), domain.PluginSyncRunRunning)

	expired, err := rig.service.ExpireSessions(context.Background(), syncNow)
	if err != nil {
		t.Fatalf("ExpireSessions: %v", err)
	}
	if expired != 1 {
		t.Fatalf("expired = %d, want 1（只终止过期会话）", expired)
	}
	session := rig.store.sessions["expired-1"]
	if session.Status != domain.PluginSyncSessionTerminated {
		t.Fatalf("session status = %q, want TERMINATED", session.Status)
	}
	run := rig.store.runs["expired-1"]
	if run.Status != domain.PluginSyncRunTerminated {
		t.Fatalf("run status = %q, want TERMINATED", run.Status)
	}
	if run.CompletionReason == nil || *run.CompletionReason != domain.PluginSyncTerminationExpired {
		t.Fatalf("completion_reason = %v, want %q", run.CompletionReason, domain.PluginSyncTerminationExpired)
	}
	if run.RemoteCount != 42 || run.FetchedCount != 0 {
		t.Fatalf("run counts = %d/%d, want the audit row values preserved", run.RemoteCount, run.FetchedCount)
	}
	// 未过期会话完全不动。
	alive := rig.store.sessions["alive-1"]
	if alive.Status != domain.PluginSyncSessionActive {
		t.Fatalf("unexpired session status = %q, want ACTIVE（未过期不动）", alive.Status)
	}
	if aliveRun := rig.store.runs["alive-1"]; aliveRun.Status != domain.PluginSyncRunRunning {
		t.Fatalf("unexpired run status = %q, want RUNNING（未过期不动）", aliveRun.Status)
	}
}

// TestExpireSessionsIsIdempotent covers 重复执行：不再终止、不再写终态。
func TestExpireSessionsIsIdempotent(t *testing.T) {
	rig := newExpireRig()
	rig.seed(t, "expired-1", domain.PluginSyncSessionActive, syncNow.Add(-time.Minute), domain.PluginSyncRunRunning)
	ctx := context.Background()

	if expired, err := rig.service.ExpireSessions(ctx, syncNow); err != nil || expired != 1 {
		t.Fatalf("first sweep = (%d, %v), want (1, nil)", expired, err)
	}
	finishCalls := len(rig.store.finishRunCalls)

	expired, err := rig.service.ExpireSessions(ctx, syncNow)
	if err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if expired != 0 {
		t.Fatalf("second sweep expired = %d, want 0", expired)
	}
	if got := len(rig.store.finishRunCalls); got != finishCalls {
		t.Fatalf("finishRun calls = %d after replay, want %d（CAS 不重复写终态）", got, finishCalls)
	}
}

// TestExpireSessionsRepairsTerminatedSessionWithRunningRun covers 自愈：上一轮只终止了
// 会话、运行行仍 RUNNING 时，下一轮按状态补收尾（不是只处理「本轮刚过期」的会话）。
func TestExpireSessionsRepairsTerminatedSessionWithRunningRun(t *testing.T) {
	rig := newExpireRig()
	// 未过期但已 TERMINATED（例如上一轮清理只完成了第一步）。
	rig.seed(t, "half-done", domain.PluginSyncSessionTerminated, syncNow.Add(10*time.Minute), domain.PluginSyncRunRunning)

	expired, err := rig.service.ExpireSessions(context.Background(), syncNow)
	if err != nil {
		t.Fatalf("ExpireSessions: %v", err)
	}
	if expired != 0 {
		t.Fatalf("expired = %d, want 0（没有新过期会话）", expired)
	}
	run := rig.store.runs["half-done"]
	if run.Status != domain.PluginSyncRunTerminated || run.CompletionReason == nil ||
		*run.CompletionReason != domain.PluginSyncTerminationExpired {
		t.Fatalf("run = %+v, want TERMINATED/expired（按状态自愈）", run)
	}
}

// TestExpireSessionsAlreadyTerminalRunIsUntouched covers 运行行已是终态时不改原因。
func TestExpireSessionsAlreadyTerminalRunIsUntouched(t *testing.T) {
	rig := newExpireRig()
	rig.seed(t, "done-1", domain.PluginSyncSessionDone, syncNow.Add(-time.Minute), domain.PluginSyncRunSucceeded)

	if expired, err := rig.service.ExpireSessions(context.Background(), syncNow); err != nil || expired != 0 {
		t.Fatalf("sweep = (%d, %v), want (0, nil)", expired, err)
	}
	if run := rig.store.runs["done-1"]; run.Status != domain.PluginSyncRunSucceeded {
		t.Fatalf("run status = %q, want SUCCEEDED（终态不动）", run.Status)
	}
}

// TestExpireSessionsFallsBackToClock covers now 零值时用注入时钟（周期作业的调用形态）。
func TestExpireSessionsFallsBackToClock(t *testing.T) {
	rig := newExpireRig()
	rig.seed(t, "expired-1", domain.PluginSyncSessionActive, syncNow.Add(-time.Minute), domain.PluginSyncRunRunning)

	expired, err := rig.service.ExpireSessions(context.Background(), time.Time{})
	if err != nil || expired != 1 {
		t.Fatalf("sweep = (%d, %v), want (1, nil) using the injected clock", expired, err)
	}
}
