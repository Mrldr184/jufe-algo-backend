//go:build integration

package app_test

// 服务端抓取管线的 L3 集成测试（《数据从哪里来》；真 PostgreSQL，-p 1）：
// 成功同事务写 ojdata + sync_states + sync_jobs；失败不写事实；重复幂等；
// 抓取期间换绑必须中止并保留断点。OJD ingest 用真实实现。

import (
	"context"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/fetch"
	"jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/test/testutil"
)

const (
	w3cUserA = "0192f0c4-7a3b-7c4d-8e9f-0000000c1001"
	w3cUserB = "0192f0c4-7a3b-7c4d-8e9f-0000000c1002"
	w3cT0    = 1_700_000_000
)

type w3cEnqueuer struct {
	mu   sync.Mutex
	jobs []string
	next int64
	err  error
}

func (e *w3cEnqueuer) InsertTx(_ context.Context, envelope app.SyncJobEnvelope) (int64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		return 0, e.err
	}
	e.jobs = append(e.jobs, envelope.JobID)
	e.next++
	return e.next, nil
}

func (e *w3cEnqueuer) calls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.jobs)
}

type w3cFetcher struct {
	platform string
	batch    fetch.Batch
	err      error
	before   func()
	requests []fetch.Request
}

func (f *w3cFetcher) Platform() string { return f.platform }

func (f *w3cFetcher) Fetch(_ context.Context, req fetch.Request) (fetch.Batch, error) {
	f.requests = append(f.requests, req)
	if f.before != nil {
		f.before()
	}
	return f.batch, f.err
}

type w3cStack struct {
	ctx      context.Context
	pool     *pgxpool.Pool
	pipeline *app.ServerSync
	states   *repo.SyncStateRepo
	jobs     *repo.SyncJobRepo
	enqueuer *w3cEnqueuer
	fetcher  *w3cFetcher
	ojd      *ojdata.Module
}

func w3cOpen(t *testing.T, fetcher *w3cFetcher) *w3cStack {
	t.Helper()
	testutil.RequirePostgres(t, "OJI 服务端抓取管线（真 PostgreSQL）")
	dsn := testutil.NewTestDatabase(t)
	testutil.ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("db.New: %v", err)
	}
	t.Cleanup(database.Close)
	if fetcher != nil {
		fetcher.platform = "CodeForces"
	}
	ojd := ojdata.New(ojdata.Deps{Pool: database.Pool(), Clock: clock.System{},
		IDs: ids.New(clock.System{}), Tx: database, Logger: logger})
	states := repo.NewSyncStateRepo(func(ctx context.Context) ojirepodb.DBTX { return database.Querier(ctx) })
	jobs := repo.NewSyncJobRepo(database.Pool())
	enqueuer := &w3cEnqueuer{}
	fetchers := app.NewFetcherRegistry()
	if fetcher != nil {
		fetchers = app.NewFetcherRegistry(fetcher)
	}
	pipeline := app.NewServerSync(app.ServerSyncDeps{
		States: states, Jobs: jobs, Queue: states, Enqueuer: enqueuer, Ingest: ojd.Ingest,
		Fetchers: fetchers, Tx: database, Clock: clock.System{},
		IDs: ids.New(clock.System{}), Logger: logger,
	})
	return &w3cStack{ctx: ctx, pool: database.Pool(), pipeline: pipeline,
		states: states, jobs: jobs, enqueuer: enqueuer, fetcher: fetcher, ojd: ojd}
}

func (s *w3cStack) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := s.pool.Exec(s.ctx, query, args...); err != nil {
		t.Fatalf("exec (%s): %v", query, err)
	}
}

func (s *w3cStack) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(s.ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count (%s): %v", query, err)
	}
	return n
}

func (s *w3cStack) wantUserCount(t *testing.T, query string, want int) {
	t.Helper()
	if got := s.count(t, query, uuid.MustParse(w3cUserA)); got != want {
		t.Fatalf("count = %d, want %d (%s)", got, want, query)
	}
}

