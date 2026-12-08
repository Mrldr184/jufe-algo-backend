package ojd_test

// OJD ingest 的独立验收（08 `2.5 / 07 `3.6 / 附录 G `0）：
// 幂等、力扣零假行、aggregate-only 平台不落流水、未知平台在写库前拒绝。
//
// 用内存 fake 实现 app.IngestRepo：断言的是**用例层向仓库发出的写指令**，
// 与实现内部的 SQL 无关；真实 PG 上的 GREATEST 双向语义另见集成用例（下一批）。
// 未设 JUFE_TEST_POSTGRES_DSN 也不需要 DB（本文件全在 PR 档）。

import (
	"context"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
)

// fakeIngestRepo records writes with upsert semantics (idempotent by business key).
type fakeIngestRepo struct {
	submissions map[string]app.NewSubmission // key: platform|externalID
	solved      map[string]bool              // key: platform|problemKey
	aggregates  map[string]app.AggregateStat // key: platform
	daily       map[string]app.DailyStat     // key: platform|date

	insertSubmissionCalls int
	insertSolvedCalls     int
	aggregateCalls        int
	dailyCalls            int
}

func newFakeIngestRepo() *fakeIngestRepo {
	return &fakeIngestRepo{
		submissions: map[string]app.NewSubmission{},
		solved:      map[string]bool{},
		aggregates:  map[string]app.AggregateStat{},
		daily:       map[string]app.DailyStat{},
	}
}

func (f *fakeIngestRepo) InsertSubmission(ctx context.Context, userID string, sub app.NewSubmission) error {
	f.insertSubmissionCalls++
	f.submissions[sub.Platform+"|"+sub.ExternalSubmitID] = sub
	return nil
}

func (f *fakeIngestRepo) InsertSolvedProblem(ctx context.Context, userID string, solved app.SolvedProblem) error {
	f.insertSolvedCalls++
	f.solved[solved.Platform+"|"+solved.ProblemKey] = true
	return nil
}

func (f *fakeIngestRepo) RecomputeHistoryStats(ctx context.Context, userID, platform string) error {
	return nil
}

func (f *fakeIngestRepo) UpsertAggregateStats(ctx context.Context, userID string, stat app.AggregateStat) error {
	f.aggregateCalls++
	f.aggregates[stat.Platform] = stat
	return nil
}

func (f *fakeIngestRepo) UpsertDailyStat(ctx context.Context, userID string, stat app.DailyStat) error {
	f.dailyCalls++
	f.daily[stat.Platform+"|"+stat.Date.Format("2006-01-02")] = stat
	return nil
}

type immediateTx struct{}

