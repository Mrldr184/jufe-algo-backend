package app_test

// 服务端抓取管线的编排测试（W3c-08/09）。
//
// 这里用 fake 端口验证**编排语义**：以 job 行为准、失败分类、binding_version 守卫、
// 全平台作业的隔离、扫描/补投的幂等。真实 SQL/事务/唯一键语义由
// w3c_pipeline_integration_test.go（真 PG，L3）覆盖。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/oji/internal/fetch/nowcoder"
)

// ---- fakes -------------------------------------------------------------

// pipelineIDs mints distinct ids per call (job/scan tests create several rows).
type pipelineIDs struct{ n int }

func (g *pipelineIDs) New() (uuid.UUID, error) {
	g.n++
	return uuid.Parse(fmt.Sprintf("0192f0c4-7a3b-7c4d-8e9f-%012x", g.n))
}

type pipelineStates struct {
	accounts  map[string]app.Account
	states    map[string]app.SyncState
	due       []app.DueAccount
	succeeded []string
	failed    []string
	// retries/rebind record the scheduling directives of each MarkFailed call.
	retries []*time.Time
	rebind  []bool
}

func stateKey(userID, platform string) string { return userID + "/" + platform }

func newPipelineStates() *pipelineStates {
	return &pipelineStates{accounts: map[string]app.Account{}, states: map[string]app.SyncState{}}
}

func (s *pipelineStates) seed(userID, platform, username string, state app.SyncState) {
	s.accounts[stateKey(userID, platform)] = app.Account{ID: uuid.NewString(), UserID: userID,
		Platform: platform, Username: username, BindingVersion: 1, BoundAt: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)}
	s.states[stateKey(userID, platform)] = state
}

func (s *pipelineStates) GetAccount(_ context.Context, userID, platform string) (app.Account, error) {
	account, ok := s.accounts[stateKey(userID, platform)]
	if !ok {
		return app.Account{}, app.ErrAccountNotFound
	}
	return account, nil
}

func (s *pipelineStates) GetAccountForUpdate(ctx context.Context, userID, platform string) (app.Account, error) {
	return s.GetAccount(ctx, userID, platform)
}

func (s *pipelineStates) GetState(_ context.Context, userID, platform string) (app.SyncState, error) {
	state, ok := s.states[stateKey(userID, platform)]
	if !ok {
		return app.SyncState{}, app.ErrAccountNotFound
	}
	return state, nil
}

func (s *pipelineStates) ListAccounts(_ context.Context, userID string) ([]app.Account, error) {
	out := make([]app.Account, 0, len(s.accounts))
	for _, account := range s.accounts {
		if account.UserID == userID && s.states[stateKey(account.UserID, account.Platform)].Mode == domain.SyncModeServer {
			out = append(out, account)
		}
	}
	return out, nil
}

func (s *pipelineStates) MarkRunning(_ context.Context, userID, platform string, _ time.Time) error {
	return s.update(userID, platform, func(state app.SyncState) app.SyncState {
		state.Status = "RUNNING"
		return state
	})
}

func (s *pipelineStates) MarkSucceeded(_ context.Context, userID, platform, checkpoint string, fetched int, _ time.Time) error {
	s.succeeded = append(s.succeeded, stateKey(userID, platform))
	return s.update(userID, platform, func(state app.SyncState) app.SyncState {
		state.Status = "IDLE"
		state.Checkpoint = checkpoint
		state.PendingFullSync = false
		state.LastFetchedCount = fetched
		state.ConsecutiveFail = 0
		state.NeedsRebind = false
		return state
	})
}

func (s *pipelineStates) MarkFailed(_ context.Context, userID, platform, lastError string,
	nextRetryAt *time.Time, needsRebind bool, _ time.Time) error {
	s.failed = append(s.failed, stateKey(userID, platform))
	s.retries = append(s.retries, nextRetryAt)
	s.rebind = append(s.rebind, needsRebind)
	return s.update(userID, platform, func(state app.SyncState) app.SyncState {
		state.Status = "IDLE"
		state.LastError = &lastError
		state.ConsecutiveFail++
		state.NeedsRebind = state.NeedsRebind || needsRebind
		return state
	})
}

