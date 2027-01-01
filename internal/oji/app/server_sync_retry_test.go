package app_test

// 抓取管线的重试/恢复语义。接 server_sync_test.go 的 fakes。

import (
	"context"
	"testing"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

// TestRunJobResumesRunningJob: 上一轮已把 job 推到 RUNNING 后崩了，重试必须能继续。
func TestRunJobResumesRunningJob(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("105", "1679-B", "OK", 1_700_000_105))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		Mode: domain.SyncModeServer, Status: "RUNNING", Checkpoint: "100",
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if advanced, err := rig.jobs.MarkRunning(context.Background(), jobID); err != nil || !advanced {
		t.Fatalf("pre-advance: advanced=%v err=%v", advanced, err)
	}
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob retry: %v", err)
	}
	if len(fetcher.requests) != 1 || rig.jobs.jobs[jobID].Status != domain.JobSucceeded ||
		rig.states.states[stateKey(rigUser, "CODEFORCES")].Checkpoint != "105" {
		t.Fatalf("retry fetch=%d job=%+v state=%+v, want 1 fetch + SUCCEEDED + checkpoint 105",
			len(fetcher.requests), rig.jobs.jobs[jobID], rig.states.states[stateKey(rigUser, "CODEFORCES")])
	}
}

// TestRunJobSkipsWhenAnotherConsumerWon: RUNNING 续跑，终态空转。
func TestRunJobSkipsWhenAnotherConsumerWon(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces")}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{Mode: domain.SyncModeServer, Status: "IDLE"})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	rig.jobs.jobs[jobID] = app.SyncJob{ID: jobID, UserID: rigUser, Kind: domain.KindCron,
		Platform: strPtr("CODEFORCES"), Status: domain.JobRunning}
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	terminalID := rig.queueJob(t, rigUser, "ATCODER", domain.KindCron)
	rig.jobs.jobs[terminalID] = app.SyncJob{ID: terminalID, UserID: rigUser, Kind: domain.KindCron,
		Platform: strPtr("ATCODER"), Status: domain.JobFailed}
	if err := rig.pipeline.RunJob(context.Background(), terminalID); err != nil {
		t.Fatalf("RunJob terminal: %v", err)
	}
	if len(fetcher.requests) != 1 {
		t.Fatalf("fetch calls = %d, want 1", len(fetcher.requests))
	}
}

func strPtr(value string) *string { return &value }