func (immediateTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

type seqIDs struct{ n int }

func (s *seqIDs) NewID() (string, error) { s.n++; return "id-" + string(rune('0'+s.n)), nil }

// newIngest builds the service under test.
func newIngest(repo app.IngestRepo) *app.IngestService {
	return app.NewIngestService(repo, immediateTx{}, fixedClock{now: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}, &seqIDs{})
}

// TestIngestIsIdempotent 覆盖 08 `2.5「重复执行不改变结果」：
// 行数与汇总值两次运行后完全一致（不只是"不报错"）。
func TestIngestIsIdempotent(t *testing.T) {
	repo := newFakeIngestRepo()
	svc := newIngest(repo)

	input := app.IngestInput{
		UserID:      "user-1",
		Platform:    "codeforces",
		FullHistory: true,
		Submissions: []app.NewSubmission{
			{Platform: "codeforces", ExternalSubmitID: "s-1", ProblemKey: "1A", Verdict: "AC", SubmittedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
			{Platform: "codeforces", ExternalSubmitID: "s-2", ProblemKey: "1A", Verdict: "WA", SubmittedAt: time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC)},
		},
		Aggregate: &app.AggregateStat{Platform: "codeforces", TotalAC: 500, TotalSubmits: 900, ACSubmits: 500},
		Daily:     []app.DailyStat{{Platform: "codeforces", Date: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Submits: 2}},
	}

	first, err := svc.Ingest(context.Background(), input)
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	rowsAfterFirst := map[string]int{
		"submissions": len(repo.submissions), "solved": len(repo.solved),
		"aggregates": len(repo.aggregates), "daily": len(repo.daily),
	}
	second, err := svc.Ingest(context.Background(), input)
	if err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	rowsAfterSecond := map[string]int{
		"submissions": len(repo.submissions), "solved": len(repo.solved),
		"aggregates": len(repo.aggregates), "daily": len(repo.daily),
	}
	if first != second {
		t.Fatalf("IngestResult not idempotent: first=%+v second=%+v", first, second)
	}
	if len(rowsAfterFirst) != len(rowsAfterSecond) {
		t.Fatalf("row map shape differs")
	}
	for name, count := range rowsAfterFirst {
		if rowsAfterSecond[name] != count {
			t.Errorf("%s rows = %d after second run, want %d（重复执行必须结果不变）", name, rowsAfterSecond[name], count)
		}
	}
	// 汇总值也不变（aggregate 是 upsert，不是累加）。
	// 注意：仓库收到的 Platform 是**归一后的 DB 口径**，不是输入字面量，因此按行取值。
	if len(repo.aggregates) != 1 {
		t.Fatalf("aggregate rows = %d, want 1", len(repo.aggregates))
	}
	for _, got := range repo.aggregates {
		if got.TotalAC != 500 || got.TotalSubmits != 900 {
			t.Errorf("aggregate = %+v after second run, want the same 500/900", got)
		}
	}
}

// TestIngestLeetCodeWritesNoRows 覆盖力扣**零假行**：即使输入携带明细，
// 也绝不允许写 submissions/solved（结构断言：写指令次数为 0）。
func TestIngestLeetCodeWritesNoRows(t *testing.T) {
	repo := newFakeIngestRepo()
	svc := newIngest(repo)

	result, err := svc.Ingest(context.Background(), app.IngestInput{
		UserID:      "user-1",
		Platform:    "leetcode",
		FullHistory: true, // 调用方误传 true：力扣是 aggregate-only 平台
		Submissions: []app.NewSubmission{
			{Platform: "leetcode", ExternalSubmitID: "lc-1", ProblemKey: "two-sum", Verdict: "AC", SubmittedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
			{Platform: "leetcode", ExternalSubmitID: "lc-2", ProblemKey: "two-sum", Verdict: "WA", SubmittedAt: time.Date(2026, 12, 1, 10, 10, 0, 0, time.UTC)},
		},
		Aggregate: &app.AggregateStat{Platform: "leetcode", TotalAC: 321, TotalSubmits: 654, ACSubmits: 321},
	})
	if err != nil {
		t.Fatalf("leetcode ingest: %v", err)
	}
	if repo.insertSubmissionCalls != 0 {
		t.Errorf("leetcode wrote %d submission rows, want 0（零假行红线）", repo.insertSubmissionCalls)
	}
	if repo.insertSolvedCalls != 0 {
		t.Errorf("leetcode wrote %d solved rows, want 0（零假行红线）", repo.insertSolvedCalls)
	}
	if len(repo.submissions) != 0 || len(repo.solved) != 0 {
		t.Errorf("leetcode left %d submissions / %d solved rows", len(repo.submissions), len(repo.solved))
	}
	// 生涯汇总仍要落库（这是力扣唯一允许的写入）。
	if repo.aggregateCalls != 1 || len(repo.aggregates) != 1 {
		t.Fatalf("aggregate calls=%d rows=%d, want exactly one upsert", repo.aggregateCalls, len(repo.aggregates))
	}
	for _, got := range repo.aggregates {
		if got.TotalAC != 321 || got.TotalSubmits != 654 {
			t.Errorf("leetcode aggregate = %+v, want total_ac=321/total_submits=654", got)
		}
	}
	if !result.Aggregate || result.Submissions != 0 {
		t.Errorf("IngestResult = %+v, want Aggregate=true and Submissions=0", result)
	}
}

// TestIngestRejectsUnknownPlatformBeforeWrites 覆盖：未知平台必须在写库前拒绝。
func TestIngestRejectsUnknownPlatformBeforeWrites(t *testing.T) {
	repo := newFakeIngestRepo()
	svc := newIngest(repo)
	if _, err := svc.Ingest(context.Background(), app.IngestInput{UserID: "user-1", Platform: "not-a-platform"}); err == nil {
		t.Fatalf("unknown platform must be rejected")
	}
	if repo.insertSubmissionCalls+repo.insertSolvedCalls+repo.aggregateCalls+repo.dailyCalls != 0 {
		t.Fatalf("rejected ingest still wrote rows (calls=%d/%d/%d/%d)",
			repo.insertSubmissionCalls, repo.insertSolvedCalls, repo.aggregateCalls, repo.dailyCalls)
	}
	// 空 user id 同样在写库前拒绝。
	if _, err := svc.Ingest(context.Background(), app.IngestInput{UserID: "  ", Platform: "codeforces"}); err == nil {
		t.Fatalf("empty user id must be rejected")
	}
	if repo.insertSubmissionCalls+repo.aggregateCalls != 0 {
		t.Fatalf("empty-user ingest still wrote rows")
	}
}

// TestIngestDailyUpsertIdempotent 覆盖日汇总按 (platform,date) upsert：
// 同一批跑两次，日行数不增长，且数值以最后一次为准。
func TestIngestDailyUpsertIdempotent(t *testing.T) {
	repo := newFakeIngestRepo()
	svc := newIngest(repo)
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	input := app.IngestInput{
		UserID: "user-1", Platform: "leetcode",
		Daily: []app.DailyStat{{Platform: "leetcode", Date: day, Submits: 7}},
	}
	for i := 0; i < 2; i++ {
		if _, err := svc.Ingest(context.Background(), input); err != nil {
			t.Fatalf("run %d: %v", i+1, err)
		}
	}
	if len(repo.daily) != 1 {
		t.Fatalf("daily rows = %d, want 1（按 platform+date upsert）", len(repo.daily))
	}
	for _, got := range repo.daily {
		if got.Submits != 7 {
			t.Fatalf("daily submits = %d, want 7", got.Submits)
		}
		if got.Date.Format("2006-01-02") != "2026-12-01" {
			t.Fatalf("daily date = %s, want 2026-12-01", got.Date.Format("2006-01-02"))
		}
	}
}
