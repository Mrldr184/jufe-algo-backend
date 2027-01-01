package app_test

// 抓取管线的守卫/聚合/扫描测试。接 server_sync_test.go 的 fakes。

import (
	"context"
	"strings"
	"testing"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/fetch"
)

const rigUserB = "0192f0c4-7a3b-7c4d-8e9f-0000000e0002"

// TestRunJobAbortsWhenBindingChanges: 抓取期间换绑 → 中止提交、保留断点、不写事实表。
func TestRunJobAbortsWhenBindingChanges(t *testing.T) {
	rig := newPipelineRig(t)
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("105", "1679-B", "OK", 1_700_000_105)),
		before: func() {
			account := rig.states.accounts[stateKey(rigUser, "CODEFORCES")]
			account.BindingVersion = 2
			rig.states.accounts[stateKey(rigUser, "CODEFORCES")] = account
		}}
	rig.pipeline = app.NewServerSync(app.ServerSyncDeps{
		States: rig.states, Jobs: rig.jobs, Queue: rig.queue, Enqueuer: rig.enqueuer,
		Ingest: rig.ingest, Fetchers: app.NewFetcherRegistry(fetcher),
		Tx: fakeTxRunner{}, Clock: fakeClock{now: rig.clock}, IDs: &pipelineIDs{}, Logger: testLogger(),
	})
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "100",
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := rig.jobs.jobs[jobID]
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeBindingChanged {
		t.Fatalf("job = %+v, want FAILED/%s", job, app.CodeBindingChanged)
	}
	if len(rig.ingest.calls) != 0 {
		t.Fatalf("ingest calls = %d, want 0", len(rig.ingest.calls))
	}
	if state := rig.states.states[stateKey(rigUser, "CODEFORCES")]; state.Checkpoint != "100" {
		t.Fatalf("checkpoint = %q, want 100", state.Checkpoint)
	}
}

// TestRunJobAllPlatformsIsolatesFailures: platform=NULL 合并作业不阻塞其他平台。
func TestRunJobAllPlatformsIsolatesFailures(t *testing.T) {
	good := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("105", "1679-B", "OK", 1_700_000_105))}
	bad := &pipelineFetcher{platform: "NowCoder", err: fetch.NewStatusFailure("NowCoder", 429, nil)}
	rig := newPipelineRig(t, good, bad)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{Mode: domain.SyncModeServer, Status: "IDLE"})
	rig.states.seed(rigUser, "NOWCODER", "nc_handle", app.SyncState{Mode: domain.SyncModeServer, Status: "IDLE"})
	rig.states.seed(rigUser, "LUOGU", "luogu_handle", app.SyncState{Mode: domain.SyncModePlugin, Status: "IDLE"})
	job, inserted, err := rig.jobs.Insert(context.Background(), app.SyncJob{
		ID: "0192f0c4-7a3b-7c4d-8e9f-0000000e00ff", UserID: rigUser, Platform: nil, Kind: domain.KindBind,
	})
	if err != nil || !inserted {
		t.Fatalf("insert merged job: inserted=%v err=%v", inserted, err)
	}
	if err := rig.pipeline.RunJob(context.Background(), job.ID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if len(good.requests) != 1 || len(bad.requests) != 1 {
		t.Fatalf("fetch calls = %d/%d, want 1/1", len(good.requests), len(bad.requests))
	}
	if len(rig.ingest.calls) != 1 || rig.ingest.calls[0].Platform != "CODEFORCES" {
		t.Fatalf("ingest calls = %+v, want only CF", rig.ingest.calls)
	}
	finished := rig.jobs.jobs[job.ID]
	if finished.Status != domain.JobFailed || finished.ErrorCode == nil || *finished.ErrorCode != app.CodeFetchRateLimited ||
		len(rig.states.failed) != 1 || len(rig.states.succeeded) != 1 {
		t.Fatalf("job=%+v failed=%v succeeded=%v, want FAILED/%s with 1/1", finished, rig.states.failed, rig.states.succeeded, app.CodeFetchRateLimited)
	}
}

// TestRunJobNeedAllFollowsJobKind: BIND 无 pending 标记也全量。
func TestRunJobNeedAllFollowsJobKind(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "AtCoder", batch: batchOf("AtCoder")}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "ATCODER", "at_handle", app.SyncState{
		Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "1700000100",
	})
	jobID := rig.queueJob(t, rigUser, "ATCODER", domain.KindBind)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if len(fetcher.requests) != 1 || !fetcher.requests[0].NeedAll || fetcher.requests[0].SinceSubmitID != "1700000100" {
		t.Fatalf("requests = %+v, want NeedAll=true with stored epoch", fetcher.requests)
	}
	if state := rig.states.states[stateKey(rigUser, "ATCODER")]; state.Checkpoint != "1700000100" {
		t.Fatalf("checkpoint = %q, want unchanged", state.Checkpoint)
	}
}

// TestRunJobTreatsMissingBindingAsFailure: 绑定已解绑 → ACCOUNT_UNBOUND.
func TestRunJobTreatsMissingBindingAsFailure(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces")}
	rig := newPipelineRig(t, fetcher)
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := rig.jobs.jobs[jobID]
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeAccountUnbound || len(fetcher.requests) != 0 {
		t.Fatalf("job=%+v fetch=%d, want FAILED/%s with 0 fetch", job, len(fetcher.requests), app.CodeAccountUnbound)
	}
}