func (s *w3cStack) seedBinding(t *testing.T, userID, platform, username, checkpoint string, pending bool) {
	t.Helper()
	s.exec(t, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, $3, $4, 1, now())`, uuid.New(), uuid.MustParse(userID), platform, username)
	s.exec(t, `INSERT INTO oj.sync_states (user_id, platform, mode, status, checkpoint, pending_full_sync)
		VALUES ($1, $2, 'SERVER', 'IDLE', $3, $4)`, uuid.MustParse(userID), platform, checkpoint, pending)
}

func (s *w3cStack) queueJob(t *testing.T, userID, platform, kind string) string {
	t.Helper()
	id := uuid.New()
	s.exec(t, `INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status)
		VALUES ($1, $2, $3, $4, 'QUEUED')`, id, uuid.MustParse(userID), platform, kind)
	return id.String()
}

type jobRow struct {
	Status  string
	Error   *string
	Message *string
	RiverPl *int64
}

func (s *w3cStack) loadJob(t *testing.T, id string) jobRow {
	t.Helper()
	var row jobRow
	if err := s.pool.QueryRow(s.ctx, `SELECT status, error_code, error_message, river_job_id
		FROM oj.sync_jobs WHERE id = $1`, uuid.MustParse(id)).
		Scan(&row.Status, &row.Error, &row.Message, &row.RiverPl); err != nil {
		t.Fatalf("load job %s: %v", id, err)
	}
	return row
}

type stateRow struct {
	Status      string
	Checkpoint  string
	Pending     bool
	LastSuccess *time.Time
	LastError   *string
	Fetched     int
	Failures    int
}

func (s *w3cStack) loadState(t *testing.T, userID, platform string) stateRow {
	t.Helper()
	var row stateRow
	if err := s.pool.QueryRow(s.ctx, `SELECT status, checkpoint, pending_full_sync,
			last_success_at, last_error, last_fetched_count, consecutive_failure
		FROM oj.sync_states WHERE user_id = $1 AND platform = $2`,
		uuid.MustParse(userID), platform).
		Scan(&row.Status, &row.Checkpoint, &row.Pending, &row.LastSuccess,
			&row.LastError, &row.Fetched, &row.Failures); err != nil {
		t.Fatalf("load state %s/%s: %v", userID, platform, err)
	}
	return row
}

func cfBatch(newestID int64) fetch.Batch {
	return fetch.Batch{Platform: "CodeForces", FullHistory: true, Submissions: []fetch.Submission{
		{ExternalSubmitID: "105", ProblemKey: "1679-B", ProblemName: "B. Stone Age", Verdict: "OK",
			Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+105, 0).UTC()},
		{ExternalSubmitID: strconv.FormatInt(newestID, 10), ProblemKey: "1679-C", ProblemName: "C. Wrong",
			Verdict: "WRONG_ANSWER", Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+newestID, 0).UTC()},
	}}
}

func TestIntegrationPipelineSuccessWritesFactsAndState(t *testing.T) {
	fetcher := &w3cFetcher{batch: cfBatch(106)}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", true)
	jobID := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)
	if err := stack.pipeline.RunJob(stack.ctx, jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	if job := stack.loadJob(t, jobID); job.Status != domain.JobSucceeded || job.Error != nil {
		t.Fatalf("job = %+v, want SUCCEEDED without error", job)
	}
	state := stack.loadState(t, w3cUserA, "CODEFORCES")
	if state.Checkpoint != "106" || state.Pending || state.LastSuccess == nil ||
		state.Fetched != 2 || state.Failures != 0 || state.Status != "IDLE" {
		t.Fatalf("state = %+v, want checkpoint=106/pending=false/fetched=2/IDLE", state)
	}
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, 2)
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.v_solved_problems WHERE user_id = $1`, 1)
	var submits, acSubmits, solved int
	if err := stack.pool.QueryRow(stack.ctx, `SELECT submits, ac_submits, solved
		FROM ojdata.v_platform_totals WHERE user_id = $1 AND platform = 'CODEFORCES'`,
		uuid.MustParse(w3cUserA)).Scan(&submits, &acSubmits, &solved); err != nil {
		t.Fatalf("v_platform_totals: %v", err)
	}
	if submits != 2 || acSubmits != 1 || solved != 1 {
		t.Fatalf("v_platform_totals = %d/%d/%d, want 2/1/1", submits, acSubmits, solved)
	}
	if len(stack.fetcher.requests) != 1 || !stack.fetcher.requests[0].NeedAll {
		t.Fatalf("fetch request = %+v, want NeedAll=true", stack.fetcher.requests)
	}
}

func TestIntegrationPipelineFailureWritesNoFacts(t *testing.T) {
	fetcher := &w3cFetcher{err: fetch.NewFailure(fetch.FailureForbidden, "CodeForces", nil)}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", false)
	jobID := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)
	if err := stack.pipeline.RunJob(stack.ctx, jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := stack.loadJob(t, jobID)
	if job.Status != domain.JobFailed || job.Error == nil || *job.Error != app.CodeFetchForbidden ||
		job.Message == nil || strings.Contains(*job.Message, "<html>") || strings.Contains(*job.Message, "Cloudflare") {
		t.Fatalf("job = %+v, want FAILED/%s with sanitized message", job, app.CodeFetchForbidden)
	}
	if state := stack.loadState(t, w3cUserA, "CODEFORCES"); state.Checkpoint != "100" ||
		state.Failures != 1 || state.LastError == nil || state.Status != "IDLE" {
		t.Fatalf("state = %+v, want checkpoint kept + failure counted + IDLE", state)
	}
	for _, table := range []string{"ojdata.submissions", "ojdata.platform_snapshots"} {
		stack.wantUserCount(t, "SELECT count(*) FROM "+table+" WHERE user_id = $1", 0)
	}
}

