package app_test

// 上游停更闸门的编排测试（《数据从哪里来》）。
//
// 锁的行为：判定 stale 时该平台本轮**不抓取、不写成功时间**，作业以 SOURCE_STALE 失败；
// unknown（探不懂/没接线）与探测出错都不阻塞同步；多平台作业里一个平台停更不能连累另一个。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

// fakeSourceGate is a scripted freshness reading.
type fakeSourceGate struct {
	reading domain.SourceHealth
	err     error
	calls   int
}

func (g *fakeSourceGate) Check(context.Context, string) (domain.SourceHealth, error) {
	g.calls++
	return g.reading, g.err
}

// Refresh is the periodic sweep; these tests drive the gate through Check only.
func (g *fakeSourceGate) Refresh(context.Context) (app.SourceRefreshReport, error) {
	return app.SourceRefreshReport{}, nil
}

// gatedRig builds the pipeline with one freshness gate and one CodeForces fetcher.
func gatedRig(t *testing.T, gate app.SourceHealthGate) (*pipelineRig, *pipelineFetcher) {
	t.Helper()
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("205", "1679-C", "OK", 1_700_000_205))}
	atcoderFetcher := &pipelineFetcher{platform: "AtCoder",
		batch: batchOf("AtCoder", submission("900", "abc372_c", "AC", 1_700_000_900))}
	rig := newPipelineRigWith(t, func(deps *app.ServerSyncDeps) { deps.Sources = gate },
		fetcher, atcoderFetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE",
		Checkpoint: "100",
	})
	return rig, fetcher
}

// TestRunJobStaleSourceFailsWithoutFetching covers the silent-failure fix: 停更时不再
// 抓 0 条然后写 last_success_at，而是把本轮记成失败。
func TestRunJobStaleSourceFailsWithoutFetching(t *testing.T) {
	gate := &fakeSourceGate{reading: domain.SourceHealth{Platform: "CODEFORCES", Status: domain.SourceStatusStale}}
	rig, fetcher := gatedRig(t, gate)
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := rig.jobs.jobs[jobID]
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeSourceStale {
		t.Fatalf("job = %+v, want FAILED/%s", job, app.CodeSourceStale)
	}
	if job.ErrorMessage == nil || !strings.Contains(*job.ErrorMessage, "停更") {
		t.Fatalf("error_message = %v, want a readable stale message", job.ErrorMessage)
	}
	if len(fetcher.requests) != 0 {
		t.Fatalf("fetch requests = %d, want 0（停更时不必再打上游用户接口）", len(fetcher.requests))
	}
	if len(rig.ingest.calls) != 0 {
		t.Fatalf("ingest calls = %d, want 0（没有抓取就不许动事实表）", len(rig.ingest.calls))
	}
	if len(rig.states.failed) != 1 || len(rig.states.succeeded) != 0 {
		t.Fatalf("state writes = failed %d / succeeded %d, want 1/0（不得静默记为成功）",
			len(rig.states.failed), len(rig.states.succeeded))
	}
	state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
	if state.Checkpoint != "100" || state.LastError == nil {
		t.Fatalf("sync state = %+v, want the old checkpoint kept and last_error set", state)
	}
	if gate.calls != 1 {
		t.Fatalf("gate calls = %d, want 1", gate.calls)
	}
}

// TestRunJobHealthySourceSyncsNormally covers 正常时行为不变.
func TestRunJobHealthySourceSyncsNormally(t *testing.T) {
	gate := &fakeSourceGate{reading: domain.SourceHealth{Platform: "CODEFORCES", Status: domain.SourceStatusOK}}
	rig, fetcher := gatedRig(t, gate)
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded {
		t.Fatalf("job status = %q, want SUCCEEDED", job.Status)
	}
	if len(fetcher.requests) != 1 || len(rig.ingest.calls) != 1 {
		t.Fatalf("fetch=%d ingest=%d, want 1/1", len(fetcher.requests), len(rig.ingest.calls))
	}
}

