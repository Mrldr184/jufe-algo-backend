package app_test

// 插件分页写入的用例级验收（08 §2.9-5）：
//   · 只调两张事实表的 Returning 写入，绝不碰 platform_stats / daily；
//   · accepted 只数真正新增的 submissions（重放 → 0）；
//   · 复用 ingest 归一（verdict / canonical key / platform code）；
//   · AC 按 problem_key 去重且 FirstACAt 取页内最早；
//   · 空 user id / 空 external id / 非插件平台在写库前拒绝；
//   · 不新开事务（ambient tx 由调用方负责）。

import (
	"context"
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
)

// fakePluginRepo implements both app.IngestRepo (server ingest) and the plugin
// Returning port, recording which write methods the use case actually calls.
type fakePluginRepo struct {
	submissions map[string]app.NewSubmission
	solved      map[string]app.SolvedProblem

	submissionWrites int
	solvedWrites     int
	legacyWrites     int
	statsWrites      int
}

func newFakePluginRepo() *fakePluginRepo {
	return &fakePluginRepo{
		submissions: map[string]app.NewSubmission{},
		solved:      map[string]app.SolvedProblem{},
	}
}

func (f *fakePluginRepo) InsertSubmission(context.Context, string, app.NewSubmission) error {
	f.legacyWrites++
	return nil
}

func (f *fakePluginRepo) InsertSolvedProblem(context.Context, string, app.SolvedProblem) error {
	f.legacyWrites++
	return nil
}

func (f *fakePluginRepo) RecomputeHistoryStats(context.Context, string, string) error {
	f.statsWrites++
	return nil
}

func (f *fakePluginRepo) UpsertAggregateStats(context.Context, string, app.AggregateStat) error {
	f.statsWrites++
	return nil
}

func (f *fakePluginRepo) UpsertDailyStat(context.Context, string, app.DailyStat) error {
	f.statsWrites++
	return nil
}

func (f *fakePluginRepo) InsertSubmissionReturning(_ context.Context, _ string, sub app.NewSubmission) (bool, error) {
	f.submissionWrites++
	key := sub.Platform + "|" + sub.ExternalSubmitID
	if _, ok := f.submissions[key]; ok {
		return false, nil
	}
	f.submissions[key] = sub
	return true, nil
}

func (f *fakePluginRepo) InsertSolvedProblemReturning(_ context.Context, _ string, solved app.SolvedProblem) (bool, error) {
	f.solvedWrites++
	key := solved.Platform + "|" + solved.ProblemKey
	if _, ok := f.solved[key]; ok {
		return false, nil
	}
	f.solved[key] = solved
	return true, nil
}

// failTx makes an accidental new transaction fail the test.
type failTx struct{ calls int }

func (t *failTx) WithTx(context.Context, func(context.Context) error) error {
	t.calls++
	return errors.New("plugin page must not open its own transaction")
}

func newPluginService() (*app.IngestService, *fakePluginRepo, *failTx) {
	repo := newFakePluginRepo()
	tx := &failTx{}
	return app.NewIngestService(repo, tx, nil, nil), repo, tx
}

func pageClock(offset time.Duration) time.Time {
	return time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC).Add(offset)
}

// TestIngestPluginPageWritesOnlyFactTables 覆盖只写两张事实表 + accepted 计数。
func TestIngestPluginPageWritesOnlyFactTables(t *testing.T) {
	svc, repo, tx := newPluginService()
	records := []app.PluginPageRecord{
		{ExternalSubmitID: "s1", ProblemKey: "p1001", ProblemName: "A+B", Verdict: "ac", Language: "C++", SubmittedAt: pageClock(0), ContestID: "c1"},
		{ExternalSubmitID: "s2", ProblemKey: "P1002", Verdict: "wa", SubmittedAt: pageClock(time.Minute)},
		{ExternalSubmitID: "s3", ProblemKey: "P1003", Verdict: "AC", SubmittedAt: pageClock(2 * time.Minute)},
	}
	accepted, err := svc.IngestPluginPage(context.Background(), "user-1", "luogu", records)
	if err != nil {
		t.Fatalf("IngestPluginPage: %v", err)
	}
	if accepted != 3 {
		t.Fatalf("accepted = %d, want 3", accepted)
	}
	if repo.legacyWrites != 0 || repo.statsWrites != 0 || tx.calls != 0 {
		t.Fatalf("legacy=%d stats=%d tx=%d, want 0/0/0（只写事实表、不重算汇总、不新开事务）",
			repo.legacyWrites, repo.statsWrites, tx.calls)
	}
	stored := repo.submissions["LUOGU|s1"]
	if stored.Verdict != "AC" || stored.ProblemKey != "P1001" || stored.Platform != "LUOGU" {
		t.Fatalf("stored submission = %+v, want verdict=AC key=P1001 platform=LUOGU", stored)
	}
	if len(repo.solved) != 2 || len(repo.submissions) != 3 {
		t.Fatalf("rows = %d submissions / %d solved, want 3/2", len(repo.submissions), len(repo.solved))
	}
	if got := repo.solved["LUOGU|P1001"]; !got.FirstACAt.Equal(pageClock(0)) {
		t.Fatalf("first_ac_at = %s, want %s", got.FirstACAt, pageClock(0))
	}

	// 同页重放：行不增长，accepted 归零，写入仍走 Returning 端口。
	replayed, err := svc.IngestPluginPage(context.Background(), "user-1", "luogu", records)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if replayed != 0 {
		t.Fatalf("replayed accepted = %d, want 0", replayed)
	}
	if len(repo.submissions) != 3 || len(repo.solved) != 2 {
		t.Fatalf("replay grew rows to %d/%d", len(repo.submissions), len(repo.solved))
	}
}

