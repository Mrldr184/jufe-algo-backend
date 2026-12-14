//go:build integration

package app_test

// W3c 服务端抓取管线的 L3 集成测试（08 §2.7-2/§2.7-5；真 PostgreSQL，-p 1）。
//
// 为什么必须真库：本用例要证明四件事同时成立——
//   1. 成功路径在**同一个事务**里写 ojdata 事实表 + oj.sync_states + oj.sync_jobs；
//   2. 失败路径只落 FAILED/脱敏 error_code，ojdata 一行都不写（无脏数据）；
//   3. 重复执行幂等（OJD 唯一键 + job CAS）；
//   4. 抓取期间换绑（binding_version 变化）必须中止且保留断点。
//
// 门控：JUFE_TEST_POSTGRES_DSN + -tags=integration；每个用例自建 algo_test_* 库并 DROP。
// OJD 的 ingest 用**真实实现**（internal/ojdata 公开 module），不手写 SQL 抄一遍语义。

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

// w3cEnqueuer records InsertTx calls; the real River adapter is covered by cmd/server.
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

// w3cFetcher is one scripted platform fetcher (internal fetch types are in-domain).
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

// w3cStack is one scratch database with the real OJI repos and the real OJD ingest.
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

// w3cOpen builds the stack (caller seeds bindings/states afterwards).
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

	// 校准 fetcher 的 platform 字段：job 行是 DB 枚举，fetcher 报 PascalCase。
	if fetcher != nil {
		fetcher.platform = "CodeForces"
	}
	ojd := ojdata.New(ojdata.Deps{Pool: database.Pool(), Clock: clock.System{},
		IDs: ids.New(clock.System{}), TxRunner: database, Logger: logger})
	states := repo.NewSyncStateRepo(func(ctx context.Context) ojirepodb.DBTX {
		return database.Querier(ctx)
	})
	jobs := repo.NewSyncJobRepo(database.Pool())
	enqueuer := &w3cEnqueuer{}
	var fetchers app.FetcherRegistry
	if fetcher != nil {
		fetchers = app.NewFetcherRegistry(fetcher)
	} else {
		fetchers = app.NewFetcherRegistry()
	}
	pipeline := app.NewServerSync(app.ServerSyncDeps{
		States: states, Jobs: jobs, Queue: states, Enqueuer: enqueuer, Ingest: ojd.Ingest,
		Fetchers: fetchers, Tx: database, Clock: clock.System{},
		IDs: ids.New(clock.System{}), Logger: logger,
	})
	return &w3cStack{ctx: ctx, pool: database.Pool(), pipeline: pipeline,
		states: states, jobs: jobs, enqueuer: enqueuer, fetcher: fetcher, ojd: ojd}
}

// exec runs one statement.
func (s *w3cStack) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := s.pool.Exec(s.ctx, query, args...); err != nil {
		t.Fatalf("exec (%s): %v", query, err)
	}
}

// count runs one count query.
func (s *w3cStack) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.pool.QueryRow(s.ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count (%s): %v", query, err)
	}
	return n
}

// seedBinding inserts one binding + its sync state.
func (s *w3cStack) seedBinding(t *testing.T, userID, platform, username, checkpoint string, pending bool) {
	t.Helper()
	s.exec(t, `INSERT INTO oj.platform_accounts (id, user_id, platform, username, binding_version, bound_at)
		VALUES ($1, $2, $3, $4, 1, now())`, uuid.New(), uuid.MustParse(userID), platform, username)
	s.exec(t, `INSERT INTO oj.sync_states (user_id, platform, mode, status, checkpoint, pending_full_sync)
		VALUES ($1, $2, 'SERVER', 'IDLE', $3, $4)`, uuid.MustParse(userID), platform, checkpoint, pending)
}

// queueJob inserts one QUEUED job row directly (the real create path is tested elsewhere).
func (s *w3cStack) queueJob(t *testing.T, userID, platform, kind string) string {
	t.Helper()
	id := uuid.New()
	code := platform
	s.exec(t, `INSERT INTO oj.sync_jobs (id, user_id, platform, kind, status)
		VALUES ($1, $2, $3, $4, 'QUEUED')`, id, uuid.MustParse(userID), code, kind)
	return id.String()
}