func (s *pipelineStates) ListDue(context.Context, time.Time, time.Time, int) ([]app.DueAccount, error) {
	return s.due, nil
}

func (s *pipelineStates) update(userID, platform string, mutate func(app.SyncState) app.SyncState) error {
	key := stateKey(userID, platform)
	state, ok := s.states[key]
	if !ok {
		return app.ErrSyncStateMissing
	}
	s.states[key] = mutate(state)
	return nil
}

// pipelineJobs is a stateful SyncJobStore.
type pipelineJobs struct {
	jobs   map[string]app.SyncJob
	active map[string]string
}

func newPipelineJobs() *pipelineJobs {
	return &pipelineJobs{jobs: map[string]app.SyncJob{}, active: map[string]string{}}
}

func activeKey(userID string, platform *string, kind string) string {
	code := ""
	if platform != nil {
		code = *platform
	}
	return userID + "/" + code + "/" + kind
}

func (j *pipelineJobs) Insert(_ context.Context, job app.SyncJob) (app.SyncJob, bool, error) {
	key := activeKey(job.UserID, job.Platform, job.Kind)
	if _, ok := j.active[key]; ok {
		return app.SyncJob{}, false, nil
	}
	job.Status = domain.JobQueued
	j.jobs[job.ID] = job
	j.active[key] = job.ID
	return job, true, nil
}

func (j *pipelineJobs) GetByID(_ context.Context, id string) (app.SyncJob, error) {
	job, ok := j.jobs[id]
	if !ok {
		return app.SyncJob{}, app.ErrSyncJobNotFound
	}
	return job, nil
}

func (j *pipelineJobs) GetActive(context.Context, string, string, *string) (app.SyncJob, error) {
	return app.SyncJob{}, app.ErrSyncJobNotFound
}

func (j *pipelineJobs) List(context.Context, app.SyncJobFilter) ([]app.SyncJob, error) {
	return nil, nil
}

func (j *pipelineJobs) MarkRunning(_ context.Context, id string) (bool, error) {
	return j.transition(id, domain.JobQueued, func(job app.SyncJob) app.SyncJob {
		job.Status = domain.JobRunning
		return job
	})
}

func (j *pipelineJobs) MarkSucceeded(_ context.Context, id string) (bool, error) {
	advanced, err := j.transition(id, domain.JobRunning, func(job app.SyncJob) app.SyncJob {
		job.Status = domain.JobSucceeded
		return job
	})
	if advanced {
		delete(j.active, activeKey(j.jobs[id].UserID, j.jobs[id].Platform, j.jobs[id].Kind))
	}
	return advanced, err
}

func (j *pipelineJobs) MarkFailed(_ context.Context, id, code, message string) (bool, error) {
	advanced, err := j.transition(id, domain.JobRunning, func(job app.SyncJob) app.SyncJob {
		job.Status = domain.JobFailed
		job.ErrorCode, job.ErrorMessage = &code, &message
		return job
	})
	if advanced {
		delete(j.active, activeKey(j.jobs[id].UserID, j.jobs[id].Platform, j.jobs[id].Kind))
	}
	return advanced, err
}

func (j *pipelineJobs) SetRiverJobID(_ context.Context, id string, riverJobID int64) error {
	job := j.jobs[id]
	job.RiverJobID = &riverJobID
	j.jobs[id] = job
	return nil
}

func (j *pipelineJobs) ExpireStale(context.Context, time.Duration) ([]app.SyncJob, error) {
	return nil, nil
}

func (j *pipelineJobs) transition(id, from string, mutate func(app.SyncJob) app.SyncJob) (bool, error) {
	job, ok := j.jobs[id]
	if !ok || job.Status != from {
		return false, nil
	}
	j.jobs[id] = mutate(job)
	return true, nil
}

// pipelineQueue feeds the rescan compensation.
type pipelineQueue struct{ jobs []app.SyncJob }

func (q *pipelineQueue) ClaimQueuedWithoutRiver(context.Context, int) ([]app.SyncJob, error) {
	return q.jobs, nil
}