// TestRunJobUnknownOrFailedCheckStillSyncs covers unknown 不等于 stale：探不懂照样同步。
func TestRunJobUnknownOrFailedCheckStillSyncs(t *testing.T) {
	cases := []struct {
		name string
		gate *fakeSourceGate
	}{
		{name: "unknown status", gate: &fakeSourceGate{
			reading: domain.SourceHealth{Platform: "CODEFORCES", Status: domain.SourceStatusUnknown}}},
		{name: "check failed", gate: &fakeSourceGate{err: errors.New("oji: read source health: db down")}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rig, fetcher := gatedRig(t, testCase.gate)
			jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
			if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
				t.Fatalf("RunJob: %v", err)
			}
			if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded {
				t.Fatalf("job status = %q, want SUCCEEDED（未知/探测失败不阻塞同步）", job.Status)
			}
			if len(fetcher.requests) != 1 {
				t.Fatalf("fetch requests = %d, want 1", len(fetcher.requests))
			}
		})
	}
}

// TestRunJobStalePlatformDoesNotHideOthers covers platform=NULL 作业：一个平台停更只失败
// 它自己，另一个平台照常抓取并 ingest。
func TestRunJobStalePlatformDoesNotHideOthers(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("305", "1700-A", "OK", 1_700_000_305))}
	nowcoderFetcher := &pipelineFetcher{platform: "NowCoder",
		batch: batchOf("NowCoder", submission("901", "abc372_d", "AC", 1_700_000_901))}
	gate := &staleNowCoderGate{}
	rig := newPipelineRigWith(t, func(deps *app.ServerSyncDeps) { deps.Sources = gate },
		fetcher, nowcoderFetcher)
	// 同一个用户的两个平台绑定：合并作业要跑完两者。
	for _, platform := range []string{"CODEFORCES", "NOWCODER"} {
		rig.states.seed(rigUser, platform, strings.ToLower(platform)+"_handle", app.SyncState{
			UserID: rigUser, Platform: platform, Mode: domain.SyncModeServer, Status: "IDLE",
			Checkpoint: "100",
		})
	}
	job, inserted, err := rig.jobs.Insert(context.Background(), app.SyncJob{
		ID: uuid.NewString(), UserID: rigUser, Platform: nil, Kind: domain.KindCron,
	})
	if err != nil || !inserted {
		t.Fatalf("queue merged job: inserted=%v err=%v", inserted, err)
	}
	if err := rig.pipeline.RunJob(context.Background(), job.ID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	finished := rig.jobs.jobs[job.ID]
	if finished.Status != domain.JobFailed || finished.ErrorCode == nil || *finished.ErrorCode != app.CodeSourceStale {
		t.Fatalf("merged job status = %q code = %v message = %v, want FAILED/%s",
			finished.Status, derefString(finished.ErrorCode), derefString(finished.ErrorMessage), app.CodeSourceStale)
	}
	if len(fetcher.requests) != 1 || len(rig.ingest.calls) != 1 {
		t.Fatalf("fetch=%d ingest=%d, want 1/1（CF 不受牛客停更影响）",
			len(fetcher.requests), len(rig.ingest.calls))
	}
	if len(rig.states.failed) != 1 {
		t.Fatalf("failed states = %v, want only NOWCODER", rig.states.failed)
	}
	if len(rig.states.succeeded) != 1 {
		t.Fatalf("succeeded states = %v, want only CODEFORCES", rig.states.succeeded)
	}
}

// staleNowCoderGate reports stale for NOWCODER and ok for everything else.
type staleNowCoderGate struct{ calls int }

func (g *staleNowCoderGate) Check(_ context.Context, platform string) (domain.SourceHealth, error) {
	g.calls++
	status := domain.SourceStatusOK
	if platform == "NOWCODER" {
		status = domain.SourceStatusStale
	}
	return domain.SourceHealth{Platform: platform, Status: status}, nil
}

// Refresh is the periodic sweep; not exercised here.
func (g *staleNowCoderGate) Refresh(context.Context) (app.SourceRefreshReport, error) {
	return app.SourceRefreshReport{}, nil
}

// derefString flattens an optional string for test diagnostics.
func derefString(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
}