// jobRow is the assertion view of one oj.sync_jobs row.
type jobRow struct {
	Status  string
	Error   *string
	Message *string
	RiverPl *int64
}

// loadJob reads one job row.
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

// stateRow is the assertion view of one oj.sync_states row.
type stateRow struct {
	Status      string
	Checkpoint  string
	Pending     bool
	LastSuccess *time.Time
	LastError   *string
	Fetched     int
	Failures    int
}

// loadState reads one sync state.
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

// cfBatch builds one CodeForces batch with an AC and a WA submission.
func cfBatch(newestID int64) fetch.Batch {
	return fetch.Batch{Platform: "CodeForces", FullHistory: true, Submissions: []fetch.Submission{
		{ExternalSubmitID: "105", ProblemKey: "1679-B", ProblemName: "B. Stone Age", Verdict: "OK",
			Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+105, 0).UTC()},
		{ExternalSubmitID: strconv.FormatInt(newestID, 10), ProblemKey: "1679-C", ProblemName: "C. Wrong",
			Verdict: "WRONG_ANSWER", Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+newestID, 0).UTC()},
	}}
}

// TestIntegrationPipelineSuccessWritesFactsAndState covers 成功路径（同一事务）。
func TestIntegrationPipelineSuccessWritesFactsAndState(t *testing.T) {
	fetcher := &w3cFetcher{batch: cfBatch(106)}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", true)
	jobID := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)

	if err := stack.pipeline.RunJob(stack.ctx, jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}

	job := stack.loadJob(t, jobID)
	if job.Status != domain.JobSucceeded || job.Error != nil {
		t.Fatalf("job = %+v, want SUCCEEDED without error", job)
	}
	state := stack.loadState(t, w3cUserA, "CODEFORCES")
	if state.Checkpoint != "106" || state.Pending || state.LastSuccess == nil ||
		state.Fetched != 2 || state.Failures != 0 || state.Status != "IDLE" {
		t.Fatalf("state = %+v, want checkpoint=106/pending=false/fetched=2/IDLE", state)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`,
		uuid.MustParse(w3cUserA)); got != 2 {
		t.Fatalf("ojdata.submissions = %d, want 2", got)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.v_solved_problems WHERE user_id = $1`,
		uuid.MustParse(w3cUserA)); got != 1 {
		t.Fatalf("ojdata.v_solved_problems = %d, want 1（只有 OK 计入；视图现算）", got)
	}
	// 三数由视图 v_platform_totals 现算（00005 后没有 platform_stats 汇总表）。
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
		t.Fatalf("fetch request = %+v, want NeedAll=true（pending_full_sync）", stack.fetcher.requests)
	}
}

// TestIntegrationPipelineFailureWritesNoFacts covers 失败路径（无脏数据 + 脱敏）。
func TestIntegrationPipelineFailureWritesNoFacts(t *testing.T) {
	fetcher := &w3cFetcher{err: fetch.NewFailure(fetch.FailureForbidden, "CodeForces", nil)}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", false)
	jobID := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)

	if err := stack.pipeline.RunJob(stack.ctx, jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := stack.loadJob(t, jobID)
	if job.Status != domain.JobFailed || job.Error == nil || *job.Error != app.CodeFetchForbidden {
		t.Fatalf("job = %+v, want FAILED/%s", job, app.CodeFetchForbidden)
	}
	if job.Message == nil || strings.Contains(*job.Message, "<html>") || strings.Contains(*job.Message, "Cloudflare") {
		t.Fatalf("error_message = %v, want sanitized text without upstream body", job.Message)
	}
	state := stack.loadState(t, w3cUserA, "CODEFORCES")
	if state.Checkpoint != "100" || state.Failures != 1 || state.LastError == nil || state.Status != "IDLE" {
		t.Fatalf("state = %+v, want checkpoint kept + failure counted + IDLE", state)
	}
	for _, table := range []string{"ojdata.submissions", "ojdata.platform_snapshots"} {
		if got := stack.count(t, "SELECT count(*) FROM "+table+" WHERE user_id = $1",
			uuid.MustParse(w3cUserA)); got != 0 {
			t.Fatalf("%s = %d rows after a failed fetch, want 0（失败不得写事实表）", table, got)
		}
	}
}

