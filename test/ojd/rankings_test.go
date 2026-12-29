package ojd_test

// W3 第二批 —— rankings 的 keyset 语义（《统计怎么算》、ADR-012）。
//
// 用 fake RankingRepo：断言的是服务端的**分页契约**（同 cursor 结果稳定、跨页拼接
// 等于全量顺序、游标钉住快照、快照被清理后 400），与快照生成实现无关。

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
)

// fakeSnapshot is one snapshot plus its pre-ordered entries.
type fakeSnapshot struct {
	snapshot *app.Snapshot
	entries  []app.RankingRow
}

// fakeRankingRepo serves several fixed snapshots and records which one the
// service actually read (a cursor must never fall back to the newest one).
type fakeRankingRepo struct {
	snapshots map[string]*fakeSnapshot
	latestID  string

	listedSnapshot string
	requests       int

	entrySnapshot string
	entryUserID   string
}

func (f *fakeRankingRepo) RankGlobal(ctx context.Context, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	return nil, nil
}
func (f *fakeRankingRepo) RankClass(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	return nil, nil
}
func (f *fakeRankingRepo) RankTeam(ctx context.Context, scopeID, period string, weekStart, now time.Time) ([]app.RankSourceRow, error) {
	return nil, nil
}
func (f *fakeRankingRepo) ListActiveClassIDs(ctx context.Context) ([]string, error) { return nil, nil }
func (f *fakeRankingRepo) ListActiveTeamIDs(ctx context.Context) ([]string, error)  { return nil, nil }
func (f *fakeRankingRepo) DeleteExpiredSnapshotsForScope(ctx context.Context, scopeType, scopeID, period string, now time.Time) error {
	return nil
}
func (f *fakeRankingRepo) InsertSnapshot(ctx context.Context, snapshot app.Snapshot) error {
	return nil
}
func (f *fakeRankingRepo) InsertRankingEntry(ctx context.Context, entry app.SnapshotEntry) error {
	return nil
}
func (f *fakeRankingRepo) GetLatestSnapshot(ctx context.Context, scopeType, scopeID, period string, now time.Time) (*app.Snapshot, error) {
	if item, ok := f.snapshots[f.latestID]; ok {
		return item.snapshot, nil
	}
	return nil, nil
}
func (f *fakeRankingRepo) GetSnapshotByID(ctx context.Context, snapshotID string) (*app.Snapshot, error) {
	if item, ok := f.snapshots[snapshotID]; ok {
		return item.snapshot, nil
	}
	return nil, nil
}
func (f *fakeRankingRepo) ListRankingEntries(ctx context.Context, snapshotID string, afterRank, limit int) ([]app.RankingRow, error) {
	f.requests++
	f.listedSnapshot = snapshotID
	out := make([]app.RankingRow, 0, limit)
	item, ok := f.snapshots[snapshotID]
	if !ok {
		return nil, nil
	}
	for _, row := range item.entries {
		if row.Rank <= afterRank {
			continue
		}
		out = append(out, row)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}
func (f *fakeRankingRepo) CountRankingEntries(ctx context.Context, snapshotID string) (int, error) {
	item, ok := f.snapshots[snapshotID]
	if !ok {
		return 0, nil
	}
	return len(item.entries), nil
}
func (f *fakeRankingRepo) GetRankingEntry(ctx context.Context, snapshotID, userID string) (*app.RankingRow, error) {
	f.entrySnapshot = snapshotID
	f.entryUserID = userID
	item, ok := f.snapshots[snapshotID]
	if !ok {
		return nil, nil
	}
	for _, row := range item.entries {
		if row.UserID == userID {
			found := row
			return &found, nil
		}
	}
	return nil, nil
}
func (f *fakeRankingRepo) DeleteExpiredSnapshots(ctx context.Context, now time.Time) error {
	return nil
}

// newRankingService wires the service with a fixed clock and id generator.
func newRankingService(repo app.RankingRepo) *app.RankingService {
	fixed := fixedOJDClock{now: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)}
	return app.NewRankingService(repo, immediateTx{}, ids.New(clock.System{}), fixed, nil)
}

