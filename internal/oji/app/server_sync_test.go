package app_test

// 服务端抓取管线的编排测试：用 fake 端口验证编排语义（以 job 行为准、失败分类、
// binding_version 守卫、全平台作业隔离、扫描/补投幂等）。真实 SQL/事务/唯一键语义由
// server_sync_pipeline_integration_test.go（真 PG，L3）覆盖。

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
	retries   []*time.Time
	rebind    []bool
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
	return s.update(userID, platform, func(state app.SyncState) app.SyncState { state.Status = "RUNNING"; return state })
}

func (s *pipelineStates) MarkSucceeded(_ context.Context, userID, platform, checkpoint string, fetched int, _ time.Time) error {
	s.succeeded = append(s.succeeded, stateKey(userID, platform))
	return s.update(userID, platform, func(state app.SyncState) app.SyncState {
		state.Status, state.Checkpoint, state.PendingFullSync = "IDLE", checkpoint, false
		state.LastFetchedCount, state.ConsecutiveFail, state.NeedsRebind = fetched, 0, false
		return state
	})
}

func (s *pipelineStates) MarkFailed(_ context.Context, userID, platform, lastError string,
	nextRetryAt *time.Time, needsRebind bool, _ time.Time) error {
	s.failed = append(s.failed, stateKey(userID, platform))
	s.retries = append(s.retries, nextRetryAt)
	s.rebind = append(s.rebind, needsRebind)
	return s.update(userID, platform, func(state app.SyncState) app.SyncState {
		state.Status, state.LastError = "IDLE", &lastError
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
	return j.transition(id, domain.JobQueued, func(job app.SyncJob) app.SyncJob { job.Status = domain.JobRunning; return job })
}

func (j *pipelineJobs) MarkSucceeded(_ context.Context, id string) (bool, error) {
	advanced, err := j.transition(id, domain.JobRunning, func(job app.SyncJob) app.SyncJob { job.Status = domain.JobSucceeded; return job })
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

type pipelineQueue struct{ jobs []app.SyncJob }

func (q *pipelineQueue) ClaimQueuedWithoutRiver(context.Context, int) ([]app.SyncJob, error) {
	return q.jobs, nil
}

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

type pipelineRig struct {
	pipeline *app.ServerSync
	states   *pipelineStates
	jobs     *pipelineJobs
	queue    *pipelineQueue
	ingest   *pipelineIngest
	enqueuer *fakeEnqueuer
	clock    time.Time
}

func newPipelineRig(t *testing.T, fetchers ...app.PlatformFetcher) *pipelineRig {
	t.Helper()
	return newPipelineRigWith(t, nil, fetchers...)
}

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

func batchOf(platform string, submissions ...fetch.Submission) fetch.Batch {
	return fetch.Batch{Platform: platform, Submissions: submissions, FullHistory: true}
}

func submission(id, key, verdict string, epoch int64) fetch.Submission {
	return fetch.Submission{ExternalSubmitID: id, ProblemKey: key, ProblemName: key,
		Verdict: verdict, Language: "cpp", SubmittedAt: time.Unix(epoch, 0).UTC()}
}

const rigUser = "0192f0c4-7a3b-7c4d-8e9f-0000000e0001"

// ---- tests -------------------------------------------------------------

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
		t.Fatalf("fetch request = %+v, want NeedAll=true since=100", fetcher.requests)
	}
}

// TestRunJobPersistsJudgingRowsWithoutAdvancingCheckpoint: 评测中的行照常入库，
// 但 checkpoint 只停在已判定的最后一条。
func TestRunJobPersistsJudgingRowsWithoutAdvancingCheckpoint(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces",
		submission("105", "1679-C", "TESTING", 1_700_000_105),
		submission("104", "1679-B", "OK", 1_700_000_104))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "100",
	})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if job := rig.jobs.jobs[jobID]; job.Status != domain.JobSucceeded {
		t.Fatalf("job status = %q, want SUCCEEDED", job.Status)
	}
	state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
	if state.Checkpoint != "104" || state.LastFetchedCount != 2 || state.Status != "IDLE" {
		t.Fatalf("sync state = %+v, want checkpoint=104/fetched=2/IDLE", state)
	}
	if len(rig.ingest.calls) != 1 || len(rig.ingest.calls[0].Submissions) != 2 ||
		rig.ingest.calls[0].Submissions[0].ExternalSubmitID != "105" || rig.ingest.calls[0].Submissions[0].Verdict != "TESTING" ||
		rig.ingest.calls[0].Submissions[1].ExternalSubmitID != "104" || rig.ingest.calls[0].Submissions[1].Verdict != "OK" {
		t.Fatalf("ingest rows = %+v, want 105/TESTING + 104/OK", rig.ingest.calls)
	}
}