// pipelineIngest records the ingest calls.
type pipelineIngest struct {
	calls []ojdataapp.IngestInput
	err   error
}

func (i *pipelineIngest) Ingest(_ context.Context, input ojdataapp.IngestInput) (ojdataapp.IngestResult, error) {
	if i.err != nil {
		return ojdataapp.IngestResult{}, i.err
	}
	i.calls = append(i.calls, input)
	return ojdataapp.IngestResult{Submissions: len(input.Submissions)}, nil
}

// pipelineFetcher is one scripted platform fetcher.
type pipelineFetcher struct {
	platform string
	batch    fetch.Batch
	err      error
	before   func()
	requests []fetch.Request
}

func (f *pipelineFetcher) Platform() string { return f.platform }

func (f *pipelineFetcher) Fetch(_ context.Context, req fetch.Request) (fetch.Batch, error) {
	f.requests = append(f.requests, req)
	if f.before != nil {
		f.before()
	}
	return f.batch, f.err
}

// pipelineRig bundles one pipeline and its fakes.
type pipelineRig struct {
	pipeline *app.ServerSync
	states   *pipelineStates
	jobs     *pipelineJobs
	queue    *pipelineQueue
	ingest   *pipelineIngest
	enqueuer *fakeEnqueuer
	clock    time.Time
}

// newPipelineRig builds the pipeline under test.
func newPipelineRig(t *testing.T, fetchers ...app.PlatformFetcher) *pipelineRig {
	t.Helper()
	return newPipelineRigWith(t, nil, fetchers...)
}

// newPipelineRigWith is newPipelineRig plus one deps mutator (used by the source-gate
// tests to inject app.SourceHealthGate without duplicating the whole wiring).
func newPipelineRigWith(t *testing.T, mutate func(*app.ServerSyncDeps),
	fetchers ...app.PlatformFetcher) *pipelineRig {
	t.Helper()
	rig := &pipelineRig{
		states: newPipelineStates(), jobs: newPipelineJobs(), queue: &pipelineQueue{},
		ingest: &pipelineIngest{}, enqueuer: &fakeEnqueuer{},
		clock: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
	}
	deps := app.ServerSyncDeps{
		States: rig.states, Jobs: rig.jobs, Queue: rig.queue, Enqueuer: rig.enqueuer,
		Ingest: rig.ingest, Fetchers: app.NewFetcherRegistry(fetchers...),
		Tx: fakeTxRunner{}, Clock: fakeClock{now: rig.clock}, IDs: &pipelineIDs{}, Logger: testLogger(),
	}
	if mutate != nil {
		mutate(&deps)
	}
	rig.pipeline = app.NewServerSync(deps)
	return rig
}

// queueJob inserts one QUEUED job for (user, platform) directly.
func (r *pipelineRig) queueJob(t *testing.T, userID, platform, kind string) string {
	t.Helper()
	code := platform
	job, inserted, err := r.jobs.Insert(context.Background(), app.SyncJob{
		ID: uuid.NewString(), UserID: userID, Platform: &code, Kind: kind,
	})
	if err != nil || !inserted {
		t.Fatalf("queue job: inserted=%v err=%v", inserted, err)
	}
	return job.ID
}

// batchOf builds one CF-shaped fetched batch.
func batchOf(platform string, submissions ...fetch.Submission) fetch.Batch {
	return fetch.Batch{Platform: platform, Submissions: submissions, FullHistory: true}
}

func submission(id, key, verdict string, epoch int64) fetch.Submission {
	return fetch.Submission{ExternalSubmitID: id, ProblemKey: key, ProblemName: key,
		Verdict: verdict, Language: "cpp", SubmittedAt: time.Unix(epoch, 0).UTC()}
}

// ---- tests -------------------------------------------------------------

const rigUser = "0192f0c4-7a3b-7c4d-8e9f-0000000e0001"