// fixedEntries builds 5 ranked rows with a tie at ranks 2/3 and 4/5 (same score).
func fixedEntries() []app.RankingRow {
	return []app.RankingRow{
		{Rank: 1, UserID: "u1", Username: "u1", Score: 900},
		{Rank: 2, UserID: "u2", Username: "u2", Score: 800},
		{Rank: 3, UserID: "u3", Username: "u3", Score: 800},
		{Rank: 4, UserID: "u4", Username: "u4", Score: 700},
		{Rank: 5, UserID: "u5", Username: "u5", Score: 700},
	}
}

// snapshotOf builds a GLOBAL/CAREER snapshot with the fixed entries.
func snapshotOf(id string, entries []app.RankingRow) *fakeSnapshot {
	return &fakeSnapshot{
		snapshot: &app.Snapshot{ID: id, ScopeType: "GLOBAL", Period: "CAREER",
			GeneratedAt: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
			ExpiresAt:   time.Date(2026, 12, 8, 0, 2, 0, 0, time.UTC)},
		entries: entries,
	}
}

func newFakeRepo() *fakeRankingRepo {
	repo := &fakeRankingRepo{snapshots: map[string]*fakeSnapshot{}, latestID: "snap-1"}
	repo.snapshots["snap-1"] = snapshotOf("snap-1", fixedEntries())
	return repo
}

func principalStudent() app.Principal { return app.Principal{UserID: "user-1", Role: "STUDENT"} }

// TestRankingsKeysetIsStable 覆盖「同 cursor 两次结果一致」。
func TestRankingsKeysetIsStable(t *testing.T) {
	repo := newFakeRepo()
	svc := newRankingService(repo)
	query := app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2,
		Cursor: &app.RankingCursor{SnapshotID: "snap-1", AfterRank: 2}}

	first, err := svc.Get(context.Background(), principalStudent(), query)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	second, err := svc.Get(context.Background(), principalStudent(), query)
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(first.Items) == 0 {
		t.Fatalf("page is empty; the fixture should have rows after rank 2")
	}
	for i := range first.Items {
		if first.Items[i].UserID != second.Items[i].UserID || first.Items[i].Rank != second.Items[i].Rank {
			t.Fatalf("same cursor returned different rows: %v vs %v", first.Items, second.Items)
		}
	}
}

// TestRankingsPagesConcatenateToGlobalOrder 覆盖「跨页拼接 = 全量顺序且并列稳定」。
func TestRankingsPagesConcatenateToGlobalOrder(t *testing.T) {
	repo := newFakeRepo()
	svc := newRankingService(repo)

	var collected []app.RankingRow
	var cursor *app.RankingCursor
	for page := 0; page < 10; page++ {
		result, err := svc.Get(context.Background(), principalStudent(),
			app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		if len(result.Items) == 0 {
			break
		}
		if result.SnapshotID != "snap-1" {
			t.Fatalf("page %d read snapshot %q, want snap-1", page, result.SnapshotID)
		}
		if result.Total != len(fixedEntries()) {
			t.Fatalf("page %d total = %d, want %d", page, result.Total, len(fixedEntries()))
		}
		collected = append(collected, result.Items...)
		cursor = &app.RankingCursor{SnapshotID: result.SnapshotID,
			AfterRank: result.Items[len(result.Items)-1].Rank}
	}
	want := fixedEntries()
	if len(collected) != len(want) {
		t.Fatalf("collected %d rows across pages, want %d", len(collected), len(want))
	}
	for i := range want {
		if collected[i].Rank != want[i].Rank || collected[i].UserID != want[i].UserID {
			t.Fatalf("row %d: rank=%d user=%s, want rank=%d user=%s（跨页必须全局有序）",
				i, collected[i].Rank, collected[i].UserID, want[i].Rank, want[i].UserID)
		}
	}
}

// TestRankingsCursorKeepsPinningAcrossRefresh 覆盖「刷新出新快照后旧游标仍读旧快照」。
//
// 这是跳项/重复的根因：刷新若让页面边界漂移，第 2 页会从新快照的同一 rank 继续，
// 于是跨过边界的人要么重复、要么漏掉。游标钉住快照后两者都不该发生。
func TestRankingsCursorKeepsPinningAcrossRefresh(t *testing.T) {
	repo := newFakeRepo()
	svc := newRankingService(repo)

	first, err := svc.Get(context.Background(), principalStudent(),
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first.Items) != 2 || first.SnapshotID != "snap-1" {
		t.Fatalf("first page = %d rows on %q, want 2 rows on snap-1", len(first.Items), first.SnapshotID)
	}

	// 60s 后刷新：新快照排名整体前移（原第 3 名升到第 2 名），最新快照指针切走。
	shifted := []app.RankingRow{
		{Rank: 1, UserID: "u1", Username: "u1", Score: 950},
		{Rank: 2, UserID: "u3", Username: "u3", Score: 900},
		{Rank: 3, UserID: "u2", Username: "u2", Score: 800},
		{Rank: 4, UserID: "u4", Username: "u4", Score: 700},
		{Rank: 5, UserID: "u5", Username: "u5", Score: 700},
	}
	repo.snapshots["snap-2"] = snapshotOf("snap-2", shifted)
	repo.latestID = "snap-2"

	second, err := svc.Get(context.Background(), principalStudent(),
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2,
			Cursor: &app.RankingCursor{SnapshotID: first.SnapshotID, AfterRank: 2}})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if repo.listedSnapshot != "snap-1" || second.SnapshotID != "snap-1" {
		t.Fatalf("second page read %q/%q, want snap-1（游标必须钉住快照，不读最新）",
			repo.listedSnapshot, second.SnapshotID)
	}
	if len(second.Items) != 2 || second.Items[0].UserID != "u3" || second.Items[1].UserID != "u4" {
		t.Fatalf("second page = %v, want u3,u4（不重不漏：u3 不能被新快照顶到第 2 名而重复出现）",
			second.Items)
	}
}

