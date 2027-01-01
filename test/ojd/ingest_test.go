package ojd_test

// OJD ingest 的独立验收（08 `2.5 / 07 `3.6 / 《成就规则目录》 `0）：
// 幂等、力扣零假行、aggregate-only 平台不落流水、未知平台在写库前拒绝。
//
// 用内存 fake 实现 app.IngestRepo：断言的是**用例层向仓库发出的写指令**，
// 与实现内部的 SQL 无关；真实 PG 上视图取 max 的语义另见集成用例（下一批）。
// 未设 JUFE_TEST_POSTGRES_DSN 也不需要 DB（本文件全在 PR 档）。

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
)

// fakeIngestRepo records fact writes only (submissions + snapshot observations).
// insertSolvedCalls / dailyCalls keep the old write-path counters as sentinels:
// since 00005 nothing writes them, so tests assert they stay 0.
type fakeIngestRepo struct {
	submissions map[string]app.NewSubmission // key: platform|externalID
	aggregates  map[string]app.AggregateStat // key: platform (snapshot observations)

	insertSubmissionCalls int
	insertSolvedCalls     int
	aggregateCalls        int
	dailyCalls            int
}

func newFakeIngestRepo() *fakeIngestRepo {
	return &fakeIngestRepo{
		submissions: map[string]app.NewSubmission{},
		aggregates:  map[string]app.AggregateStat{},
	}
}

func (f *fakeIngestRepo) InsertSubmission(ctx context.Context, userID string, sub app.NewSubmission) error {
	f.insertSubmissionCalls++
	f.submissions[sub.Platform+"|"+sub.ExternalSubmitID] = sub
	return nil
}

func (f *fakeIngestRepo) InsertPlatformSnapshot(ctx context.Context, userID string, stat app.AggregateStat) error {
	f.aggregateCalls++
	f.aggregates[stat.Platform] = stat
	return nil
}

type immediateTx struct{}

func (immediateTx) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time                  { return c.now }
func (c fixedClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

type seqIDs struct{ n int }

func (s *seqIDs) New() (uuid.UUID, error) {
	s.n++
	return uuid.MustParse(fmt.Sprintf("0192f0c4-7a3b-7c4d-8e9f-%012x", s.n)), nil
}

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
	}

	first, err := svc.Ingest(context.Background(), input)
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	rowsAfterFirst := map[string]int{
		"submissions": len(repo.submissions), "aggregates": len(repo.aggregates),
	}
	second, err := svc.Ingest(context.Background(), input)
	if err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	rowsAfterSecond := map[string]int{
		"submissions": len(repo.submissions), "aggregates": len(repo.aggregates),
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
	// 快照值也不变（追加 + 视图取 max，不是累加）。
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
// 也绝不允许写 submissions（solved 由视图现算，结构断言：写指令次数为 0）。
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
	if len(repo.submissions) != 0 {
		t.Errorf("leetcode left %d submission rows", len(repo.submissions))
	}
	// 生涯快照仍要落库（这是力扣唯一允许的写入）。
	if repo.aggregateCalls != 1 || len(repo.aggregates) != 1 {
		t.Fatalf("aggregate calls=%d rows=%d, want exactly one snapshot", repo.aggregateCalls, len(repo.aggregates))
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

// TestIngestPersistsJudgingRowsAsUnknown covers 「评测中的提交立即入库可见」：
// TESTING / 空 verdict 归一成 UNKNOWN 后照常写库（用户马上能看到这条提交，三数暂不计入
// AC），真实 verdict 由后续增量抓取的条件 upsert 改正（《数据从哪里来》）。
func TestIngestPersistsJudgingRowsAsUnknown(t *testing.T) {
	repo := newFakeIngestRepo()
	svc := newIngest(repo)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	result, err := svc.Ingest(context.Background(), app.IngestInput{
		UserID:      "user-1",
		Platform:    "codeforces",
		FullHistory: true,
		Submissions: []app.NewSubmission{
			{Platform: "codeforces", ExternalSubmitID: "judging-1", ProblemKey: "1A", Verdict: "TESTING", SubmittedAt: at},
			{Platform: "codeforces", ExternalSubmitID: "judging-2", ProblemKey: "1B", Verdict: "", SubmittedAt: at.Add(time.Minute)},
		},
	})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if result.Submissions != 2 || repo.insertSubmissionCalls != 2 {
		t.Fatalf("result/calls = %+v/%d, want both judging rows persisted（立即入库可见）",
			result, repo.insertSubmissionCalls)
	}
	if len(repo.submissions) != 2 {
		t.Fatalf("submissions rows = %d, want 2", len(repo.submissions))
	}
	for key, sub := range repo.submissions {
		if sub.Verdict != "UNKNOWN" {
			t.Fatalf("%s verdict = %q, want UNKNOWN（评测中不得当终态）", key, sub.Verdict)
		}
	}
}

// 力扣日历日汇总（存在时的 upsert 幂等）已随 ojdata.platform_daily_stats 删除：
// 《统计怎么算》 定力扣不参与窗口三数 / 热力图 / 最近提交 / 榜单 WEEK，日汇总没有读者。
// 原 TestIngestDailyUpsertIdempotent 一并移除。