func TestIntegrationPipelineIsIdempotentOnReplay(t *testing.T) {
	fetcher := &w3cFetcher{batch: cfBatch(106)}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", false)
	first := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)
	if err := stack.pipeline.RunJob(stack.ctx, first); err != nil {
		t.Fatalf("first RunJob: %v", err)
	}
	if err := stack.pipeline.RunJob(stack.ctx, first); err != nil {
		t.Fatalf("replayed RunJob: %v", err)
	}
	second := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindManual)
	if err := stack.pipeline.RunJob(stack.ctx, second); err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, 2)
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.v_solved_problems WHERE user_id = $1`, 1)
	if state := stack.loadState(t, w3cUserA, "CODEFORCES"); state.Checkpoint != "106" || state.Fetched != 2 ||
		len(fetcher.requests) != 2 {
		t.Fatalf("state=%+v fetch=%d, want checkpoint=106/fetched=2/2 fetches", state, len(fetcher.requests))
	}
}

func TestIntegrationPipelinePersistsJudgingRowsAndCorrectsThem(t *testing.T) {
	fetcher := &w3cFetcher{batch: fetch.Batch{Platform: "CodeForces", FullHistory: true, Submissions: []fetch.Submission{
		{ExternalSubmitID: "105", ProblemKey: "1679-C", ProblemName: "C. Judging",
			Verdict: "TESTING", Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+105, 0).UTC()},
		{ExternalSubmitID: "104", ProblemKey: "1679-B", ProblemName: "B. Stone Age",
			Verdict: "OK", Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+104, 0).UTC()},
	}}}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", false)
	first := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)
	if err := stack.pipeline.RunJob(stack.ctx, first); err != nil {
		t.Fatalf("first RunJob: %v", err)
	}
	if state := stack.loadState(t, w3cUserA, "CODEFORCES"); state.Checkpoint != "104" || state.Fetched != 2 || state.Status != "IDLE" {
		t.Fatalf("state = %+v, want checkpoint=104/fetched=2/IDLE", state)
	}
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, 2)
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1
		AND external_submit_id = '105' AND verdict = 'UNKNOWN'`, 1)
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1
		AND external_submit_id = '104' AND verdict = 'AC'`, 1)

	fetcher.batch = fetch.Batch{Platform: "CodeForces", FullHistory: true, Submissions: []fetch.Submission{
		{ExternalSubmitID: "105", ProblemKey: "1679-C", ProblemName: "C. Judging",
			Verdict: "OK", Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+105, 0).UTC()},
	}}
	second := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindManual)
	if err := stack.pipeline.RunJob(stack.ctx, second); err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	if len(fetcher.requests) != 2 || fetcher.requests[1].NeedAll || fetcher.requests[1].SinceSubmitID != "104" {
		t.Fatalf("second fetch request = %+v, want NeedAll=false since=104", fetcher.requests)
	}
	if state := stack.loadState(t, w3cUserA, "CODEFORCES"); state.Checkpoint != "105" || state.Fetched != 1 {
		t.Fatalf("state = %+v, want checkpoint=105/fetched=1", state)
	}
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, 2)
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1
		AND external_submit_id = '105' AND verdict = 'AC'`, 1)
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1
		AND verdict = 'UNKNOWN'`, 0)

	third := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindManual)
	if err := stack.pipeline.RunJob(stack.ctx, third); err != nil {
		t.Fatalf("third RunJob: %v", err)
	}
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, 2)
	if state := stack.loadState(t, w3cUserA, "CODEFORCES"); state.Checkpoint != "105" {
		t.Fatalf("replayed state = %+v, want checkpoint 105", state)
	}
}

func TestIntegrationPipelineAbortsOnRebind(t *testing.T) {
	fetcher := &w3cFetcher{batch: cfBatch(106)}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", true)
	fetcher.before = func() {
		stack.exec(t, `UPDATE oj.platform_accounts SET binding_version = binding_version + 1,
			username = 'cf_renamed' WHERE user_id = $1 AND platform = 'CODEFORCES'`, uuid.MustParse(w3cUserA))
	}
	jobID := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)
	if err := stack.pipeline.RunJob(stack.ctx, jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := stack.loadJob(t, jobID)
	if job.Status != domain.JobFailed || job.Error == nil || *job.Error != app.CodeBindingChanged {
		t.Fatalf("job = %+v, want FAILED/%s", job, app.CodeBindingChanged)
	}
	if state := stack.loadState(t, w3cUserA, "CODEFORCES"); state.Checkpoint != "100" || !state.Pending {
		t.Fatalf("state = %+v, want checkpoint kept + pending true", state)
	}
	stack.wantUserCount(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, 0)
}
