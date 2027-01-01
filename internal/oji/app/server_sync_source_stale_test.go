package app_test

// 上游停更闸门的编排测试（《数据从哪里来》）：stale 时该平台本轮不抓取、不写成功时间，
// 作业以 SOURCE_STALE 失败；unknown/探测出错不阻塞同步；多平台作业里互不连累。

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

type fakeSourceGate struct {
	reading domain.SourceHealth
	err     error
	calls   int
}

func (g *fakeSourceGate) Check(context.Context, string) (domain.SourceHealth, error) {
	g.calls++
	return g.reading, g.err
}

func (g *fakeSourceGate) Refresh(context.Context) (app.SourceRefreshReport, error) {
	return app.SourceRefreshReport{}, nil
}

func gatedRig(t *testing.T, gate app.SourceHealthGate) (*pipelineRig, *pipelineFetcher) {
	t.Helper()
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("205", "1679-C", "OK", 1_700_000_205))}
	atcoderFetcher := &pipelineFetcher{platform: "AtCoder",
		batch: batchOf("AtCoder", submission("900", "abc372_c", "AC", 1_700_000_900))}
	rig := newPipelineRigWith(t, func(deps *app.ServerSyncDeps) { deps.Sources = gate }, fetcher, atcoderFetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "100",
	})
	return rig, fetcher
}

func TestRunJobStaleSourceFailsWithoutFetching(t *testing.T) {
	gate := &fakeSourceGate{reading: domain.SourceHealth{Platform: "CODEFORCES", Status: domain.SourceStatusStale}}
	rig, fetcher := gatedRig(t, gate)
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := rig.jobs.jobs[jobID]
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeSourceStale ||
		job.ErrorMessage == nil || !strings.Contains(*job.ErrorMessage, "停更") {
		t.Fatalf("job = %+v, want FAILED/%s with stale message", job, app.CodeSourceStale)
	}
	if len(fetcher.requests) != 0 || len(rig.ingest.calls) != 0 ||
		len(rig.states.failed) != 1 || len(rig.states.succeeded) != 0 || gate.calls != 1 {
		t.Fatalf("fetch=%d ingest=%d failed=%d succeeded=%d gate=%d, want 0/0/1/0/1",
			len(fetcher.requests), len(rig.ingest.calls), len(rig.states.failed), len(rig.states.succeeded), gate.calls)
	}
	if state := rig.states.states[stateKey(rigUser, "CODEFORCES")]; state.Checkpoint != "100" || state.LastError == nil {
		t.Fatalf("sync state = %+v, want old checkpoint kept + last_error set", state)
	}
}

func TestRunJobHealthySourceSyncsNormally(t *testing.T) {
	gate := &fakeSourceGate{reading: domain.SourceHealth{Platform: "CODEFORCES", Status: domain.SourceStatusOK}}
	rig, fetcher := gatedRig(t, gate)
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded || len(fetcher.requests) != 1 || len(rig.ingest.calls) != 1 {
		t.Fatalf("job=%+v fetch=%d ingest=%d, want SUCCEEDED + 1/1", job, len(fetcher.requests), len(rig.ingest.calls))
	}
}

func TestRunJobUnknownOrFailedCheckStillSyncs(t *testing.T) {
	cases := []struct {
		name string
		gate *fakeSourceGate
	}{
		{name: "unknown status", gate: &fakeSourceGate{reading: domain.SourceHealth{Platform: "CODEFORCES", Status: domain.SourceStatusUnknown}}},
		{name: "check failed", gate: &fakeSourceGate{err: errors.New("oji: read source health: db down")}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			rig, fetcher := gatedRig(t, testCase.gate)
			jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
			if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
				t.Fatalf("RunJob: %v", err)
			}
			if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded || len(fetcher.requests) != 1 {
				t.Fatalf("job=%+v fetch=%d, want SUCCEEDED + 1 request", job, len(fetcher.requests))
			}
		})
	}
}

// TestRunJobStalePlatformDoesNotHideOthers: 一个平台停更只失败它自己，另一平台照常抓取并 ingest。
func TestRunJobStalePlatformDoesNotHideOthers(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("305", "1700-A", "OK", 1_700_000_305))}
	nowcoderFetcher := &pipelineFetcher{platform: "NowCoder",
		batch: batchOf("NowCoder", submission("901", "abc372_d", "AC", 1_700_000_901))}
	gate := &staleNowCoderGate{}
	rig := newPipelineRigWith(t, func(deps *app.ServerSyncDeps) { deps.Sources = gate }, fetcher, nowcoderFetcher)
	for _, platform := range []string{"CODEFORCES", "NOWCODER"} {
		rig.states.seed(rigUser, platform, strings.ToLower(platform)+"_handle", app.SyncState{
			UserID: rigUser, Platform: platform, Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "100",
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
		t.Fatalf("merged job = %+v, want FAILED/%s", finished, app.CodeSourceStale)
	}
	if len(fetcher.requests) != 1 || len(rig.ingest.calls) != 1 ||
		len(rig.states.failed) != 1 || len(rig.states.succeeded) != 1 {
		t.Fatalf("fetch=%d ingest=%d failed=%v succeeded=%v, want 1/1/1/1",
			len(fetcher.requests), len(rig.ingest.calls), rig.states.failed, rig.states.succeeded)
	}
}

type staleNowCoderGate struct{ calls int }

func (g *staleNowCoderGate) Check(_ context.Context, platform string) (domain.SourceHealth, error) {
	g.calls++
	status := domain.SourceStatusOK
	if platform == "NOWCODER" {
		status = domain.SourceStatusStale
	}
	return domain.SourceHealth{Platform: platform, Status: status}, nil
}

func (g *staleNowCoderGate) Refresh(context.Context) (app.SourceRefreshReport, error) {
	return app.SourceRefreshReport{}, nil
}

func derefString(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
}