func TestRunJobKeepsCheckpointWhenWholeBatchIsJudging(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces",
		submission("105", "1679-C", "TESTING", 1_700_000_105))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "104",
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

// TestRunJobCorrectsJudgedRowOnNextRound: 下一轮从停住的断点重抓，行以真实 verdict
// 再入库；同一批重放不再推进断点。
func TestRunJobCorrectsJudgedRowOnNextRound(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces",
		submission("105", "1679-C", "TESTING", 1_700_000_105),
		submission("104", "1679-B", "OK", 1_700_000_104))}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{
		UserID: rigUser, Platform: "CODEFORCES", Mode: domain.SyncModeServer, Status: "IDLE", Checkpoint: "100",
	})
	first := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), first); err != nil {
		t.Fatalf("first RunJob: %v", err)
	}
	fetcher.batch = batchOf("CodeForces", submission("105", "1679-C", "OK", 1_700_000_105))
	second := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindManual)
	if err := rig.pipeline.RunJob(context.Background(), second); err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	if len(fetcher.requests) != 2 || fetcher.requests[1].NeedAll || fetcher.requests[1].SinceSubmitID != "104" {
		t.Fatalf("second fetch request = %+v, want NeedAll=false since=104", fetcher.requests)
	}
	if state := rig.states.states[stateKey(rigUser, "CODEFORCES")]; state.Checkpoint != "105" || state.LastFetchedCount != 1 {
		t.Fatalf("sync state = %+v, want checkpoint=105/fetched=1", state)
	}
	last := rig.ingest.calls[len(rig.ingest.calls)-1]
	if len(last.Submissions) != 1 || last.Submissions[0].ExternalSubmitID != "105" || last.Submissions[0].Verdict != "OK" {
		t.Fatalf("ingest rows = %+v, want the judged 105 as OK", last.Submissions)
	}
	third := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindManual)
	if err := rig.pipeline.RunJob(context.Background(), third); err != nil {
		t.Fatalf("third RunJob: %v", err)
	}
	if state := rig.states.states[stateKey(rigUser, "CODEFORCES")]; state.Checkpoint != "105" || len(rig.ingest.calls) != 3 {
		t.Fatalf("replay state=%+v ingest=%d, want checkpoint 105 and 3 ingests", state, len(rig.ingest.calls))
	}
}

func TestRunJobIsIdempotentForTerminalJob(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "CodeForces", batch: batchOf("CodeForces")}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "CODEFORCES", "cf_handle", app.SyncState{Mode: domain.SyncModeServer, Status: "IDLE"})
	jobID := rig.queueJob(t, rigUser, "CODEFORCES", domain.KindManual)
	for i := 0; i < 2; i++ {
		if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
			t.Fatalf("RunJob #%d: %v", i, err)
		}
	}
	if len(fetcher.requests) != 1 || len(rig.ingest.calls) != 1 {
		t.Fatalf("fetch=%d ingest=%d, want 1/1（第二次终态幂等空转）", len(fetcher.requests), len(rig.ingest.calls))
	}
}

