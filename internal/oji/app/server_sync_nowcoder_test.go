package app_test

// 牛客增量断点（t39）：`domain.CheckpointAfter` 必须认识牛客的 run 号。
//
// 以前它走 default 分支、断点恒空，于是每一轮定时同步都被 fetcher 当成「首轮」，
// 只读最新一页：两次成功同步之间新增超过一页（pageSize=100）时，最早的 N−100 条
// 永久缺失；「评测中」的行滑出第一页后 verdict 也永远改不回来。
//
// 这里用 fake fetcher 验证编排语义（真实抓取翻页由 nowcoder 包的单测覆盖）：
//   - 首轮没有断点 → 空串传下去；成功后断点推进到最新 run 号；
//   - 第二轮把该断点作为 SinceSubmitID 传下去（真增量）；
//   - 评测中的行卡住推进：断点停在它下面，下一轮仍会重抓。

import (
	"context"
	"testing"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

// TestRunJobNowCoderAdvancesCheckpoint covers 断点推进 + 下一轮真增量。
func TestRunJobNowCoderAdvancesCheckpoint(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "NowCoder", batch: batchOf("NowCoder",
		submission("105", "213457", "答案正确", 1_700_000_105),
		submission("104", "213458", "答案错误", 1_700_000_104),
	)}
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

	state := rig.states.states[stateKey(rigUser, "NOWCODER")]
	if state.Checkpoint != "105" {
		t.Fatalf("checkpoint = %q, want 105（牛客断点必须推进到最新 run 号）", state.Checkpoint)
	}
	if len(fetcher.requests) != 2 {
		t.Fatalf("fetch requests = %d, want 2", len(fetcher.requests))
	}
	if got := fetcher.requests[0].SinceSubmitID; got != "" {
		t.Fatalf("首轮 SinceSubmitID = %q, want 空串（还没有断点）", got)
	}
	if got := fetcher.requests[1].SinceSubmitID; got != "105" {
		t.Fatalf("第二轮 SinceSubmitID = %q, want 105（否则每轮都只抓第一页）", got)
	}
}

// TestRunJobNowCoderPendingCapsCheckpoint covers 评测中不越过断点：下一轮还会重抓它，
// verdict 才有机会从 UNKNOWN 改正。
func TestRunJobNowCoderPendingCapsCheckpoint(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "NowCoder", batch: batchOf("NowCoder",
		submission("105", "213457", "评测中", 1_700_000_105),
		submission("104", "213458", "答案正确", 1_700_000_104),
	)}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "NOWCODER", "123456", app.SyncState{
		UserID: rigUser, Platform: "NOWCODER", Mode: domain.SyncModeServer, Status: "IDLE",
	})
	jobID := rig.queueJob(t, rigUser, "NOWCODER", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	state := rig.states.states[stateKey(rigUser, "NOWCODER")]
	if state.Checkpoint != "104" {
		t.Fatalf("checkpoint = %q, want 104（评测中的 105 必须留在断点之上）", state.Checkpoint)
	}

	second := rig.queueJob(t, rigUser, "NOWCODER", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), second); err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	if got := fetcher.requests[len(fetcher.requests)-1].SinceSubmitID; got != "104" {
		t.Fatalf("第二轮 SinceSubmitID = %q, want 104（评测中的行必须能被重抓）", got)
	}
}
