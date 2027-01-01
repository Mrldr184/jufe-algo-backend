package app_test

// 牛客增量断点：`domain.CheckpointAfter` 必须认识牛客 run 号（否则每轮都只抓第一页）。

import (
	"context"
	"testing"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

func TestRunJobNowCoderAdvancesCheckpoint(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "NowCoder", batch: batchOf("NowCoder",
		submission("105", "213457", "答案正确", 1_700_000_105),
		submission("104", "213458", "答案错误", 1_700_000_104))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "NOWCODER", "123456", app.SyncState{
		UserID: rigUser, Platform: "NOWCODER", Mode: domain.SyncModeServer, Status: "IDLE",
	})
	for round := 1; round <= 2; round++ {
		jobID := rig.queueJob(t, rigUser, "NOWCODER", domain.KindCron)
		if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
			t.Fatalf("round %d RunJob: %v", round, err)
		}
		if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded {
			t.Fatalf("round %d job status = %q, want SUCCEEDED", round, job.Status)
		}
	}
	if state := rig.states.states[stateKey(rigUser, "NOWCODER")]; state.Checkpoint != "105" {
		t.Fatalf("checkpoint = %q, want 105", state.Checkpoint)
	}
	if len(fetcher.requests) != 2 || fetcher.requests[0].SinceSubmitID != "" || fetcher.requests[1].SinceSubmitID != "105" {
		t.Fatalf("requests = %+v, want first empty then 105", fetcher.requests)
	}
}

func TestRunJobNowCoderPendingCapsCheckpoint(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "NowCoder", batch: batchOf("NowCoder",
		submission("105", "213457", "评测中", 1_700_000_105),
		submission("104", "213458", "答案正确", 1_700_000_104))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "NOWCODER", "123456", app.SyncState{
		UserID: rigUser, Platform: "NOWCODER", Mode: domain.SyncModeServer, Status: "IDLE",
	})
	jobID := rig.queueJob(t, rigUser, "NOWCODER", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if state := rig.states.states[stateKey(rigUser, "NOWCODER")]; state.Checkpoint != "104" {
		t.Fatalf("checkpoint = %q, want 104", state.Checkpoint)
	}
	second := rig.queueJob(t, rigUser, "NOWCODER", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), second); err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	if got := fetcher.requests[len(fetcher.requests)-1].SinceSubmitID; got != "104" {
		t.Fatalf("second SinceSubmitID = %q, want 104", got)
	}
}
