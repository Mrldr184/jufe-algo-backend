package app_test

// 插件分页写入的用例级验收（《数据从哪里来》）：
//   · 只调 submissions 一张事实表的 Returning 写入，绝不写任何汇总；
//   · accepted 只数真正新增的 submissions（重放 → 0）；
//   · 复用 ingest 归一（verdict / canonical key / platform code）；
//   · solved 去重已移入视图 v_solved_problems（原 AC 去重用例随表删除，见文末注）；
//   · 空 user id / 空 external id / 非插件平台在写库前拒绝；
//   · 不新开事务（ambient tx 由调用方负责）。

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojdata/app"
)

type correctionWrite struct {
	platform, externalSubmitID, verdict, problemName, language string
}

// fakePluginRepo implements both app.IngestRepo (server ingest) and the plugin
// Returning port, recording which write methods the use case actually calls.
type fakePluginRepo struct {
	submissions map[string]app.NewSubmission

	submissionWrites int
	solvedWrites     int // sentinel only: nothing writes solved rows since 00005
	legacyWrites     int
	statsWrites      int
	correctionCalls  int
	correctionWrites []correctionWrite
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

// CorrectPluginSubmission mirrors the SQL guards: only an existing UNKNOWN row is
// changed to a terminal verdict, blank problem_name/language may be filled, and
// every other stored field stays untouched.
func (f *fakePluginRepo) CorrectPluginSubmission(_ context.Context, _ string, sub app.NewSubmission) error {
	f.correctionCalls++
	key := sub.Platform + "|" + sub.ExternalSubmitID
	stored, ok := f.submissions[key]
	if !ok || stored.Verdict != "UNKNOWN" || sub.Verdict == "" || sub.Verdict == "UNKNOWN" {
		return nil
	}
	stored.Verdict = sub.Verdict
	if stored.ProblemName == "" && sub.ProblemName != "" {
		stored.ProblemName = sub.ProblemName
	}
	if stored.Language == "" && sub.Language != "" {
		stored.Language = sub.Language
	}
	f.submissions[key] = stored
	f.correctionWrites = append(f.correctionWrites, correctionWrite{
		platform: sub.Platform, externalSubmitID: sub.ExternalSubmitID, verdict: sub.Verdict,
		problemName: sub.ProblemName, language: sub.Language,
	})
	return nil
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

// TestIngestPluginPageInsertsNewRowsWithReportedLanguage covers 新提交按上报语言插入并计入 accepted。
func TestIngestPluginPageInsertsNewRowsWithReportedLanguage(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginService()
	records := []app.PluginPageRecord{
		{ExternalSubmitID: "n1", ProblemKey: "P2001", ProblemName: "A+B", Verdict: "AC", Language: "C++20", ContestID: "c1", SubmittedAt: pageClock(0)},
		{ExternalSubmitID: "n2", ProblemKey: "P2002", Verdict: "WA", Language: "Python 3", SubmittedAt: pageClock(time.Minute)},
	}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", records)
	if err != nil || accepted != 2 {
		t.Fatalf("accepted=%d err=%v, want 2/nil", accepted, err)
	}
	if got := repo.submissions["LUOGU|n1"]; got.Language != "C++20" {
		t.Fatalf("n1 language = %q, want C++20", got.Language)
	}
	if got := repo.submissions["LUOGU|n2"]; got.Language != "Python 3" {
		t.Fatalf("n2 language = %q, want Python 3", got.Language)
	}
}

// TestIngestPluginPagePreservesTerminalRowsOnResync covers 已终态行不被重同步改写：
// 即使旧 language 为空白/Others/C++，插件再次上报不同显式语言、判题与题名，
// 既有事实全部保持不变且 accepted=0。
func TestIngestPluginPagePreservesTerminalRowsOnResync(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginService()
	seed := []app.PluginPageRecord{
		{ExternalSubmitID: "blank", ProblemKey: "P1001", ProblemName: "Blank Language", Verdict: "AC", Language: "", ContestID: "c1", SubmittedAt: pageClock(0)},
		{ExternalSubmitID: "others", ProblemKey: "P1002", ProblemName: "Legacy Others", Verdict: "AC", Language: "Others", ContestID: "c2", SubmittedAt: pageClock(time.Minute)},
		{ExternalSubmitID: "cpp", ProblemKey: "P1003", ProblemName: "Legacy C++", Verdict: "WA", Language: "C++", ContestID: "c3", SubmittedAt: pageClock(2 * time.Minute)},
	}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", seed)
	if err != nil || accepted != 3 {
		t.Fatalf("seed accepted=%d err=%v, want 3/nil", accepted, err)
	}
	before := map[string]app.NewSubmission{}
	for _, record := range seed {
		key := "LUOGU|" + record.ExternalSubmitID
		before[key] = repo.submissions[key]
	}
	resync := []app.PluginPageRecord{
		{ExternalSubmitID: "blank", ProblemKey: "P9991", ProblemName: "Changed Blank", Verdict: "WA", Language: "C++23", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
		{ExternalSubmitID: "others", ProblemKey: "P9992", ProblemName: "Changed Others", Verdict: "WA", Language: "Python 3", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
		{ExternalSubmitID: "cpp", ProblemKey: "P9993", ProblemName: "Changed Cpp", Verdict: "AC", Language: "Rust", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
	}
	accepted, err = svc.IngestPluginPage(ctx, "user-1", "LUOGU", resync)
	if err != nil || accepted != 0 {
		t.Fatalf("resync accepted=%d err=%v, want 0/nil", accepted, err)
	}
	if len(repo.submissions) != len(seed) {
		t.Fatalf("rows = %d, want %d", len(repo.submissions), len(seed))
	}
	for _, record := range resync {
		key := "LUOGU|" + record.ExternalSubmitID
		if got := repo.submissions[key]; got != before[key] {
			t.Fatalf("%s changed on terminal resync: got=%+v want=%+v", key, got, before[key])
		}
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
// TestIngestPluginPageCorrectsUnknownToTerminal covers 插件重同步 UNKNOWN→终态：
// 首次落 UNKNOWN（评测中/未识别）之后重同步读到 AC 必须改正，accepted 仍只数新插入，
// 空题名/语言补空而其它既有事实保持不变；LUOGU/QOJ/ATCODER 均走同一规则、重放幂等。
func TestIngestPluginPageCorrectsUnknownToTerminal(t *testing.T) {
	cases := []struct {
		name     string
		platform string
		initial  app.PluginPageRecord
		resync   app.PluginPageRecord
	}{
		{
			name: "luogu judging to AC", platform: "LUOGU",
			initial: app.PluginPageRecord{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "评测中", SubmittedAt: pageClock(0)},
			resync:  app.PluginPageRecord{ExternalSubmitID: "s1", ProblemKey: "P9999", ProblemName: "A+B", Verdict: "AC", Language: "C++17", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
		},
		{
			name: "qoj unknown to AC", platform: "QOJ",
			initial: app.PluginPageRecord{ExternalSubmitID: "q1", ProblemKey: "1000", Verdict: "Judging", SubmittedAt: pageClock(0)},
			resync:  app.PluginPageRecord{ExternalSubmitID: "q1", ProblemKey: "2000", ProblemName: "QOJ Problem", Verdict: "AC", Language: "PyPy3", ContestID: "c8", SubmittedAt: pageClock(time.Hour)},
		},
		{
			name: "atcoder unknown to WA", platform: "ATCODER",
			initial: app.PluginPageRecord{ExternalSubmitID: "a1", ProblemKey: "abc372_c", Verdict: "Judging", SubmittedAt: pageClock(0)},
			resync:  app.PluginPageRecord{ExternalSubmitID: "a1", ProblemKey: "abc999_z", ProblemName: "ABC372 C", Verdict: "WA", Language: "Rust", ContestID: "abc372", SubmittedAt: pageClock(time.Hour)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			svc, repo, _ := newPluginService()
			accepted, err := svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.initial})
			if err != nil || accepted != 1 {
				t.Fatalf("seed accepted=%d err=%v, want 1/nil", accepted, err)
			}
			key := strings.ToUpper(tc.platform)
			seed := repo.submissions[key+"|"+tc.initial.ExternalSubmitID]
			if seed.Verdict != "UNKNOWN" {
				t.Fatalf("seed verdict = %q, want UNKNOWN", seed.Verdict)
			}
			accepted, err = svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.resync})
			if err != nil {
				t.Fatalf("resync: %v", err)
			}
			if accepted != 0 {
				t.Fatalf("resync accepted = %d, want 0 (correction is not a new insert)", accepted)
			}
			if len(repo.submissions) != 1 {
				t.Fatalf("rows = %d, want 1", len(repo.submissions))
			}
			got := repo.submissions[key+"|"+tc.initial.ExternalSubmitID]
			wantVerdict := map[string]string{"LUOGU": "AC", "QOJ": "AC", "ATCODER": "WRONG_ANSWER"}[key]
			if got.Verdict != wantVerdict {
				t.Fatalf("corrected verdict = %q, want %q", got.Verdict, wantVerdict)
			}
			if got.ProblemName != tc.resync.ProblemName || got.Language != tc.resync.Language {
				t.Fatalf("blank fields not filled: name=%q language=%q", got.ProblemName, got.Language)
			}
			if got.ProblemKey != seed.ProblemKey || got.ContestID != seed.ContestID || !got.SubmittedAt.Equal(seed.SubmittedAt) {
				t.Fatalf("correction changed first-write facts: got=%+v seed=%+v", got, seed)
			}
			if len(repo.correctionWrites) != 1 {
				t.Fatalf("correction writes = %v, want exactly one", repo.correctionWrites)
			}
			// 重放同一终态页：仍不计数、不再改写。
			accepted, err = svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.resync})
			if err != nil || accepted != 0 {
				t.Fatalf("replay accepted=%d err=%v, want 0/nil", accepted, err)
			}
			if after := repo.submissions[key+"|"+tc.initial.ExternalSubmitID]; after != got {
				t.Fatalf("replay changed corrected row: before=%+v after=%+v", got, after)
			}
			if len(repo.correctionWrites) != 1 {
				t.Fatalf("replay rewrote correction: %v", repo.correctionWrites)
			}
		})
	}
}

// TestIngestPluginPageNeverOverwritesTerminalVerdict covers 终态不被覆盖：已 AC / WA 的
// 行即使重同步上报其它终态或评测中（UNKNOWN）也保持原 verdict；UNKNOWN→UNKNOWN 不补空。
func TestIngestPluginPageNeverOverwritesTerminalVerdict(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginService()
	seed := []app.PluginPageRecord{
		{ExternalSubmitID: "ac", ProblemKey: "P1", ProblemName: "AC", Verdict: "AC", Language: "C++17", ContestID: "c1", SubmittedAt: pageClock(0)},
		{ExternalSubmitID: "wa", ProblemKey: "P2", ProblemName: "WA", Verdict: "WA", Language: "C++17", ContestID: "c2", SubmittedAt: pageClock(time.Minute)},
		{ExternalSubmitID: "pending", ProblemKey: "P3", Verdict: "Judging", SubmittedAt: pageClock(2 * time.Minute)},
	}
	if accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", seed); err != nil || accepted != 3 {
		t.Fatalf("seed accepted=%d err=%v, want 3/nil", accepted, err)
	}
	resync := []app.PluginPageRecord{
		{ExternalSubmitID: "ac", ProblemKey: "P1", ProblemName: "Changed", Verdict: "WA", Language: "Python 3", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
		{ExternalSubmitID: "wa", ProblemKey: "P2", ProblemName: "Changed", Verdict: "AC", Language: "Python 3", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
		{ExternalSubmitID: "pending", ProblemKey: "P3", ProblemName: "Still Judging", Verdict: "Judging", Language: "Go", SubmittedAt: pageClock(time.Hour)},
	}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", resync)
	if err != nil || accepted != 0 {
		t.Fatalf("resync accepted=%d err=%v, want 0/nil", accepted, err)
	}
	if got := repo.submissions["LUOGU|ac"]; got.Verdict != "AC" || got.ProblemName != "AC" || got.Language != "C++17" || got.ContestID != "c1" {
		t.Fatalf("AC row was overwritten: %+v", got)
	}
	if got := repo.submissions["LUOGU|wa"]; got.Verdict != "WRONG_ANSWER" || got.ProblemName != "WA" || got.ContestID != "c2" {
		t.Fatalf("WA row was overwritten: %+v", got)
	}
	if got := repo.submissions["LUOGU|pending"]; got.Verdict != "UNKNOWN" || got.ProblemName != "" || got.Language != "" {
		t.Fatalf("UNKNOWN row changed without terminal verdict: %+v", got)
	}
	if len(repo.correctionWrites) != 0 {
		t.Fatalf("correction writes = %+v, want none (guards block terminal overwrite and UNKNOWN→UNKNOWN)", repo.correctionWrites)
	}
}

// TestIngestPluginPageCorrectionKeepsNonEmptyFacts covers 补空只填空值：既有题名/语言
// 非空时 UNKNOWN→AC 只改 verdict，不覆盖既有字段，也不改其它事实。
func TestIngestPluginPageCorrectionKeepsNonEmptyFacts(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginService()
	seed := []app.PluginPageRecord{{
		ExternalSubmitID: "q1", ProblemKey: "1000", ProblemName: "Original Name", Verdict: "Judging",
		Language: "C++17", ContestID: "c7", SubmittedAt: pageClock(0),
	}}
	if accepted, err := svc.IngestPluginPage(ctx, "user-1", "QOJ", seed); err != nil || accepted != 1 {
		t.Fatalf("seed accepted=%d err=%v, want 1/nil", accepted, err)
	}
	resync := []app.PluginPageRecord{{
		ExternalSubmitID: "q1", ProblemKey: "2000", ProblemName: "Changed Name", Verdict: "AC",
		Language: "PyPy3", ContestID: "c9", SubmittedAt: pageClock(time.Hour),
	}}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "QOJ", resync)
	if err != nil || accepted != 0 {
		t.Fatalf("resync accepted=%d err=%v, want 0/nil", accepted, err)
	}
	got := repo.submissions["QOJ|q1"]
	if got.Verdict != "AC" || got.ProblemName != "Original Name" || got.Language != "C++17" || got.ProblemKey != "1000" || got.ContestID != "c7" {
		t.Fatalf("corrected row = %+v, want verdict=AC with existing name/language/key/contest preserved", got)
	}
}

// TestIngestPluginPageCorrectionFillsOnlyBlankFields covers 原 UNKNOWN 行收到终态时，
// problem_name 与 language 各自只在原值为空时补全：另一列非空保持不变，判题改正，
// accepted=0，其它既有事实与重放结果不变。
func TestIngestPluginPageCorrectionFillsOnlyBlankFields(t *testing.T) {
	cases := []struct {
		name            string
		platform        string
		initial         app.PluginPageRecord
		resync          app.PluginPageRecord
		wantProblemName string
		wantLanguage    string
	}{
		{
			name: "blank language filled, problem name kept", platform: "LUOGU",
			initial:         app.PluginPageRecord{ExternalSubmitID: "s1", ProblemKey: "P1001", ProblemName: "Original Name", Verdict: "评测中", ContestID: "c1", SubmittedAt: pageClock(0)},
			resync:          app.PluginPageRecord{ExternalSubmitID: "s1", ProblemKey: "P9001", ProblemName: "Changed Name", Verdict: "AC", Language: "C++17", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
			wantProblemName: "Original Name", wantLanguage: "C++17",
		},
		{
			name: "blank problem name filled, language kept", platform: "QOJ",
			initial:         app.PluginPageRecord{ExternalSubmitID: "q1", ProblemKey: "1000", Verdict: "Judging", Language: "Python 3", ContestID: "c2", SubmittedAt: pageClock(2 * time.Minute)},
			resync:          app.PluginPageRecord{ExternalSubmitID: "q1", ProblemKey: "2000", ProblemName: "QOJ Problem", Verdict: "WA", Language: "PyPy3", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
			wantProblemName: "QOJ Problem", wantLanguage: "Python 3",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			svc, repo, _ := newPluginService()
			accepted, err := svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.initial})
			if err != nil || accepted != 1 {
				t.Fatalf("seed accepted=%d err=%v, want 1/nil", accepted, err)
			}
			key := strings.ToUpper(tc.platform) + "|" + tc.initial.ExternalSubmitID
			seed := repo.submissions[key]
			if seed.Verdict != "UNKNOWN" {
				t.Fatalf("seed verdict = %q, want UNKNOWN", seed.Verdict)
			}
			accepted, err = svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.resync})
			if err != nil || accepted != 0 {
				t.Fatalf("resync accepted=%d err=%v, want 0/nil", accepted, err)
			}
			got := repo.submissions[key]
			wantVerdict := map[string]string{"AC": "AC", "WA": "WRONG_ANSWER"}[tc.resync.Verdict]
			if got.Verdict != wantVerdict {
				t.Fatalf("verdict = %q, want %q", got.Verdict, wantVerdict)
			}
			if got.ProblemName != tc.wantProblemName || got.Language != tc.wantLanguage {
				t.Fatalf("problem_name/language = %q/%q, want %q/%q", got.ProblemName, got.Language, tc.wantProblemName, tc.wantLanguage)
			}
			if got.ProblemKey != seed.ProblemKey || got.ContestID != seed.ContestID || !got.SubmittedAt.Equal(seed.SubmittedAt) {
				t.Fatalf("correction changed first-write facts: got=%+v seed=%+v", got, seed)
			}
			replayed, err := svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.resync})
			if err != nil || replayed != 0 {
				t.Fatalf("replay accepted=%d err=%v, want 0/nil", replayed, err)
			}
			if after := repo.submissions[key]; after != got {
				t.Fatalf("replay changed corrected row: before=%+v after=%+v", got, after)
			}
		})
	}
}

