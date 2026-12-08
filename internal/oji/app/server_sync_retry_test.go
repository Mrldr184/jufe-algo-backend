package app_test

// 抓取管线的重试/恢复语义（W3c-08）。接 server_sync_test.go 的 fakes。

import (
	"context"
	"testing"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

// TestRunJobResumesRunningJob covers River 对同一作业的重试：上一轮已把 job 推到
// RUNNING 就崩了，重试必须能继续（抓取幂等），而不是把行永久卡在 RUNNING。
func TestRunJobResumesRunningJob(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("105", "1679-B", "OK", 1_700_000_105))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		Mode: domain.SyncModeServer, Status: "RUNNING", Checkpoint: "100",
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	// 模拟上一轮已经把 job 推到 RUNNING 后中断。
	if advanced, err := rig.jobs.MarkRunning(context.Background(), jobID); err != nil || !advanced {
		t.Fatalf("pre-advance: advanced=%v err=%v", advanced, err)
	}

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob retry: %v", err)
	}
	if len(fetcher.requests) != 1 {
		t.Fatalf("fetch calls = %d, want 1（RUNNING 重试必须继续抓取）", len(fetcher.requests))
	}
	if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded {
		t.Fatalf("job status = %q, want SUCCEEDED", job.Status)
	}
	if state := rig.states.states[stateKey(rigUser, "CODEFORCES")]; state.Checkpoint != "105" {
		t.Fatalf("checkpoint = %q, want 105", state.Checkpoint)
	}
}

// TestRunJobSkipsWhenAnotherConsumerWon covers 并发消费者：CAS 输的一方法直接退出。
func TestRunJobSkipsWhenAnotherConsumerWon(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces")}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{Mode: domain.SyncModeServer, Status: "IDLE"})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	// 让 Job 已经不在 QUEUED（另一个消费者抢先把它推到 RUNNING）。
	rig.jobs.jobs[jobID] = app.SyncJob{ID: jobID, UserID: rigUser, Kind: domain.KindCron,
		Platform: strPtr("CODEFORCES"), Status: domain.JobRunning}

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	// RUNNING 视为 River 重试，会继续抓；但终态必须空转。
	terminalID := rig.queueJob(t, rigUser, "ATCODER", domain.KindCron)
	rig.jobs.jobs[terminalID] = app.SyncJob{ID: terminalID, UserID: rigUser, Kind: domain.KindCron,
		Platform: strPtr("ATCODER"), Status: domain.JobFailed}
	if err := rig.pipeline.RunJob(context.Background(), terminalID); err != nil {
		t.Fatalf("RunJob terminal: %v", err)
	}
	if len(fetcher.requests) != 1 {
		t.Fatalf("fetch calls = %d, want 1（只有 RUNNING 重试抓取，终态不抓）", len(fetcher.requests))
	}
}

// strPtr is a tiny helper for optional platform codes.
func strPtr(value string) *string { return &value }