// TestRankingsCursorRejectsCleanedSnapshot 覆盖「快照被清理后旧游标 400」。
func TestRankingsCursorRejectsCleanedSnapshot(t *testing.T) {
	repo := newFakeRepo()
	svc := newRankingService(repo)
	delete(repo.snapshots, "snap-1")

	_, err := svc.Get(context.Background(), principalStudent(),
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2,
			Cursor: &app.RankingCursor{SnapshotID: "snap-1", AfterRank: 2}})
	var coded *problem.Error
	if !errors.As(err, &coded) || coded.Code != problem.InvalidArgument {
		t.Fatalf("cleaned snapshot cursor err = %v, want 400 INVALID_ARGUMENT", err)
	}
}

// TestRankingsCursorRejectsFilterMismatch 覆盖「游标与 scope/period 不匹配 400」。
func TestRankingsCursorRejectsFilterMismatch(t *testing.T) {
	repo := newFakeRepo()
	svc := newRankingService(repo)
	cursor := &app.RankingCursor{SnapshotID: "snap-1", AfterRank: 2}

	for _, query := range []app.RankingQuery{
		{Scope: "CLASS", ScopeID: "0192f0c4-0000-7300-8000-000000000001", Period: "CAREER", Limit: 2, Cursor: cursor},
		{Scope: "GLOBAL", Period: "WEEK", Limit: 2, Cursor: cursor},
	} {
		_, err := svc.Get(context.Background(), principalStudent(), query)
		var coded *problem.Error
		if !errors.As(err, &coded) || coded.Code != problem.InvalidArgument {
			t.Fatalf("scope=%s period=%s err = %v, want 400 INVALID_ARGUMENT",
				query.Scope, query.Period, err)
		}
	}
}

// TestRankingsCursorBeyondEndIsEmptyPage 覆盖游标越界：返回空页而不是报错/回绕。
func TestRankingsCursorBeyondEndIsEmptyPage(t *testing.T) {
	repo := newFakeRepo()
	principal := app.Principal{UserID: "u3", Role: "STUDENT"}
	result, err := newRankingService(repo).Get(context.Background(), principal,
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2,
			Cursor: &app.RankingCursor{SnapshotID: "snap-1", AfterRank: 99}})
	if err != nil {
		t.Fatalf("beyond-end cursor must not error: %v", err)
	}
	if len(result.Items) != 0 {
		t.Fatalf("beyond-end cursor returned %d rows, want 0", len(result.Items))
	}
	if result.MyRank == nil || result.MyRank.Rank != 3 || result.MyRank.UserID != "u3" {
		t.Fatalf("beyond-end page my_rank = %+v, want principal's snapshot row (rank 3)", result.MyRank)
	}
}