// TestRunJobIngestsAndAdvancesCheckpoint covers the success path (08 §2.7-2).
func TestRunJobIngestsAndAdvancesCheckpoint(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces",
		batch: batchOf("CodeForces", submission("105", "1679-B", "OK", 1_700_000_105))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE",
		Checkpoint: "100", PendingFullSync: true,
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded {
		t.Fatalf("job status = %q, want SUCCEEDED", job.Status)
	}
	state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
	if state.Checkpoint != "105" || state.PendingFullSync || state.LastFetchedCount != 1 || state.ConsecutiveFail != 0 {
		t.Fatalf("sync state = %+v, want checkpoint=105/pending=false/fetched=1", state)
	}
	if len(rig.ingest.calls) != 1 {
		t.Fatalf("ingest calls = %d, want 1", len(rig.ingest.calls))
	}
	input := rig.ingest.calls[0]
	if input.UserID != rigUser || input.Platform != "CODEFORCES" || len(input.Submissions) != 1 || !input.FullHistory {
		t.Fatalf("ingest input = %+v, want one full-history CF submission", input)
	}
	if len(fetcher.requests) != 1 || !fetcher.requests[0].NeedAll || fetcher.requests[0].SinceSubmitID != "100" {
		t.Fatalf("fetch request = %+v, want NeedAll=true since=100（pending_full_sync 优先）", fetcher.requests)
	}
}

// TestRunJobPersistsJudgingRowsWithoutAdvancingCheckpoint covers 评测中的行（08 §2.7-2）：
// 它们照常入库（用户立刻看得到），但 checkpoint 只能停在已判定的最后一条——
// 越过它就等于永久丢掉这条提交（下一轮增量从它之后开始，UNKNOWN 永远改不回来）。
func TestRunJobPersistsJudgingRowsWithoutAdvancingCheckpoint(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces",
		submission("105", "1679-C", "TESTING", 1_700_000_105),
		submission("104", "1679-B", "OK", 1_700_000_104))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE",
		Checkpoint: "100",
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded {
		t.Fatalf("job status = %q, want SUCCEEDED（评测中不是失败）", job.Status)
	}
	state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
	if state.Checkpoint != "104" || state.LastFetchedCount != 2 || state.Status != "IDLE" {
		t.Fatalf("sync state = %+v, want checkpoint=104（不许越过 105）/fetched=2（两条都入库）/IDLE", state)
	}
	if len(rig.ingest.calls) != 1 {
		t.Fatalf("ingest calls = %d, want 1", len(rig.ingest.calls))
	}
	rows := rig.ingest.calls[0].Submissions
	if len(rows) != 2 {
		t.Fatalf("ingest rows = %+v, want both fetched rows persisted（评测中也要立即可见）", rows)
	}
	if rows[0].ExternalSubmitID != "105" || rows[0].Verdict != "TESTING" ||
		rows[1].ExternalSubmitID != "104" || rows[1].Verdict != "OK" {
		t.Fatalf("ingest rows = %+v, want 105/TESTING + 104/OK", rows)
	}
}

// TestRunJobKeepsCheckpointWhenWholeBatchIsJudging covers 整批评测中：一条终态都没有，
// 断点保持原值（既不前进也不回退），但行仍然入库。
func TestRunJobKeepsCheckpointWhenWholeBatchIsJudging(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces",
		submission("105", "1679-C", "TESTING", 1_700_000_105))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE",
		Checkpoint: "104",
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
	if state.Checkpoint != "104" || state.LastFetchedCount != 1 {
		t.Fatalf("sync state = %+v, want checkpoint=104 kept/fetched=1", state)
	}
	if len(rig.ingest.calls) != 1 || len(rig.ingest.calls[0].Submissions) != 1 ||
		rig.ingest.calls[0].Submissions[0].Verdict != "TESTING" {
		t.Fatalf("ingest = %+v, want the judging row persisted", rig.ingest.calls)
	}
}

