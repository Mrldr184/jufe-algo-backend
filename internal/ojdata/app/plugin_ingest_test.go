package app_test

// 插件分页写入的用例级验收（08 §2.9-5）：
//   · 只调 submissions 一张事实表的 Returning 写入，绝不写任何汇总；
//   · accepted 只数真正新增的 submissions（重放 → 0）；
//   · 复用 ingest 归一（verdict / canonical key / platform code）；
//   · solved 去重已移入视图 v_solved_problems（原 AC 去重用例随表删除，见文末注）；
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

	submissionWrites int
	solvedWrites     int // sentinel only: nothing writes solved rows since 00005
	legacyWrites     int
	statsWrites      int
}

func newFakePluginRepo() *fakePluginRepo {
	return &fakePluginRepo{submissions: map[string]app.NewSubmission{}}
}

func (f *fakePluginRepo) InsertSubmission(context.Context, string, app.NewSubmission) error {
	f.legacyWrites++
	return nil
}

func (f *fakePluginRepo) InsertPlatformSnapshot(context.Context, string, app.AggregateStat) error {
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

// TestIngestPluginPageWritesOnlyFactTables 覆盖只写 submissions 事实表 + accepted 计数。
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

	// 同页重放：行不增长，accepted 归零，写入仍走 Returning 端口。
	replayed, err := svc.IngestPluginPage(context.Background(), "user-1", "luogu", records)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if replayed != 0 {
		t.Fatalf("replayed accepted = %d, want 0", replayed)
	}
	if len(repo.submissions) != 3 {
		t.Fatalf("replay grew rows to %d", len(repo.submissions))
	}
}

// solved 去重与 first_ac_at 语义已从写入路径移入视图 v_solved_problems，
// 原 TestIngestPluginPageDedupesSolvedByEarliestAC 随 solved 表删除而失效，
// 由 t5 的视图级用例覆盖（本任务只保证测试编译）。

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
func (legacyOnlyRepo) InsertPlatformSnapshot(context.Context, string, app.AggregateStat) error {
	return nil
}