// TestIngestPluginPageRejectsServerPlatformsStill 确认 AtCoder 改为插件平台后，CF/力扣等
// 非插件平台仍在写库前拒绝；AtCoder 本身允许写入插件页。
func TestIngestPluginPageAcceptsAtCoderAndRejectsOtherServerPlatforms(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginService()
	if accepted, err := svc.IngestPluginPage(ctx, "user-1", "atcoder", []app.PluginPageRecord{{
		ExternalSubmitID: "9001", ProblemKey: "abc372_c", Verdict: "AC", SubmittedAt: pageClock(0),
	}}); err != nil || accepted != 1 {
		t.Fatalf("atcoder accepted=%d err=%v, want 1/nil", accepted, err)
	}
	if got := repo.submissions["ATCODER|9001"]; got.Platform != "ATCODER" || got.ProblemKey != "abc372_c" || got.Verdict != "AC" {
		t.Fatalf("atcoder stored = %+v", got)
	}
	for _, spec := range ojcatalog.All() {
		if spec.Channel == ojcatalog.ChannelPlugin {
			continue
		}
		if _, err := svc.IngestPluginPage(ctx, "user-1", spec.Code, []app.PluginPageRecord{{
			ExternalSubmitID: "x", ProblemKey: "1", Verdict: "AC", SubmittedAt: pageClock(0),
		}}); err == nil {
			t.Fatalf("platform %s must still be rejected by plugin ingest", spec.Code)
		}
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

// TestIngestPluginPageFollowsCatalogChannel drives plugin ingest from the catalogue:
// ChannelPlugin platforms are accepted and normalized to their catalogue code; every
// other platform is rejected before any write. A channel change in ojcatalog changes
// both the expectation and the outcome without a separate business allowlist.
func TestIngestPluginPageFollowsCatalogChannel(t *testing.T) {
	ctx := context.Background()
	for _, spec := range ojcatalog.All() {
		t.Run(spec.Code, func(t *testing.T) {
			svc, repo, _ := newPluginService()
			accepted, err := svc.IngestPluginPage(ctx, "user-1", string(spec.Legacy), []app.PluginPageRecord{{
				ExternalSubmitID: "catalog-1", ProblemKey: "#1001", Verdict: "AC", SubmittedAt: pageClock(0),
			}})
			want := spec.Channel == ojcatalog.ChannelPlugin
			if want {
				if err != nil || accepted != 1 {
					t.Fatalf("%s accepted=%d err=%v, want 1/nil", spec.Code, accepted, err)
				}
				got, ok := repo.submissions[spec.Code+"|catalog-1"]
				if !ok || got.Platform != spec.Code {
					t.Fatalf("%s stored submissions = %+v", spec.Code, repo.submissions)
				}
				return
			}
			if err == nil {
				t.Fatalf("%s must be rejected because its catalogue channel is %s", spec.Code, spec.Channel)
			}
			if repo.submissionWrites != 0 || len(repo.submissions) != 0 {
				t.Fatalf("%s rejected but wrote %d submissions", spec.Code, repo.submissionWrites)
			}
		})
	}
}