// TestRunJobCorrectsJudgedRowOnNextRound covers 判完下轮改正 + 重放幂等：
// 平台判完后下一轮从停住的断点重抓，这一行以真实 verdict 再入库（条件 upsert 改正旧行）；
// 同一批重放不再推进断点。
func TestRunJobCorrectsJudgedRowOnNextRound(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces",
		submission("105", "1679-C", "TESTING", 1_700_000_105),
		submission("104", "1679-B", "OK", 1_700_000_104))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE",
		Checkpoint: "100",
	})
	first := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), first); err != nil {
		t.Fatalf("first RunJob: %v", err)
	}

	// 平台判完：真实 fetcher 会从断点之后重抓，所以这里只返回 > checkpoint 的行。
	fetcher.batch = batchOf("CodeForces", submission("105", "1679-C", "OK", 1_700_000_105))
	second := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindManual)
	if err := rig.pipeline.RunJob(context.Background(), second); err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	if len(fetcher.requests) != 2 || fetcher.requests[1].NeedAll ||
		fetcher.requests[1].SinceSubmitID != "104" {
		t.Fatalf("second fetch request = %+v, want NeedAll=false since=104（从停住的断点之后重抓）",
			fetcher.requests)
	}
	state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
	if state.Checkpoint != "105" || state.LastFetchedCount != 1 {
		t.Fatalf("sync state = %+v, want checkpoint=105/fetched=1", state)
	}
	last := rig.ingest.calls[len(rig.ingest.calls)-1]
	if len(last.Submissions) != 1 || last.Submissions[0].ExternalSubmitID != "105" ||
		last.Submissions[0].Verdict != "OK" {
		t.Fatalf("ingest rows = %+v, want the judged 105 as OK（旧行由条件 upsert 改正）", last.Submissions)
	}

	// 重复抓取同一批：断点不动，事实输入也不变（OJD 的条件 upsert 保证不重复行，L3 锁死）。
	third := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindManual)
	if err := rig.pipeline.RunJob(context.Background(), third); err != nil {
		t.Fatalf("third RunJob: %v", err)
	}
	if state := rig.states.states[stateKey(rigUser, "CODEFORCES")]; state.Checkpoint != "105" {
		t.Fatalf("replayed checkpoint = %q, want 105（重复抓取不推进也不回退）", state.Checkpoint)
	}
	if len(rig.ingest.calls) != 3 {
		t.Fatalf("ingest calls = %d, want 3", len(rig.ingest.calls))
	}
}

// TestRunJobIsIdempotentForTerminalJob covers 重复投递（08 §2.7-4）：终态作业不再抓取。
func TestRunJobIsIdempotentForTerminalJob(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces")}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		Mode: domain.SyncModeServer, Status: "IDLE",
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindManual)
	for i := 0; i < 2; i++ {
		if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
			t.Fatalf("RunJob #%d: %v", i, err)
		}
	}
	if len(fetcher.requests) != 1 {
		t.Fatalf("fetch calls = %d, want 1（第二次是终态幂等空转）", len(fetcher.requests))
	}
	if len(rig.ingest.calls) != 1 {
		t.Fatalf("ingest calls = %d, want 1", len(rig.ingest.calls))
	}
}

// TestRunJobRecordsUnavailableFetcher covers NC/LC 在途：留注册点而不是静默跳过。
func TestRunJobRecordsUnavailableFetcher(t *testing.T) {
	rig := newPipelineRig(t)
	rig.states.seed(rigUser, "NOWCODER", "nc_handle", app.SyncState{
		Mode: domain.SyncModeServer, Status: "IDLE",
	})
	jobID := rig.queueJob(t, rigUser, "NOWCODER", domain.KindCron)

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := rig.jobs.jobs[jobID]
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeFetcherUnavailable {
		t.Fatalf("job = %+v, want FAILED/%s", job, app.CodeFetcherUnavailable)
	}
	if len(rig.ingest.calls) != 0 {
		t.Fatalf("ingest calls = %d, want 0（没有抓取就不许写事实表）", len(rig.ingest.calls))
	}
	if len(rig.states.failed) != 1 {
		t.Fatalf("sync state failures = %v, want 1", rig.states.failed)
	}
}