// TestIngestPluginPageDedupesSolvedByEarliestAC 覆盖 AC 去重与页内最早 AC 时间。
func TestIngestPluginPageDedupesSolvedByEarliestAC(t *testing.T) {
	svc, repo, _ := newPluginService()
	records := []app.PluginPageRecord{
		{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC", Solved: true, SubmittedAt: pageClock(10 * time.Minute)},
		{ExternalSubmitID: "s2", ProblemKey: "p1001", Verdict: "ac", SubmittedAt: pageClock(5 * time.Minute)},
		{ExternalSubmitID: "s3", ProblemKey: "P1001", Verdict: "WA", SubmittedAt: pageClock(0)},
	}
	if _, err := svc.IngestPluginPage(context.Background(), "user-1", "LUOGU", records); err != nil {
		t.Fatalf("IngestPluginPage: %v", err)
	}
	if repo.solvedWrites != 1 || len(repo.solved) != 1 {
		t.Fatalf("solved writes=%d rows=%d, want 1/1（同题 AC 去重）", repo.solvedWrites, len(repo.solved))
	}
	got := repo.solved["LUOGU|P1001"]
	if !got.FirstACAt.Equal(pageClock(5 * time.Minute)) {
		t.Fatalf("first_ac_at = %s, want earliest AC %s", got.FirstACAt, pageClock(5*time.Minute))
	}
	// QOJ 的数字题号同样走 canonical key（#1000 -> 1000）。
	if _, err := svc.IngestPluginPage(context.Background(), "user-1", "qoj", []app.PluginPageRecord{
		{ExternalSubmitID: "q1", ProblemKey: "#1000", Verdict: "AC", SubmittedAt: pageClock(0)},
	}); err != nil {
		t.Fatalf("qoj page: %v", err)
	}
	if _, ok := repo.solved["QOJ|1000"]; !ok {
		t.Fatalf("QOJ solved keys = %v, want canonical 1000", keysOf(repo.solved))
	}
}

// TestIngestPluginPageRejectsInvalidInputBeforeWrites 覆盖写库前的 fail-closed。
func TestIngestPluginPageRejectsInvalidInputBeforeWrites(t *testing.T) {
	cases := []struct {
		name     string
		userID   string
		platform string
		records  []app.PluginPageRecord
	}{
		{"empty user", "  ", "LUOGU", []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC"}}},
		{"empty external id", "user-1", "LUOGU", []app.PluginPageRecord{{ProblemKey: "P1001", Verdict: "AC"}}},
		{"unknown platform", "user-1", "bogus", []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC"}}},
		{"server platform", "user-1", "codeforces", []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "1-A", Verdict: "AC"}}},
		{"aggregate-only platform", "user-1", "leetcode", []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "two-sum", Verdict: "AC"}}},
		{"invalid problem key", "user-1", "LUOGU", []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "洛谷1001"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, tx := newPluginService()
			if _, err := svc.IngestPluginPage(context.Background(), tc.userID, tc.platform, tc.records); err == nil {
				t.Fatalf("IngestPluginPage must reject %s", tc.name)
			}
			if repo.submissionWrites+repo.solvedWrites+repo.legacyWrites+repo.statsWrites+tx.calls != 0 {
				t.Fatalf("rejected page wrote rows: %+v tx=%d", repo, tx.calls)
			}
		})
	}
}

// TestIngestPluginPageRejectsRepoWithoutReturningPort 覆盖端口缺失时显式失败。
func TestIngestPluginPageRejectsRepoWithoutReturningPort(t *testing.T) {
	svc := app.NewIngestService(legacyOnlyRepo{}, &failTx{}, nil, nil)
	if _, err := svc.IngestPluginPage(context.Background(), "user-1", "LUOGU",
		[]app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC"}}); err == nil {
		t.Fatal("a repo without the Returning port must fail, never silently skip writes")
	}
}

// legacyOnlyRepo implements app.IngestRepo only (the pre-plugin repository shape).
type legacyOnlyRepo struct{}

func (legacyOnlyRepo) InsertSubmission(context.Context, string, app.NewSubmission) error { return nil }
func (legacyOnlyRepo) InsertSolvedProblem(context.Context, string, app.SolvedProblem) error {
	return nil
}
func (legacyOnlyRepo) RecomputeHistoryStats(context.Context, string, string) error { return nil }
func (legacyOnlyRepo) UpsertAggregateStats(context.Context, string, app.AggregateStat) error {
	return nil
}
func (legacyOnlyRepo) UpsertDailyStat(context.Context, string, app.DailyStat) error { return nil }

func keysOf(rows map[string]app.SolvedProblem) []string {
	keys := make([]string, 0, len(rows))
	for key := range rows {
		keys = append(keys, key)
	}
	return keys
}