// TestRankingsMyRankIsPrincipalRowFromSameSnapshot 锁定 my_rank 的语义：它是本次
// 响应所读快照里 principal 自己的完整行，而不是当前页 items 里扫描出来的行。
func TestRankingsMyRankIsPrincipalRowFromSameSnapshot(t *testing.T) {
	repo := newFakeRepo()
	principal := app.Principal{UserID: "u3", Role: "STUDENT"}
	page, err := newRankingService(repo).Get(context.Background(), principal,
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if page.MyRank == nil {
		t.Fatal("my_rank = nil, want the principal's row from the snapshot")
	}
	want := fixedEntries()[2]
	if !reflect.DeepEqual(*page.MyRank, want) {
		t.Fatalf("my_rank = %+v, want snapshot row %+v", *page.MyRank, want)
	}
	if repo.entrySnapshot != "snap-1" || repo.entryUserID != "u3" {
		t.Fatalf("entry lookup snapshot=%q user=%q, want snap-1/u3 (same snapshot, principal only)",
			repo.entrySnapshot, repo.entryUserID)
	}
	if repo.listedSnapshot != repo.entrySnapshot {
		t.Fatalf("items read snapshot %q but my_rank read %q, want the same snapshot", repo.listedSnapshot, repo.entrySnapshot)
	}
	for _, item := range page.Items {
		if item.UserID == "u3" {
			t.Fatalf("first page unexpectedly contains u3; my_rank must not depend on the current page's items")
		}
	}
}

// TestRankingsMyRankUsesPinnedSnapshotAcrossRefresh：游标续页与首屏同快照；新快照
// 生成后旧游标的 my_rank 不跳榜，无游标的新请求两个字段一起换成新快照。
func TestRankingsMyRankUsesPinnedSnapshotAcrossRefresh(t *testing.T) {
	repo := newFakeRepo()
	svc := newRankingService(repo)
	principal := app.Principal{UserID: "u3", Role: "STUDENT"}
	first, err := svc.Get(context.Background(), principal,
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if first.MyRank == nil || first.MyRank.Rank != 3 || first.MyRank.Score != 800 {
		t.Fatalf("first page my_rank = %+v, want u3 rank 3 score 800 in snap-1", first.MyRank)
	}
	shifted := []app.RankingRow{
		{Rank: 1, UserID: "u1", Username: "u1", Score: 950},
		{Rank: 2, UserID: "u3", Username: "u3", Score: 900},
		{Rank: 3, UserID: "u2", Username: "u2", Score: 800},
		{Rank: 4, UserID: "u4", Username: "u4", Score: 700},
		{Rank: 5, UserID: "u5", Username: "u5", Score: 700},
	}
	repo.snapshots["snap-2"] = snapshotOf("snap-2", shifted)
	repo.latestID = "snap-2"
	second, err := svc.Get(context.Background(), principal,
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2,
			Cursor: &app.RankingCursor{SnapshotID: first.SnapshotID, AfterRank: 2}})
	if err != nil {
		t.Fatalf("pinned page: %v", err)
	}
	if repo.entrySnapshot != "snap-1" || repo.listedSnapshot != "snap-1" {
		t.Fatalf("pinned page read entries from %q and my_rank from %q, want both snap-1",
			repo.listedSnapshot, repo.entrySnapshot)
	}
	if second.MyRank == nil || !reflect.DeepEqual(*second.MyRank, *first.MyRank) {
		t.Fatalf("pinned page my_rank = %+v, want old snapshot row %+v", second.MyRank, *first.MyRank)
	}
	fresh, err := svc.Get(context.Background(), principal,
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2})
	if err != nil {
		t.Fatalf("fresh page: %v", err)
	}
	if fresh.SnapshotID != "snap-2" || fresh.MyRank == nil || fresh.MyRank.Rank != 2 || fresh.MyRank.Score != 900 {
		t.Fatalf("fresh page snapshot=%q my_rank=%+v, want snap-2 rank 2 score 900", fresh.SnapshotID, fresh.MyRank)
	}
}

