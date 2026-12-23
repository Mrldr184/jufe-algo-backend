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

type languageWrite struct {
	platform, externalSubmitID, language string
}

type correctionWrite struct {
	platform, externalSubmitID, verdict, problemName, language string
}

// fakePluginRepo implements both app.IngestRepo (server ingest) and the plugin
// Returning port, recording which write methods the use case actually calls.
// languageWrites mirrors the SQL guards: only old values (”, Others, C++)
// may change, and only when the language actually differs.
type fakePluginRepo struct {
	submissions map[string]app.NewSubmission

	submissionWrites int
	solvedWrites     int // sentinel only: nothing writes solved rows since 00005
	legacyWrites     int
	statsWrites      int
	languageCalls    int
	languageWrites   []languageWrite
	correctionCalls  int
	correctionWrites []correctionWrite
}

type pluginBackfillClock struct{ now time.Time }

func (c pluginBackfillClock) Now() time.Time { return c.now }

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

func (f *fakePluginRepo) UpdatePluginSubmissionLanguage(_ context.Context, _ string, platform, externalSubmitID, language string) error {
	f.languageCalls++
	key := platform + "|" + externalSubmitID
	stored, ok := f.submissions[key]
	if !ok || stored.Language == language {
		return nil
	}
	switch stored.Language {
	case "", "Others", "C++":
	default:
		return nil
	}
	stored.Language = language
	f.submissions[key] = stored
	f.languageWrites = append(f.languageWrites, languageWrite{platform, externalSubmitID, language})
	return nil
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
	return newPluginServiceAt(nil)
}

func newPluginServiceAt(now app.Clock) (*app.IngestService, *fakePluginRepo, *failTx) {
	repo := newFakePluginRepo()
	tx := &failTx{}
	return app.NewIngestService(repo, tx, now, nil), repo, tx
}

// backfillUntil is 2026-12-21 00:00 Asia/Shanghai, the production enablement value.
var backfillUntil = time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)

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
	accepted, err := svc.IngestPluginPage(context.Background(), "user-1", "luogu", records, time.Time{})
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
	replayed, err := svc.IngestPluginPage(context.Background(), "user-1", "luogu", records, time.Time{})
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

