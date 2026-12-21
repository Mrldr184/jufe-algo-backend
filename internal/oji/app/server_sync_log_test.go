package app_test

// 结构化日志的行为：作业与平台日志能按 job_id / user_id / 平台 / 类型定位，失败带错误码与下次重试。

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/fetch"
)

type recordedSyncLog struct {
	level slog.Level
	attrs map[string]any
}

type recordingSyncLogHandler struct {
	mu      sync.Mutex
	records []recordedSyncLog
}

func (h *recordingSyncLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingSyncLogHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]any, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, recordedSyncLog{level: r.Level, attrs: attrs})
	h.mu.Unlock()
	return nil
}

func (h *recordingSyncLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordingSyncLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *recordingSyncLogHandler) all() []recordedSyncLog {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]recordedSyncLog, len(h.records))
	copy(out, h.records)
	return out
}

func findSyncLog(t *testing.T, logs *recordingSyncLogHandler, match func(recordedSyncLog) bool) recordedSyncLog {
	t.Helper()
	for _, record := range logs.all() {
		if match(record) {
			return record
		}
	}
	t.Fatalf("no log matched; records=%v", logs.all())
	return recordedSyncLog{}
}

func assertLogAttrs(t *testing.T, record recordedSyncLog, want map[string]any) {
	t.Helper()
	for key, value := range want {
		got, ok := record.attrs[key]
		if !ok || got != value {
			t.Fatalf("log attr %s=%v (present=%v), want %v; attrs=%v", key, got, ok, value, record.attrs)
		}
	}
}

func assertLogDoesNotExposeUser(t *testing.T, logs *recordingSyncLogHandler, handle string) {
	t.Helper()
	for _, record := range logs.all() {
		for key, value := range record.attrs {
			lower := strings.ToLower(key)
			if strings.Contains(lower, "token") || strings.Contains(lower, "cookie") || strings.Contains(lower, "username") || strings.Contains(lower, "response") {
				t.Fatalf("sync log exposes sensitive attr %q", key)
			}
			if strings.Contains(fmt.Sprint(value), handle) {
				t.Fatalf("sync log attr %s leaked bound handle", key)
			}
		}
	}
}

func TestServerSyncSuccessLogsCarryJobContext(t *testing.T) {
	logs := &recordingSyncLogHandler{}
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("105", "1679-B", "OK", 1_700_000_105))}
	rig := newPipelineRigWith(t, func(deps *app.ServerSyncDeps) { deps.Logger = slog.New(logs) }, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "100", PendingFullSync: true,
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	want := map[string]any{"job_id": jobID, "user_id": rigUser, "platform": "CODEFORCES", "kind": domain.KindCron, "fetched": int64(1)}
	platformLog := findSyncLog(t, logs, func(r recordedSyncLog) bool { _, ok := r.attrs["checkpoint"]; return ok })
	assertLogAttrs(t, platformLog, want)
	jobLog := findSyncLog(t, logs, func(r recordedSyncLog) bool { _, ok := r.attrs["platforms"]; return ok })
	assertLogAttrs(t, jobLog, want)
	assertLogDoesNotExposeUser(t, logs, "cf_handle")
}

func TestServerSyncFailureLogsCarryRetryContext(t *testing.T) {
	run := func(t *testing.T, fetchErr error) (*recordingSyncLogHandler, string, app.SyncJob) {
		t.Helper()
		logs := &recordingSyncLogHandler{}
		fetcher := &pipelineFetcher{platform: "CodeForces", err: fetchErr}
		rig := newPipelineRigWith(t, func(deps *app.ServerSyncDeps) { deps.Logger = slog.New(logs) }, fetcher)
		rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
			UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "100",
		})
		jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindManual)
		if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
			t.Fatalf("RunJob: %v", err)
		}
		return logs, jobID, rig.jobs.jobs[jobID]
	}

	t.Run("retryable", func(t *testing.T) {
		logs, jobID, job := run(t, fetch.NewFailure(fetch.FailureRateLimited, "CodeForces", nil))
		if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeFetchRateLimited {
			t.Fatalf("job=%+v, want FAILED/%s", job, app.CodeFetchRateLimited)
		}
		retryAt := (time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)).Add(domain.RetryDelay(1)).UTC().Format(time.RFC3339)
		want := map[string]any{
			"job_id": jobID, "user_id": rigUser, "platform": "CODEFORCES", "kind": domain.KindManual,
			"error_code": app.CodeFetchRateLimited, "fetched": int64(0), "permanent": false, "next_retry_at": retryAt,
		}
		platformLog := findSyncLog(t, logs, func(r recordedSyncLog) bool {
			_, ok := r.attrs["fetched"]
			return ok && r.attrs["error_code"] == app.CodeFetchRateLimited
		})
		assertLogAttrs(t, platformLog, want)
		jobLog := findSyncLog(t, logs, func(r recordedSyncLog) bool { _, ok := r.attrs["failed"]; return ok })
		assertLogAttrs(t, jobLog, want)
		assertLogAttrs(t, jobLog, map[string]any{"ok": int64(0), "failed": int64(1)})
		assertLogDoesNotExposeUser(t, logs, "cf_handle")
	})

	t.Run("permanent has no next retry", func(t *testing.T) {
		logs, jobID, job := run(t, fetch.NewFailure(fetch.FailureHandleMissing, "CodeForces", nil))
		if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeFetchHandleMissing {
			t.Fatalf("job=%+v, want FAILED/%s", job, app.CodeFetchHandleMissing)
		}
		want := map[string]any{"job_id": jobID, "user_id": rigUser, "platform": "CODEFORCES", "kind": domain.KindManual,
			"error_code": app.CodeFetchHandleMissing, "fetched": int64(0), "permanent": true}
		for _, match := range []func(recordedSyncLog) bool{
			func(r recordedSyncLog) bool {
				_, ok := r.attrs["fetched"]
				return ok && r.attrs["error_code"] == app.CodeFetchHandleMissing
			},
			func(r recordedSyncLog) bool { _, ok := r.attrs["failed"]; return ok },
		} {
			record := findSyncLog(t, logs, match)
			assertLogAttrs(t, record, want)
			if _, ok := record.attrs["next_retry_at"]; ok {
				t.Fatalf("permanent failure must not carry next_retry_at: %v", record.attrs)
			}
		}
	})
}