func TestRunJobRecordsUnavailableFetcher(t *testing.T) {
	rig := newPipelineRig(t)
	rig.states.seed(rigUser, "NOWCODER", "nc_handle", app.SyncState{Mode: domain.SyncModeServer, Status: "IDLE"})
	jobID := rig.queueJob(t, rigUser, "NOWCODER", domain.KindCron)
	if err := rig.pipeline.RunJob(context.Background(), jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := rig.jobs.jobs[jobID]
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeFetcherUnavailable {
		t.Fatalf("job = %+v, want FAILED/%s", job, app.CodeFetcherUnavailable)
	}
	if len(rig.ingest.calls) != 0 || len(rig.states.failed) != 1 {
		t.Fatalf("ingest=%d failed=%d, want 0/1", len(rig.ingest.calls), len(rig.states.failed))
	}
}

func TestRunJobRejectsPluginPlatform(t *testing.T) {
	fetcher := &pipelineFetcher{platform: "LuoGu", batch: batchOf("LuoGu")}
	rig := newPipelineRig(t, fetcher)
	rig.states.seed(rigUser, "LUOGU", "luogu_handle", app.SyncState{Mode: domain.SyncModePlugin, Status: "IDLE"})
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

func TestRunJobClassifiesFetchErrors(t *testing.T) {
	const invalidHandleHint = "牛客绑定需要数字 ID（个人主页链接里的那串数字），请解绑后重新绑定。"
	cases := []struct {
		name        string
		err         error
		want        string
		wantMessage string
		wantRebind  bool
	}{
		{name: "handle missing", err: fetch.NewFailure(fetch.FailureHandleMissing, "CodeForces", nil),
			want: app.CodeFetchHandleMissing, wantRebind: true},
		{name: "invalid handle", err: &fetch.InvalidHandleError{Platform: "NowCoder", Hint: invalidHandleHint},
			want: app.CodeFetchHandleInvalid, wantMessage: invalidHandleHint, wantRebind: true},
		{name: "invalid handle without hint", err: &fetch.InvalidHandleError{Platform: "NowCoder"},
			want: app.CodeFetchHandleInvalid, wantRebind: true},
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
		{name: "timeout", err: context.DeadlineExceeded, want: app.CodeFetchTimeout},
		{name: "wrapped timeout", err: fetch.NewFailure(fetch.FailureTransport, "AtCoder", context.DeadlineExceeded),
			want: app.CodeFetchTimeout},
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
				t.Fatalf("error_message = %v, want non-empty sanitized hint", job.ErrorMessage)
			}
			if tc.wantMessage != "" && *job.ErrorMessage != tc.wantMessage {
				t.Fatalf("error_message = %v, want %q", job.ErrorMessage, tc.wantMessage)
			}
			state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
			if state.LastError == nil || *state.LastError != *job.ErrorMessage || state.Checkpoint != "100" || state.ConsecutiveFail != 1 {
				t.Fatalf("sync state = %+v, want last_error mirrored + checkpoint kept + failure counted", state)
			}
			last := len(rig.states.retries) - 1
			if rig.states.rebind[last] != tc.wantRebind {
				t.Fatalf("needs_rebind = %v, want %v", rig.states.rebind[last], tc.wantRebind)
			}
			if tc.wantRebind {
				if rig.states.retries[last] != nil {
					t.Fatalf("next_retry_at = %v, want nil（永久错误不再定时重试）", rig.states.retries[last])
				}
			} else if rig.states.retries[last] == nil || !rig.states.retries[last].Equal(rig.clock.Add(domain.RetryDelay(1))) {
				t.Fatalf("next_retry_at = %v, want %v", rig.states.retries[last], rig.clock.Add(domain.RetryDelay(1)))
			}
			if len(rig.ingest.calls) != 0 {
				t.Fatalf("ingest calls = %d, want 0", len(rig.ingest.calls))
			}
		})
	}
}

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
	if job.Status != domain.JobFailed || job.ErrorCode == nil || *job.ErrorCode != app.CodeFetchHandleInvalid ||
		job.ErrorMessage == nil || *job.ErrorMessage != wantHint {
		t.Fatalf("job = %+v, want FAILED/%s with %q", job, app.CodeFetchHandleInvalid, wantHint)
	}
	if state := rig.states.states[stateKey(rigUser, "NOWCODER")]; state.LastError == nil || *state.LastError != wantHint {
		t.Fatalf("sync_state.last_error = %v, want %q", state.LastError, wantHint)
	}
	if httpCalls != 0 || len(rig.ingest.calls) != 0 {
		t.Fatalf("http=%d ingest=%d, want 0/0", httpCalls, len(rig.ingest.calls))
	}
}