// TestIngestPluginPageBackfillsExistingLuoguLanguageInsideWindow covers the bounded
// history backfill: existing LUOGU rows whose language is blank/Others/C++ get only
// language updated, accepted stays 0, other columns stay, and already-corrected
// labels (C++23) cannot be downgraded by an old plugin reporting C++.
func TestIngestPluginPageBackfillsExistingLuoguLanguageInsideWindow(t *testing.T) {
	ctx := context.Background()
	svc, repo, tx := newPluginServiceAt(pluginBackfillClock{now: backfillUntil.Add(-time.Hour)})
	initial := []app.PluginPageRecord{
		{ExternalSubmitID: "s1", ProblemKey: "P1001", ProblemName: "A+B", Verdict: "ac", Language: "Others", ContestID: "c1", SubmittedAt: pageClock(0)},
		{ExternalSubmitID: "s2", ProblemKey: "P1002", ProblemName: "Old", Verdict: "wa", Language: "C++", ContestID: "c2", SubmittedAt: pageClock(time.Minute)},
		{ExternalSubmitID: "s3", ProblemKey: "P1003", ProblemName: "Same", Verdict: "AC", Language: "Python 3", ContestID: "c3", SubmittedAt: pageClock(2 * time.Minute)},
		{ExternalSubmitID: "s4", ProblemKey: "P1004", ProblemName: "New Label", Verdict: "AC", Language: "C++23", ContestID: "c4", SubmittedAt: pageClock(3 * time.Minute)},
		{ExternalSubmitID: "s5", ProblemKey: "P1005", ProblemName: "Blank", Verdict: "AC", Language: "", ContestID: "c5", SubmittedAt: pageClock(4 * time.Minute)},
	}
	if accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", initial, backfillUntil); err != nil || accepted != 5 {
		t.Fatalf("initial ingest accepted=%d err=%v, want 5/nil", accepted, err)
	}
	if repo.languageCalls != 0 || len(repo.languageWrites) != 0 {
		t.Fatalf("fresh inserts must not call language update: calls=%d writes=%v", repo.languageCalls, repo.languageWrites)
	}
	resync := []app.PluginPageRecord{
		{ExternalSubmitID: "s1", ProblemKey: "P1001", ProblemName: "Changed", Verdict: "wa", Language: "C++17", ContestID: "c9", SubmittedAt: pageClock(10 * time.Minute)},
		{ExternalSubmitID: "s2", ProblemKey: "P1002", ProblemName: "Changed", Verdict: "AC", Language: "C++23", ContestID: "c9", SubmittedAt: pageClock(11 * time.Minute)},
		{ExternalSubmitID: "s3", ProblemKey: "P1003", ProblemName: "Changed", Verdict: "WA", Language: "Python 3", ContestID: "c9", SubmittedAt: pageClock(12 * time.Minute)},
		{ExternalSubmitID: "s4", ProblemKey: "P1004", ProblemName: "Old Plugin", Verdict: "WA", Language: "C++", ContestID: "c9", SubmittedAt: pageClock(13 * time.Minute)},
		{ExternalSubmitID: "s5", ProblemKey: "P1005", ProblemName: "Changed", Verdict: "WA", Language: "C++20", ContestID: "c9", SubmittedAt: pageClock(14 * time.Minute)},
	}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", resync, backfillUntil)
	if err != nil {
		t.Fatalf("resync: %v", err)
	}
	if accepted != 0 {
		t.Fatalf("resync accepted = %d, want 0 (conflicts never count)", accepted)
	}
	if len(repo.submissions) != 5 {
		t.Fatalf("rows = %d, want 5", len(repo.submissions))
	}
	s1 := repo.submissions["LUOGU|s1"]
	if s1.Language != "C++17" {
		t.Fatalf("s1 language = %q, want C++17 (Others backfilled)", s1.Language)
	}
	if s1.Verdict != "AC" || s1.ProblemName != "A+B" || s1.ContestID != "c1" || !s1.SubmittedAt.Equal(pageClock(0)) {
		t.Fatalf("s1 non-language fields changed: %+v", s1)
	}
	s2 := repo.submissions["LUOGU|s2"]
	if s2.Language != "C++23" {
		t.Fatalf("s2 language = %q, want C++23 (legacy C++ corrected)", s2.Language)
	}
	if s2.Verdict != "WRONG_ANSWER" || s2.ProblemName != "Old" || s2.ContestID != "c2" || !s2.SubmittedAt.Equal(pageClock(time.Minute)) {
		t.Fatalf("s2 non-language fields changed: %+v", s2)
	}
	s3 := repo.submissions["LUOGU|s3"]
	if s3.Language != "Python 3" || s3.Verdict != "AC" || s3.ProblemName != "Same" {
		t.Fatalf("s3 = %+v, want unchanged (same language no-op)", s3)
	}
	// s4：旧版插件仍把 34 上报为 C++，绝不能把已回填的 C++23 降级覆盖回 C++。
	s4 := repo.submissions["LUOGU|s4"]
	if s4.Language != "C++23" || s4.Verdict != "AC" || s4.ProblemName != "New Label" ||
		s4.ContestID != "c4" || !s4.SubmittedAt.Equal(pageClock(3*time.Minute)) {
		t.Fatalf("s4 = %+v, want C++23 preserved (old-value guard blocks downgrade)", s4)
	}
	// s5：既有空值属于可回填旧值，应被纠正为 C++20，其它字段不变。
	s5 := repo.submissions["LUOGU|s5"]
	if s5.Language != "C++20" || s5.Verdict != "AC" || s5.ProblemName != "Blank" ||
		s5.ContestID != "c5" || !s5.SubmittedAt.Equal(pageClock(4*time.Minute)) {
		t.Fatalf("s5 = %+v, want language C++20 and other fields preserved", s5)
	}
	wantWrites := []languageWrite{{"LUOGU", "s1", "C++17"}, {"LUOGU", "s2", "C++23"}, {"LUOGU", "s5", "C++20"}}
	if len(repo.languageWrites) != 3 || repo.languageWrites[0] != wantWrites[0] ||
		repo.languageWrites[1] != wantWrites[1] || repo.languageWrites[2] != wantWrites[2] {
		t.Fatalf("language writes = %+v, want %+v (same-value/old-value guard no-op)", repo.languageWrites, wantWrites)
	}
	if repo.legacyWrites != 0 || repo.statsWrites != 0 || tx.calls != 0 {
		t.Fatalf("legacy=%d stats=%d tx=%d, want 0/0/0", repo.legacyWrites, repo.statsWrites, tx.calls)
	}
}

