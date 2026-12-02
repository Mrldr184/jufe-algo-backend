package service

import (
	"context"
	"cwxu-algo/app/core_data/internal/data/model"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestAtCoderHistoryMatchesContest(t *testing.T) {
	item := atCoderUserHistoryItem{
		Place:             42,
		ContestScreenName: "abc464.contest.atcoder.jp",
	}
	if !atCoderHistoryMatchesContest("abc464", item) {
		t.Fatal("expected abc464 history item to match contest id")
	}
	if atCoderHistoryMatchesContest("abc463", item) {
		t.Fatal("different contest id should not match")
	}
}

func TestSortContestLogsUsesOfficialRankFirst(t *testing.T) {
	logs := []model.ContestLog{
		{UserID: 1, Rank: 0, AcCount: 5},
		{UserID: 2, Rank: 106, AcCount: 4},
		{UserID: 3, Rank: 3, AcCount: 1},
	}
	sortContestLogs(logs)
	if logs[0].UserID != 3 || logs[1].UserID != 2 || logs[2].UserID != 1 {
		t.Fatalf("unexpected order: %+v", logs)
	}
}

// stubAtCoderRank 临时替换 fetchAtCoderRankFn，返回恢复函数。
func stubAtCoderRank(t *testing.T, fn func(ctx context.Context, client *http.Client, contestID, username string) (int, bool)) {
	t.Helper()
	original := fetchAtCoderRankFn
	fetchAtCoderRankFn = fn
	t.Cleanup(func() { fetchAtCoderRankFn = original })
}

func atCoderUsers(n int) map[int64]string {
	users := make(map[int64]string, n)
	for i := 1; i <= n; i++ {
		users[int64(i)] = fmt.Sprintf("user%d", i)
	}
	return users
}

// TestFetchAtCoderRanksConcurrently_LimitsConcurrency 验证并发度上限为 4 且确实并发执行。
func TestFetchAtCoderRanksConcurrently_LimitsConcurrency(t *testing.T) {
	var inflight, maxInflight, calls int32
	stubAtCoderRank(t, func(ctx context.Context, client *http.Client, contestID, username string) (int, bool) {
		atomic.AddInt32(&calls, 1)
		cur := atomic.AddInt32(&inflight, 1)
		for {
			old := atomic.LoadInt32(&maxInflight)
			if cur <= old || atomic.CompareAndSwapInt32(&maxInflight, old, cur) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		atomic.AddInt32(&inflight, -1)
		return 1, true
	})

	users := atCoderUsers(12)
	ranks := fetchAtCoderRanksConcurrently(context.Background(), "abc464", users)

	if len(ranks) != len(users) {
		t.Fatalf("ranks 数量 = %d, want %d", len(ranks), len(users))
	}
	if got := atomic.LoadInt32(&calls); got != int32(len(users)) {
		t.Fatalf("fetch 调用次数 = %d, want %d", got, len(users))
	}
	if got := atomic.LoadInt32(&maxInflight); got > atCoderOfficialRankConcurrency {
		t.Fatalf("并发度 = %d, want <= %d", got, atCoderOfficialRankConcurrency)
	}
	if got := atomic.LoadInt32(&maxInflight); got < 2 {
		t.Fatalf("并发度 = %d, want >= 2（并发限速未生效或退化为串行）", got)
	}
}

// TestFetchAtCoderRanksConcurrently_SingleFailureDoesNotAbort 验证单个用户失败只记录并跳过。
func TestFetchAtCoderRanksConcurrently_SingleFailureDoesNotAbort(t *testing.T) {
	stubAtCoderRank(t, func(ctx context.Context, client *http.Client, contestID, username string) (int, bool) {
		if username == "bad" {
			return 0, false
		}
		return 7, true
	})

	users := map[int64]string{1: "alice", 2: "bad", 3: "carol"}
	ranks := fetchAtCoderRanksConcurrently(context.Background(), "abc464", users)

	if len(ranks) != 2 {
		t.Fatalf("ranks = %+v, want 2 个成功用户", ranks)
	}
	if ranks[1] != 7 || ranks[3] != 7 {
		t.Fatalf("ranks = %+v, want alice/carol = 7", ranks)
	}
	if _, ok := ranks[2]; ok {
		t.Fatalf("失败用户不应写入名次: %+v", ranks)
	}
}

// TestFetchAtCoderRanksConcurrently_OverallTimeout 验证整体 10s 超时可收敛（单测下调超时）。
func TestFetchAtCoderRanksConcurrently_OverallTimeout(t *testing.T) {
	originalTimeout := atCoderOfficialRankTimeout
	atCoderOfficialRankTimeout = 80 * time.Millisecond
	t.Cleanup(func() { atCoderOfficialRankTimeout = originalTimeout })

	stubAtCoderRank(t, func(ctx context.Context, client *http.Client, contestID, username string) (int, bool) {
		<-ctx.Done() // 模拟 AtCoder 请求挂起，只能靠整体超时取消
		return 0, false
	})

	started := time.Now()
	ranks := fetchAtCoderRanksConcurrently(context.Background(), "abc464", atCoderUsers(8))
	elapsed := time.Since(started)

	if len(ranks) != 0 {
		t.Fatalf("超时后 ranks = %+v, want 空", ranks)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("整体超时未生效，耗时 %v", elapsed)
	}
}

func TestFetchAtCoderRanksConcurrently_EmptyUsers(t *testing.T) {
	called := int32(0)
	stubAtCoderRank(t, func(ctx context.Context, client *http.Client, contestID, username string) (int, bool) {
		atomic.AddInt32(&called, 1)
		return 1, true
	})
	ranks := fetchAtCoderRanksConcurrently(context.Background(), "abc464", nil)
	if len(ranks) != 0 || atomic.LoadInt32(&called) != 0 {
		t.Fatalf("空用户列表不应发起请求: ranks=%+v calls=%d", ranks, atomic.LoadInt32(&called))
	}
}
