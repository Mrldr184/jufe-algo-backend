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
		return state
	})
}

func (s *pipelineStates) MarkFailed(_ context.Context, userID, platform, lastError string, _ time.Time) error {
	s.failed = append(s.failed, stateKey(userID, platform))
	return s.update(userID, platform, func(state app.SyncState) app.SyncState {
		state.Status = "IDLE"
		state.LastError = &lastError
		state.ConsecutiveFail++
		return state
	})
}

func (s *pipelineStates) ListDue(context.Context, time.Time, int) ([]app.DueAccount, error) {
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

// TestRunJobClassifiesFetchErrors covers 失败分类（08 §2.7-5）与脱敏。
func TestRunJobClassifiesFetchErrors(t *testing.T) {
	const invalidHandleHint = "牛客绑定需要数字 ID（个人主页链接里的那串数字），请解绑后重新绑定。"
	cases := []struct {
		name        string
		err         error
		want        string
		wantMessage string
	}{
		{name: "http 403", err: errors.New("codeforces: http 403: <html>blocked</html>"), want: app.CodeFetchForbidden},
		{name: "call limit", err: errors.New("codeforces: api status: Call limit exceeded"), want: app.CodeFetchRateLimited},
		{name: "parse", err: errors.New("atcoder: decode user/submissions: invalid character '<'"), want: app.CodeFetchParseFailed},
		{name: "handle", err: errors.New("codeforces: api status: handle: User with handle nobody not found"), want: app.CodeFetchHandleMissing},
		// 类型化的存量脏绑定错误：code 独立，message 是本仓固定提示，用户可直接照做。
		{
			name: "invalid handle",
			err:  &fetch.InvalidHandleError{Platform: "NowCoder", Hint: invalidHandleHint},
			want: app.CodeFetchHandleInvalid, wantMessage: invalidHandleHint,
		},
		{name: "timeout", err: context.DeadlineExceeded, want: app.CodeFetchTimeout},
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
			// 脱敏：error_message 不得包含上游原始文本/HTML。
			if job.ErrorMessage == nil || strings.Contains(*job.ErrorMessage, "<html>") ||
				strings.Contains(*job.ErrorMessage, "invalid character") {
				t.Fatalf("error_message = %v, want sanitized Chinese hint", job.ErrorMessage)
			}
			if tc.wantMessage != "" && (job.ErrorMessage == nil || *job.ErrorMessage != tc.wantMessage) {
				t.Fatalf("error_message = %v，want %q（可读处置提示）", job.ErrorMessage, tc.wantMessage)
			}
			state := rig.states.states[stateKey(rigUser, "CODEFORCES")]
			if tc.wantMessage != "" && (state.LastError == nil || *state.LastError != tc.wantMessage) {
				t.Fatalf("sync_state.last_error = %v，want %q（绑定页要能直接展示）", state.LastError, tc.wantMessage)
			}
			if state.Checkpoint != "100" || state.ConsecutiveFail != 1 {
				t.Fatalf("sync state = %+v, want checkpoint kept + failure counted", state)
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