// TestIngestPluginPageNewRowsKeepReportedLanguageInsideWindow proves newly inserted
// rows carry the reported language and never call the update path (accepted=1 each).
func TestIngestPluginPageNewRowsKeepReportedLanguageInsideWindow(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginServiceAt(pluginBackfillClock{now: backfillUntil.Add(-time.Hour)})
	records := []app.PluginPageRecord{
		{ExternalSubmitID: "n1", ProblemKey: "P2001", Verdict: "AC", Language: "C++20", SubmittedAt: pageClock(0)},
		{ExternalSubmitID: "n2", ProblemKey: "P2002", Verdict: "WA", Language: "Python 3", SubmittedAt: pageClock(time.Minute)},
	}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", records, backfillUntil)
	if err != nil || accepted != 2 {
		t.Fatalf("accepted=%d err=%v, want 2/nil", accepted, err)
	}
	if repo.languageCalls != 0 || len(repo.languageWrites) != 0 {
		t.Fatalf("inserted rows must not update: calls=%d writes=%v", repo.languageCalls, repo.languageWrites)
	}
	if repo.submissions["LUOGU|n1"].Language != "C++20" || repo.submissions["LUOGU|n2"].Language != "Python 3" {
		t.Fatalf("stored languages = %q/%q", repo.submissions["LUOGU|n1"].Language, repo.submissions["LUOGU|n2"].Language)
	}
}

// TestIngestPluginPageSkipsBackfillOutsideWindow covers unconfigured, expired and the
// exclusive boundary now==until: existing rows stay untouched.
func TestIngestPluginPageSkipsBackfillOutsideWindow(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		now   time.Time
		until time.Time
	}{
		{"unconfigured", backfillUntil.Add(-time.Hour), time.Time{}},
		{"boundary now==until", backfillUntil, backfillUntil},
		{"expired", backfillUntil.Add(time.Second), backfillUntil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, repo, _ := newPluginServiceAt(pluginBackfillClock{now: tc.now})
			initial := []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC", Language: "Others", SubmittedAt: pageClock(0)}}
			if _, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", initial, time.Time{}); err != nil {
				t.Fatalf("seed: %v", err)
			}
			resync := []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC", Language: "C++17", SubmittedAt: pageClock(0)}}
			accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", resync, tc.until)
			if err != nil {
				t.Fatalf("resync: %v", err)
			}
			if accepted != 0 {
				t.Fatalf("accepted = %d, want 0", accepted)
			}
			if got := repo.submissions["LUOGU|s1"]; got.Language != "Others" {
				t.Fatalf("language = %q, want Others (no backfill outside window)", got.Language)
			}
			if repo.languageCalls != 0 {
				t.Fatalf("language update calls = %d, want 0", repo.languageCalls)
			}
		})
	}
}

// TestIngestPluginPageSkipsBackfillForNonLuogu proves QOJ conflicts never change.
func TestIngestPluginPageSkipsBackfillForNonLuogu(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginServiceAt(pluginBackfillClock{now: backfillUntil.Add(-time.Hour)})
	initial := []app.PluginPageRecord{{ExternalSubmitID: "q1", ProblemKey: "1000", ProblemName: "QOJ Problem", Verdict: "AC", Language: "Others", SubmittedAt: pageClock(0)}}
	if accepted, err := svc.IngestPluginPage(ctx, "user-1", "QOJ", initial, time.Time{}); err != nil || accepted != 1 {
		t.Fatalf("seed accepted=%d err=%v, want 1/nil", accepted, err)
	}
	resync := []app.PluginPageRecord{{ExternalSubmitID: "q1", ProblemKey: "1000", ProblemName: "Changed", Verdict: "AC", Language: "C++17", SubmittedAt: pageClock(0)}}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "QOJ", resync, backfillUntil)
	if err != nil {
		t.Fatalf("resync: %v", err)
	}
	if accepted != 0 {
		t.Fatalf("accepted = %d, want 0", accepted)
	}
	stored := repo.submissions["QOJ|q1"]
	if stored.Language != "Others" || stored.ProblemName != "QOJ Problem" {
		t.Fatalf("QOJ row changed: %+v", stored)
	}
	if repo.languageCalls != 0 {
		t.Fatalf("language update calls = %d, want 0", repo.languageCalls)
	}
}