// TestIntegrationPipelineIsIdempotentOnReplay covers 重复执行幂等（唯一键 + CAS）。
func TestIntegrationPipelineIsIdempotentOnReplay(t *testing.T) {
	fetcher := &w3cFetcher{batch: cfBatch(106)}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", false)

	first := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)
	if err := stack.pipeline.RunJob(stack.ctx, first); err != nil {
		t.Fatalf("first RunJob: %v", err)
	}
	// 重复投递同一个作业：终态幂等空转，不重复抓取/写入。
	if err := stack.pipeline.RunJob(stack.ctx, first); err != nil {
		t.Fatalf("replayed RunJob: %v", err)
	}
	// 新作业 + 完全相同的批次：OJD 唯一键让事实行数不变。
	second := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindManual)
	if err := stack.pipeline.RunJob(stack.ctx, second); err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`,
		uuid.MustParse(w3cUserA)); got != 2 {
		t.Fatalf("ojdata.submissions = %d after replay, want 2", got)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.v_solved_problems WHERE user_id = $1`,
		uuid.MustParse(w3cUserA)); got != 1 {
		t.Fatalf("ojdata.v_solved_problems = %d after replay, want 1", got)
	}
	state := stack.loadState(t, w3cUserA, "CODEFORCES")
	if state.Checkpoint != "106" || state.Fetched != 2 {
		t.Fatalf("state = %+v, want checkpoint=106/fetched=2", state)
	}
	if len(fetcher.requests) != 2 {
		t.Fatalf("fetch calls = %d, want 2（终态重复投递不再抓取）", len(fetcher.requests))
	}
}