// TestRunJobRejectsPluginPlatform covers 洛谷/QOJ 只能插件同步（08 §2.6-4）。
func TestRunJobRejectsPluginPlatform(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "LuoGu", batch: batchOf("LuoGu")}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "LUOGU", "luogu_handle", app.SyncState{
		Mode: domain.SyncModePlugin, Status: "IDLE",
	})
	jobID := rig.queueJob(t, rigUser, "LUOGU", domain.KindCron)

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := rig.jobs.jobs[jobID]
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeSyncModePlugin {
		t.Fatalf("job = %+v, want FAILED/%s", job, app.CodeSyncModePlugin)
	}
	if len(fetcher.requests) != 0 {
		t.Fatalf("plugin platform must not be fetched, got %d calls", len(fetcher.requests))
	}
}

// TestRunJobClassifiesFetchErrors covers 失败分类矩阵（08 §2.7-5）：
// 每种上游情况 → 哪个 error_code / 固定中文提示 / 是否永久错误（停掉定时重试）。
// 分类只看 fetch.FailureKind，不看错误文案——所以这里的用例一律是**类型化**的。
func TestRunJobClassifiesFetchErrors(t *testing.T) {
	const invalidHandleHint = "牛客绑定需要数字 ID（个人主页链接里的那串数字），请解绑后重新绑定。"
	cases := []struct {
		name        string
		err         error
		want        string
		wantMessage string
		wantRebind  bool
	}{
		// 永久错误：平台账号不存在 / 绑定格式非法 → 停掉定时重试，等用户换绑。
		{name: "handle missing", err: fetch.NewFailure(fetch.FailureHandleMissing, "CodeForces", nil),
			want: app.CodeFetchHandleMissing, wantRebind: true},
		{name: "invalid handle", err: &fetch.InvalidHandleError{Platform: "NowCoder", Hint: invalidHandleHint},
			want: app.CodeFetchHandleInvalid, wantMessage: invalidHandleHint, wantRebind: true},
		{name: "invalid handle without hint", err: &fetch.InvalidHandleError{Platform: "NowCoder"},
			want: app.CodeFetchHandleInvalid, wantRebind: true},
		// 平台侧/临时错误：保留退避重试。
		{name: "risk control half response", err: fetch.NewFailure(fetch.FailureDataUnavailable, "LeetCode", nil),
			want: app.CodeFetchDataUnavailable},
		{name: "http 403", err: fetch.NewStatusFailure("CodeForces", 403, nil), want: app.CodeFetchForbidden},
		{name: "login page", err: fetch.NewFailure(fetch.FailureForbidden, "NowCoder", nil), want: app.CodeFetchForbidden},
		{name: "http 429", err: fetch.NewStatusFailure("AtCoder", 429, nil), want: app.CodeFetchRateLimited},
		{name: "call limit", err: fetch.NewFailure(fetch.FailureRateLimited, "CodeForces", nil),
			want: app.CodeFetchRateLimited},
		{name: "network", err: fetch.NewFailure(fetch.FailureTransport, "NowCoder", errors.New("dial tcp: connection refused")),
			want: app.CodeFetchNetwork},
		{name: "parse", err: fetch.NewFailure(fetch.FailureParse, "AtCoder", errors.New("invalid character '<'")),
			want: app.CodeFetchParseFailed},
		// 超时必须压过包装它的 TRANSPORT 类别：用户能照做的结论是「超时」。
		{name: "timeout", err: context.DeadlineExceeded, want: app.CodeFetchTimeout},
		{name: "wrapped timeout", err: fetch.NewFailure(fetch.FailureTransport, "AtCoder", context.DeadlineExceeded),
			want: app.CodeFetchTimeout},
		// 未分类的底层错误（编程/配置问题）不许冒充任何具体原因。
		{name: "other", err: errors.New("dial tcp: connection refused"), want: app.CodeFetchFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fetcher := &pipelineFetcher{platform: "CodeForces", err: tc.err}
			rig := newPipelineRig(t, fetcher)
			rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
				Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "100",
			})
			jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
			if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
				t.Fatalf("RunJob: %v", err)
			}
			job := rig.jobs.jobs[jobID]
			if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != tc.want {
				t.Fatalf("job = %+v, want FAILED/%s", job, tc.want)
			}
			// 脱敏：error_message 只放本仓固定中文提示，不含上游原文/HTML/网络细节。
			if job.ErrorMessage == nil || *job.ErrorMessage == "" ||
				strings.Contains(*job.ErrorMessage, "<html>") ||
				strings.Contains(*job.ErrorMessage, "invalid character") ||
				strings.Contains(*job.ErrorMessage, "dial tcp") {
				t.Fatalf("error_message = %v, want a non-empty sanitized Chinese hint", job.ErrorMessage)
			}
			if tc.wantMessage != "" && *job.ErrorMessage != tc.wantMessage {
				t.Fatalf("error_message = %v，want %q（可读处置提示）", job.ErrorMessage, tc.wantMessage)
			}
			state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
			if state.LastError == nil || *state.LastError != *job.ErrorMessage {
				t.Fatalf("sync_state.last_error = %v，want %v（绑定页要能直接展示）", state.LastError, job.ErrorMessage)
			}
			if state.Checkpoint != "100" || state.ConsecutiveFail != 1 {
				t.Fatalf("sync state = %+v, want checkpoint kept + failure counted", state)
			}
			// 永久错误停掉定时重试；其余失败按退避排下一次（连续失败 1 次 = 1h）。
			last := len(rig.states.retries) - 1
			if rig.states.rebind[last] != tc.wantRebind {
				t.Fatalf("needs_rebind = %v, want %v", rig.states.rebind[last], tc.wantRebind)
			}
			if tc.wantRebind {
				if rig.states.retries[last] != nil {
					t.Fatalf("next_retry_at = %v, want nil（永久错误不再定时重试）", rig.states.retries[last])
				}
			} else if rig.states.retries[last] == nil ||
				!rig.states.retries[last].Equal(rig.clock.Add(domain.RetryDelay(1))) {
				t.Fatalf("next_retry_at = %v, want %v（第 1 次失败退避 1h）",
					rig.states.retries[last], rig.clock.Add(domain.RetryDelay(1)))
			}
			if len(rig.ingest.calls) != 0 {
				t.Fatalf("ingest calls = %d, want 0（失败不得写事实表）", len(rig.ingest.calls))
			}
		})
	}
}

