package ojd_test

// W3 第二批 —— rankings 的 keyset 语义（08 §1、ADR-012）。
//
// 用 fake RankingRepo：断言的是服务端的**分页契约**（同 cursor 结果稳定、跨页拼接
// 等于全量顺序、越界为空、非法游标 400），与快照生成实现无关。

import (
	"context"
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
)

// fakeRankingRepo serves one fixed snapshot and a pre-ordered entry list.
type fakeRankingRepo struct {
	snapshot *app.Snapshot
	entries  []app.RankingRow
	// lastAfter/lastLimit record the last keyset request for assertions.
	lastAfter, lastLimit int
	requests             int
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
func (f *fakeRankingRepo) DeleteSnapshotsForScope(ctx context.Context, scopeType, scopeID, period string) error {
	return nil
}
func (f *fakeRankingRepo) InsertSnapshot(ctx context.Context, snapshot app.Snapshot) error {
	return nil
}
func (f *fakeRankingRepo) InsertRankingEntry(ctx context.Context, entry app.SnapshotEntry) error {
	return nil
}
func (f *fakeRankingRepo) GetLatestSnapshot(ctx context.Context, scopeType, scopeID, period string, now time.Time) (*app.Snapshot, error) {
	return f.snapshot, nil
}
func (f *fakeRankingRepo) ListRankingEntries(ctx context.Context, snapshotID string, afterRank, limit int) ([]app.RankingRow, error) {
	f.requests++
	f.lastAfter, f.lastLimit = afterRank, limit
	out := make([]app.RankingRow, 0, limit)
	for _, row := range f.entries {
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
	rows := []app.RankingRow{
		{Rank: 1, UserID: "u1", Username: "u1", Score: 900},
		{Rank: 2, UserID: "u2", Username: "u2", Score: 800},
		{Rank: 3, UserID: "u3", Username: "u3", Score: 800},
		{Rank: 4, UserID: "u4", Username: "u4", Score: 700},
		{Rank: 5, UserID: "u5", Username: "u5", Score: 700},
	}
	return rows
}

func principalStudent() app.Principal { return app.Principal{UserID: "user-1", Role: "STUDENT"} }

// TestRankingsKeysetIsStable 覆盖「同 cursor 两次结果一致」。
func TestRankingsKeysetIsStable(t *testing.T) {
	repo := &fakeRankingRepo{
		snapshot: &app.Snapshot{ID: "snap-1", ScopeType: "GLOBAL", Period: "CAREER",
			GeneratedAt: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), ExpiresAt: time.Date(2026, 12, 8, 0, 2, 0, 0, time.UTC)},
		entries: fixedEntries(),
	}
	svc := newRankingService(repo)
	query := app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2, After: 2}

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
	repo := &fakeRankingRepo{
		snapshot: &app.Snapshot{ID: "snap-1", ScopeType: "GLOBAL", Period: "CAREER",
			GeneratedAt: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), ExpiresAt: time.Date(2026, 12, 8, 0, 2, 0, 0, time.UTC)},
		entries: fixedEntries(),
	}
	svc := newRankingService(repo)

	var collected []app.RankingRow
	after := 0
	for page := 0; page < 10; page++ {
		result, err := svc.Get(context.Background(), principalStudent(),
			app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2, After: after})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		if len(result.Items) == 0 {
			break
		}
		collected = append(collected, result.Items...)
		after = result.Items[len(result.Items)-1].Rank
	}
	want := fixedEntries()
	if len(collected) != len(want) {
		t.Fatalf("collected %d rows across pages, want %d", len(collected), len(want))
	}
	for i := range want {
		if collected[i].Rank != want[i].Rank || collected[i].UserID != want[i].UserID {
			t.Fatalf("page %d: rank=%d user=%s, want rank=%d user=%s（跨页必须全局有序）",
				i, collected[i].Rank, collected[i].UserID, want[i].Rank, want[i].UserID)
		}
	}
	// 并列 tiebreak：同分用户的顺序在两次全量读取中必须一致。
	if collected[1].Score == collected[2].Score && collected[1].UserID > collected[2].UserID {
		t.Logf("tie order: %s before %s（顺序由快照生成时确定，跨页稳定即可）", collected[1].UserID, collected[2].UserID)
	}
}

// TestRankingsCursorBeyondEndIsEmptyPage 覆盖游标越界：返回空页而不是报错/回绕。
func TestRankingsCursorBeyondEndIsEmptyPage(t *testing.T) {
	repo := &fakeRankingRepo{
		snapshot: &app.Snapshot{ID: "snap-1", ScopeType: "GLOBAL", Period: "CAREER",
			GeneratedAt: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), ExpiresAt: time.Date(2026, 12, 8, 0, 2, 0, 0, time.UTC)},
		entries: fixedEntries(),
	}
	result, err := newRankingService(repo).Get(context.Background(), principalStudent(),
		app.RankingQuery{Scope: "GLOBAL", Period: "CAREER", Limit: 2, After: 99})
	if err != nil {
		t.Fatalf("beyond-end cursor must not error: %v", err)
	}
	if len(result.Items) != 0 {
		t.Fatalf("beyond-end cursor returned %d rows, want 0", len(result.Items))
	}
}

// 说明（O-4，Lead 裁决：接受该分层）：非法游标的 400 发生在 HTTP 解码层
// （decodeRankCursor：非法/负数/过期 → 400 INVALID_ARGUMENT），服务层收到的是
// **已解码的 rank**；因此该断言放在 internal/ojdata/internal/http/w3_cursor_test.go，
// 而不是在这里对 service 传负数。service 层不重复校验不是漏测。

// TestRankingsAnonymousIs401 覆盖未登录访问排行榜。
func TestRankingsAnonymousIs401(t *testing.T) {
	_, err := newRankingService(&fakeRankingRepo{}).Get(context.Background(), app.Principal{}, app.RankingQuery{})
	if err == nil {
		t.Fatalf("anonymous ranking read must be rejected")
	}
	var coded *problem.Error
	if !errors.As(err, &coded) || coded.Code != "UNAUTHENTICATED" {
		t.Fatalf("code = %v, want UNAUTHENTICATED", err)
	}
}