// TestRankingsMyRankAbsentCallerIsNil：快照里没有调用者（教师 / 不在 scope 成员集合），
// my_rank 为 nil，items 照常返回。资格由快照生成 SQL 决定，fake 用缺失行表示。
func TestRankingsMyRankAbsentCallerIsNil(t *testing.T) {
	for _, principal := range []app.Principal{
		{UserID: "teacher-not-in-snapshot", Role: "TEACHER"},
		{UserID: "student-outside-scope", Role: "STUDENT"},
	} {
		repo := newFakeRepo()
		page, err := newRankingService(repo).Get(context.Background(), principal,
			app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 20})
		if err != nil {
			t.Fatalf("Get(%s): %v", principal.UserID, err)
		}
		if page.MyRank != nil {
			t.Fatalf("my_rank for absent caller %q = %+v, want nil", principal.UserID, *page.MyRank)
		}
		if len(page.Items) == 0 {
			t.Fatalf("items for absent caller %q = 0, want the normal snapshot page", principal.UserID)
		}
	}
}

// TestRankingsMyRankIncludesZeroScoreStudent：零分 ACTIVE 学生在快照里有行，
// 他作为 principal 时 my_rank 就是该完整行（score/week_score 为 0，不是 null）。
func TestRankingsMyRankIncludesZeroScoreStudent(t *testing.T) {
	repo := newFakeRepo()
	entries := []app.RankingRow{
		{Rank: 1, UserID: "u-top", Username: "top", Score: 4, WeekScore: 4},
		{Rank: 2, UserID: "u-zero", Username: "zero", Name: "零分学生", Role: "STUDENT", Score: 0, WeekScore: 0},
	}
	repo.snapshots["snap-1"] = snapshotOf("snap-1", entries)
	page, err := newRankingService(repo).Get(context.Background(),
		app.Principal{UserID: "u-zero", Role: "STUDENT"},
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 20})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if page.MyRank == nil || page.MyRank.Rank != 2 || page.MyRank.Score != 0 || page.MyRank.WeekScore != 0 {
		t.Fatalf("zero-score student my_rank = %+v, want rank 2 score/week_score 0", page.MyRank)
	}
	if len(page.Items) != len(entries) {
		t.Fatalf("items = %d rows, want %d (zero-score student stays listed)", len(page.Items), len(entries))
	}
}

// 分层说明：游标的**编码/过期/格式**在 HTTP 解码层判 400
// （decodeRankCursor），服务层只判「快照是否还在、是否与筛选匹配」，两者都覆盖。

// TestRankingsAnonymousIs401 覆盖未登录访问排行榜。
func TestRankingsAnonymousIs401(t *testing.T) {
	_, err := newRankingService(&fakeRankingRepo{snapshots: map[string]*fakeSnapshot{}}).
		Get(context.Background(), app.Principal{}, app.RankingQuery{})
	if err == nil {
		t.Fatalf("anonymous ranking read must be rejected")
	}
	var coded *problem.Error
	if !errors.As(err, &coded) || coded.Code == "" || coded.Code != "UNAUTHENTICATED" {
		t.Fatalf("code = %v, want UNAUTHENTICATED", err)
	}
}

// TestRankingsRejectInvalidLimit pins the contract bound (1..100): 0/-1/101 are
// 400 INVALID_ARGUMENT and never silently fall back to 20.
func TestRankingsRejectInvalidLimit(t *testing.T) {
	for _, limit := range []int{0, -1, 101} {
		_, err := newRankingService(newFakeRepo()).Get(context.Background(), principalStudent(),
			app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: limit})
		var coded *problem.Error
		if !errors.As(err, &coded) || coded.Status != 400 || coded.Code != problem.InvalidArgument {
			t.Fatalf("limit=%d err = %v, want 400 INVALID_ARGUMENT", limit, err)
		}
	}
}