// TestRunJobLegacyNowCoderNicknameFailsFast covers t24: a NOWCODER binding written
// before the numeric-id rule must fail before any HTTP request, with a readable
// last_error the binding page can show instead of a generic 404/parse failure.
func TestRunJobLegacyNowCoderNicknameFailsFast(t *testing.T) {
	httpCalls := 0
	fetcher := nowcoder.New(nowcoder.WithHTTPDoer(fetch.HTTPDoerFunc(func(*http.Request) (*http.Response, error) {
		httpCalls++
		return nil, errors.New("must not reach NowCoder")
	})))
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "NOWCODER", "legacy_nickname", app.SyncState{
		Mode: domain.SyncModeServer, Status: "IDLE",
	})
	jobID := rig.queueJob(t, rigUser, "NOWCODER", domain.KindCron)

	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	const wantHint = "牛客绑定需要数字 ID（个人主页链接里的那串数字），请解绑后重新绑定。"
	job := rig.jobs.jobs[jobID]
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeFetchHandleInvalid {
		t.Fatalf("job = %+v，want FAILED/%s", job, app.CodeFetchHandleInvalid)
	}
	if job.ErrorMessage == nil || *job.ErrorMessage != wantHint {
		t.Fatalf("error_message = %v，want %q", job.ErrorMessage, wantHint)
	}
	state := rig.states.states[stateKey(rigUser, "NOWCODER")]
	if state.LastError == nil || *state.LastError != wantHint {
		t.Fatalf("sync_state.last_error = %v，want %q（用户绑定页看到的句子）", state.LastError, wantHint)
	}
	if httpCalls != 0 {
		t.Fatalf("http calls = %d，want 0（非数字 handle 不得请求牛客）", httpCalls)
	}
	if len(rig.ingest.calls) != 0 {
		t.Fatalf("ingest calls = %d，want 0（失败不得写事实表）", len(rig.ingest.calls))
	}
}