// TestIngestPluginPageSkipsBackfillForBlankOrOthersLanguage proves blank / legacy
// "Others" reports never clobber a stored language.
func TestIngestPluginPageSkipsBackfillForBlankOrOthersLanguage(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginServiceAt(pluginBackfillClock{now: backfillUntil.Add(-time.Hour)})
	initial := []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC", Language: "C++17", SubmittedAt: pageClock(0)}}
	if _, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", initial, time.Time{}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for _, reported := range []string{"", "   ", "Others", "others"} {
		resync := []app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC", Language: reported, SubmittedAt: pageClock(0)}}
		accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", resync, backfillUntil)
		if err != nil {
			t.Fatalf("reported %q: %v", reported, err)
		}
		if accepted != 0 {
			t.Fatalf("reported %q accepted = %d, want 0", reported, accepted)
		}
		if got := repo.submissions["LUOGU|s1"]; got.Language != "C++17" {
			t.Fatalf("reported %q overwrote stored language to %q", reported, got.Language)
		}
	}
	if repo.languageCalls != 0 {
		t.Fatalf("language update calls = %d, want 0", repo.languageCalls)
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
			if _, err := svc.IngestPluginPage(context.Background(), tc.userID, tc.platform, tc.records, backfillUntil); err == nil {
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
			accepted, err := svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.initial}, time.Time{})
			if err != nil || accepted != 1 {
				t.Fatalf("seed accepted=%d err=%v, want 1/nil", accepted, err)
			}
			key := strings.ToUpper(tc.platform)
			seed := repo.submissions[key+"|"+tc.initial.ExternalSubmitID]
			if seed.Verdict != "UNKNOWN" {
				t.Fatalf("seed verdict = %q, want UNKNOWN", seed.Verdict)
			}
			accepted, err = svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.resync}, time.Time{})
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
			accepted, err = svc.IngestPluginPage(ctx, "user-1", tc.platform, []app.PluginPageRecord{tc.resync}, time.Time{})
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
	if accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", seed, time.Time{}); err != nil || accepted != 3 {
		t.Fatalf("seed accepted=%d err=%v, want 3/nil", accepted, err)
	}
	resync := []app.PluginPageRecord{
		{ExternalSubmitID: "ac", ProblemKey: "P1", ProblemName: "Changed", Verdict: "WA", Language: "Python 3", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
		{ExternalSubmitID: "wa", ProblemKey: "P2", ProblemName: "Changed", Verdict: "AC", Language: "Python 3", ContestID: "c9", SubmittedAt: pageClock(time.Hour)},
		{ExternalSubmitID: "pending", ProblemKey: "P3", ProblemName: "Still Judging", Verdict: "Judging", Language: "Go", SubmittedAt: pageClock(time.Hour)},
	}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "LUOGU", resync, time.Time{})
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
	if accepted, err := svc.IngestPluginPage(ctx, "user-1", "QOJ", seed, time.Time{}); err != nil || accepted != 1 {
		t.Fatalf("seed accepted=%d err=%v, want 1/nil", accepted, err)
	}
	resync := []app.PluginPageRecord{{
		ExternalSubmitID: "q1", ProblemKey: "2000", ProblemName: "Changed Name", Verdict: "AC",
		Language: "PyPy3", ContestID: "c9", SubmittedAt: pageClock(time.Hour),
	}}
	accepted, err := svc.IngestPluginPage(ctx, "user-1", "QOJ", resync, time.Time{})
	if err != nil || accepted != 0 {
		t.Fatalf("resync accepted=%d err=%v, want 0/nil", accepted, err)
	}
	got := repo.submissions["QOJ|q1"]
	if got.Verdict != "AC" || got.ProblemName != "Original Name" || got.Language != "C++17" || got.ProblemKey != "1000" || got.ContestID != "c7" {
		t.Fatalf("corrected row = %+v, want verdict=AC with existing name/language/key/contest preserved", got)
	}
}

// TestIngestPluginPageRejectsServerPlatformsStill 确认 AtCoder 改为插件平台后，CF/力扣等
// 非插件平台仍在写库前拒绝；AtCoder 本身允许写入插件页。
func TestIngestPluginPageAcceptsAtCoderAndRejectsOtherServerPlatforms(t *testing.T) {
	ctx := context.Background()
	svc, repo, _ := newPluginService()
	if accepted, err := svc.IngestPluginPage(ctx, "user-1", "atcoder", []app.PluginPageRecord{{
		ExternalSubmitID: "9001", ProblemKey: "abc372_c", Verdict: "AC", SubmittedAt: pageClock(0),
	}}, time.Time{}); err != nil || accepted != 1 {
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
		}}, time.Time{}); err == nil {
			t.Fatalf("platform %s must still be rejected by plugin ingest", spec.Code)
		}
	}
}

// TestIngestPluginPageRejectsRepoWithoutReturningPort 覆盖端口缺失时显式失败。
func TestIngestPluginPageRejectsRepoWithoutReturningPort(t *testing.T) {
	svc := app.NewIngestService(legacyOnlyRepo{}, &failTx{}, nil, nil)
	if _, err := svc.IngestPluginPage(context.Background(), "user-1", "LUOGU",
		[]app.PluginPageRecord{{ExternalSubmitID: "s1", ProblemKey: "P1001", Verdict: "AC"}}, backfillUntil); err == nil {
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
			}}, time.Time{})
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