// TestScanDueCreatesOneJobPerDueAccount: 周期扫描建单 + 入队，重复扫描幂等。
func TestScanDueCreatesOneJobPerDueAccount(t *testing.T) {
	rig := newPipelineRig(t)
	rig.states.due = []app.DueAccount{
		{UserID: rigUser, Platform: "CODEFORCES", Username: "cf_handle"},
		{UserID: rigUserB, Platform: "ATCODER", Username: "at_handle"},
	}
	created, err := rig.pipeline.ScanDue(context.Background())
	if err != nil || created != 2 || len(rig.enqueuer.calls) != 2 {
		t.Fatalf("scan = %d/%d err=%v, want 2/2", created, len(rig.enqueuer.calls), err)
	}
	for _, job := range rig.jobs.jobs {
		if job.Status != domain.JobQueued || job.Kind != domain.KindCron || job.RiverJobID == nil {
			t.Fatalf("job = %+v, want QUEUED CRON with river_job_id", job)
		}
	}
	if again, err := rig.pipeline.ScanDue(context.Background()); err != nil || again != 0 || len(rig.enqueuer.calls) != 2 {
		t.Fatalf("second scan = %d/%d err=%v, want 0/2", again, len(rig.enqueuer.calls), err)
	}
}

// TestRunJobSchedulesExponentialBackoff: 第 n 次连续失败后 next_retry_at = now + RetryDelay(n+1).
func TestRunJobSchedulesExponentialBackoff(t *testing.T) {
	for _, failures := range []int{0, 1, 2, 3, 4, 5, 6, 20} {
		fetcher := &pipelineFetcher{platform: "CodeForces", err: fetch.NewFailure(fetch.FailureTransport, "CodeForces", nil)}
		rig := newPipelineRig(t, fetcher)
		rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
			Mode: domain.SyncModeServer, Status: "IDLE", ConsecutiveFail: failures,
		})
		jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
		if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
			t.Fatalf("RunJob: %v", err)
		}
		want := rig.clock.Add(domain.RetryDelay(failures + 1))
		got := rig.states.retries[len(rig.states.retries)-1]
		if got == nil || !got.Equal(want) || rig.states.rebind[len(rig.states.rebind)-1] {
			t.Fatalf("failures=%d retry=%v rebind=%v, want %v / false", failures, got, rig.states.rebind[len(rig.states.rebind)-1], want)
		}
		if state := rig.states.states[stateKey(rigUser, "CODEFORCES")]; state.ConsecutiveFail != failures+1 {
			t.Fatalf("failures=%d consecutive = %d, want %d", failures, state.ConsecutiveFail, failures+1)
		}
	}
}

// TestRunJobSuccessClearsBackoffAndRebind: 成功即清零失败计数与需重绑。
func TestRunJobSuccessClearsBackoffAndRebind(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("105", "1679-B", "OK", 1_700_000_105))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		Mode: domain.SyncModeServer, Status: "IDLE", ConsecutiveFail: 7, NeedsRebind: true,
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if state := rig.states.states[stateKey(rigUser, "CODEFORCES")]; state.ConsecutiveFail != 0 || state.NeedsRebind {
		t.Fatalf("sync state = %+v, want consecutive=0 + needs_rebind=false", state)
	}
}

// TestScanDueFailsLoudlyWithoutEnqueuer: 未接线时不许静默跳过。
func TestScanDueFailsLoudlyWithoutEnqueuer(t *testing.T) {
	rig := newPipelineRig(t)
	rig.pipeline = app.NewServerSync(app.ServerSyncDeps{
		States: rig.states, Jobs: rig.jobs, Queue: rig.queue, Ingest: rig.ingest,
		Fetchers: app.NewFetcherRegistry(), Tx: fakeTxRunner{},
		Clock: fakeClock{now: rig.clock}, IDs: &pipelineIDs{}, Logger: testLogger(),
	})
	rig.states.due = []app.DueAccount{{UserID: rigUser, Platform: "CODEFORCES"}}
	if _, err := rig.pipeline.ScanDue(context.Background()); err == nil || !strings.Contains(err.Error(), "enqueuer") {
		t.Fatalf("ScanDue error = %v, want loud enqueuer error", err)
	}
}

// TestRescanQueuedReenqueuesMissingRiverJobs: 补投 QUEUED 无 river_job_id 的行。
func TestRescanQueuedReenqueuesMissingRiverJobs(t *testing.T) {
	rig := newPipelineRig(t)
	platform := "CODEFORCES"
	rig.queue.jobs = []app.SyncJob{
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000e0101", UserID: rigUser, Platform: &platform, Kind: domain.KindCron, Status: domain.JobQueued},
		{ID: "0192f0c4-7a3b-7c4d-8e9f-0000000e0102", UserID: rigUser, Platform: nil, Kind: domain.KindBind, Status: domain.JobQueued},
	}
	for id := range rig.jobs.jobs {
		delete(rig.jobs.jobs, id)
	}
	for _, job := range rig.queue.jobs {
		rig.jobs.jobs[job.ID] = job
	}
	requeued, err := rig.pipeline.RescanQueued(context.Background())
	if err != nil || requeued != 2 || len(rig.enqueuer.calls) != 2 {
		t.Fatalf("rescan = %d/%d err=%v, want 2/2", requeued, len(rig.enqueuer.calls), err)
	}
	for _, job := range rig.queue.jobs {
		if rig.jobs.jobs[job.ID].RiverJobID == nil {
			t.Fatalf("job %s has no river_job_id after rescan", job.ID)
		}
	}
}