// TestIntegrationPipelinePersistsJudgingRowsAndCorrectsThem covers 评测中行的落库与改正
// （08 §2.7-2）。一轮抓到 [105 TESTING, 104 OK]：两条都入库（105 显示 UNKNOWN），但断点
// 停在 104；平台判完后第二轮从断点之后重抓，105 被条件 upsert 改正成 AC（行数不变、无
// UNKNOWN），断点推到 105；同一批再重放一次，事实行数与断点都不变。用真库才能证明
// 「旧行被更新而不是新增重复」与「UNKNOWN 会被改正」。
func TestIntegrationPipelinePersistsJudgingRowsAndCorrectsThem(t *testing.T) {
	judgingBatch := fetch.Batch{Platform: "CodeForces", FullHistory: true,
		Submissions: []fetch.Submission{
			{ExternalSubmitID: "105", ProblemKey: "1679-C", ProblemName: "C. Judging",
				Verdict: "TESTING", Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+105, 0).UTC()},
			{ExternalSubmitID: "104", ProblemKey: "1679-B", ProblemName: "B. Stone Age",
				Verdict: "OK", Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+104, 0).UTC()},
		}}
	fetcher := &w3cFetcher{batch: judgingBatch}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", false)
	userID := uuid.MustParse(w3cUserA)

	first := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)
	if err := stack.pipeline.RunJob(stack.ctx, first); err != nil {
		t.Fatalf("first RunJob: %v", err)
	}
	state := stack.loadState(t, w3cUserA, "CODEFORCES")
	if state.Checkpoint != "104" || state.Fetched != 2 || state.Status != "IDLE" {
		t.Fatalf("state = %+v, want checkpoint=104（不许越过评测中的 105）/fetched=2/IDLE", state)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, userID); got != 2 {
		t.Fatalf("ojdata.submissions = %d, want 2（评测中的行也要立即入库可见）", got)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1
		AND external_submit_id = '105' AND verdict = 'UNKNOWN'`, userID); got != 1 {
		t.Fatalf("105 UNKNOWN rows = %d, want 1（评测中先显示未知，不是丢行）", got)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1
		AND external_submit_id = '104' AND verdict = 'AC'`, userID); got != 1 {
		t.Fatalf("104 verdict rows = %d, want 1（已判完的行按 AC 入库）", got)
	}

	// 平台判完：真实 fetcher 从断点之后重抓，所以这一轮只返回 > 104 的行。
	fetcher.batch = fetch.Batch{Platform: "CodeForces", FullHistory: true,
		Submissions: []fetch.Submission{
			{ExternalSubmitID: "105", ProblemKey: "1679-C", ProblemName: "C. Judging",
				Verdict: "OK", Language: "GNU C++17", SubmittedAt: time.Unix(w3cT0+105, 0).UTC()},
		}}
	second := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindManual)
	if err := stack.pipeline.RunJob(stack.ctx, second); err != nil {
		t.Fatalf("second RunJob: %v", err)
	}
	if len(fetcher.requests) != 2 || fetcher.requests[1].NeedAll ||
		fetcher.requests[1].SinceSubmitID != "104" {
		t.Fatalf("second fetch request = %+v, want NeedAll=false since=104（从停住的断点之后重抓）",
			fetcher.requests)
	}
	state = stack.loadState(t, w3cUserA, "CODEFORCES")
	if state.Checkpoint != "105" || state.Fetched != 1 {
		t.Fatalf("state = %+v, want checkpoint=105/fetched=1（判完就能推进）", state)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, userID); got != 2 {
		t.Fatalf("ojdata.submissions = %d, want 2（改正旧行，不是新增重复）", got)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1
		AND external_submit_id = '105' AND verdict = 'AC'`, userID); got != 1 {
		t.Fatalf("105 AC rows = %d, want 1（真实 verdict 入库，不是 UNKNOWN）", got)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1
		AND verdict = 'UNKNOWN'`, userID); got != 0 {
		t.Fatalf("UNKNOWN rows = %d, want 0（判完后不得留下改不回来的 UNKNOWN）", got)
	}

	// 重复抓取幂等：同一批再跑一轮新作业，行数与断点都不变。
	third := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindManual)
	if err := stack.pipeline.RunJob(stack.ctx, third); err != nil {
		t.Fatalf("third RunJob: %v", err)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`, userID); got != 2 {
		t.Fatalf("ojdata.submissions = %d after replay, want 2", got)
	}
	if state = stack.loadState(t, w3cUserA, "CODEFORCES"); state.Checkpoint != "105" {
		t.Fatalf("replayed state = %+v, want checkpoint kept at 105", state)
	}
}

// TestIntegrationPipelineAbortsOnRebind covers 事务内 binding_version 复核（08 §2.7-2）。
func TestIntegrationPipelineAbortsOnRebind(t *testing.T) {
	fetcher := &w3cFetcher{batch: cfBatch(106)}
	stack := w3cOpen(t, fetcher)
	stack.seedBinding(t, w3cUserA, "CODEFORCES", "cf_handle", "100", true)
	// 抓取过程中换绑：binding_version 1 -> 2。
	fetcher.before = func() {
		stack.exec(t, `UPDATE oj.platform_accounts SET binding_version = binding_version + 1,
			username = 'cf_renamed' WHERE user_id = $1 AND platform = 'CODEFORCES'`,
			uuid.MustParse(w3cUserA))
	}
	jobID := stack.queueJob(t, w3cUserA, "CODEFORCES", domain.KindCron)

	if err := stack.pipeline.RunJob(stack.ctx, jobID); err != nil {
		t.Fatalf("RunJob: %v", err)
	}
	job := stack.loadJob(t, jobID)
	if job.Status != domain.JobFailed || job.Error == nil || *job.Error != app.CodeBindingChanged {
		t.Fatalf("job = %+v, want FAILED/%s", job, app.CodeBindingChanged)
	}
	state := stack.loadState(t, w3cUserA, "CODEFORCES")
	if state.Checkpoint != "100" || !state.Pending {
		t.Fatalf("state = %+v, want 断点保留 + pending_full_sync 仍为 true", state)
	}
	if got := stack.count(t, `SELECT count(*) FROM ojdata.submissions WHERE user_id = $1`,
		uuid.MustParse(w3cUserA)); got != 0 {
		t.Fatalf("ojdata.submissions = %d after abort, want 0（换绑前的数据不得落库）", got)
	}
}
