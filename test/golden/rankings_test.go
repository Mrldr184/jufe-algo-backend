package golden_test

// W3b-07 — ranking read-model golden tests (《统计怎么算》, ADR-012).
//
// Stable ordering, ties (WEEK score 0 plus user_id ASC), keyset pagination,
// empty pages beyond the end and the documented 400s for illegal keyset input.
// 游标钉住快照：同一轮翻页必须读同一个 snapshot_id，跨快照继续要 400，不能悄悄
// 改读最新快照（那会跳项/重复）。

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/platform/httpkit"
)

type rankingPage struct {
	Items []struct {
		Rank      int    `json:"rank"`
		UserID    string `json:"user_id"`
		Score     int    `json:"score"`
		WeekScore *int   `json:"week_score"`
	} `json:"items"`
	Self        string  `json:"self"`
	First       string  `json:"first"`
	Prev        *string `json:"prev"`
	Next        *string `json:"next"`
	Last        *string `json:"last"`
	GeneratedAt string  `json:"generated_at"`
	ExpiresAt   string  `json:"expires_at"`
}

func (s *goldenStack) getRankingPage(t *testing.T, path string) rankingPage {
	t.Helper()
	status, body := s.get(t, path)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200; body=%s", path, status, body)
	}
	var page rankingPage
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("decode ranking page: %v (%s)", err, body)
	}
	return page
}

func TestRankingsGolden(t *testing.T) {
	stack := requireStack(t)
	cases := []struct{ name, path, golden string }{
		{"global-career", "/api/rankings?scope=GLOBAL&period=CAREER&limit=20", "rank_global_career.json"},
		{"global-week", "/api/rankings?scope=GLOBAL&period=WEEK&limit=20", "rank_global_week.json"},
		{"class-c1", "/api/rankings?scope=CLASS&scope_id=" + classC1 + "&period=CAREER&limit=20", "rank_class_c1.json"},
		{"class-c2", "/api/rankings?scope=CLASS&scope_id=" + classC2 + "&period=CAREER&limit=20", "rank_class_c2.json"},
		{"team-alpha", "/api/rankings?scope=TEAM&scope_id=" + teamAlpha + "&period=CAREER&limit=20", "rank_team_alpha.json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := stack.get(t, tc.path)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", status, body)
			}
			stack.assertGoldenJSON(t, body, tc.golden)
		})
	}
}

// TestRankingsKeysetPagesConcatenate follows next exactly: every page must be
// ordered and the concatenation must equal the full golden order (stable pages,
// including the WEEK tie at 0 broken by user_id ASC). 每页的 prev/last 也要自洽：
// 首页没有 prev，翻过去之后必须能回到上一页。
func TestRankingsKeysetPagesConcatenate(t *testing.T) {
	stack := requireStack(t)
	path := "/api/rankings?scope=GLOBAL&period=CAREER&limit=2"
	var collected []struct {
		rank   int
		userID string
	}
	previousStable := ""
	snapshots := map[string]bool{}
	for page := 0; page < 10; page++ {
		got := stack.getRankingPage(t, path)
		if page == 0 {
			first := stack.getRankingPage(t, path)
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(first)
			if string(a) != string(b) {
				t.Fatalf("same cursor returned different pages")
			}
			previousStable = string(a)
			if got.Prev != nil {
				t.Fatalf("first page must not advertise prev, got %q", *got.Prev)
			}
			if got.Last == nil || !strings.Contains(*got.Last, "cursor=") {
				t.Fatalf("last = %v, want the last page of a 6-row snapshot at limit 2", got.Last)
			}
		} else if previousStable == "" {
			t.Fatalf("unreachable")
		} else if got.Prev == nil {
			t.Fatalf("page %d must advertise prev, got nil（翻页要能回到上一页）", page)
		}
		for _, item := range got.Items {
			collected = append(collected, struct {
				rank   int
				userID string
			}{item.Rank, item.UserID})
		}
		// 首页的 self 本来就不带 cursor（第一页没有游标），它的快照 id 只能从
		// next/last 读；末页没有 next，从 last 读。整轮链上必须始终是同一个快照。
		switch {
		case got.Next != nil:
			snapshots[snapshotOfCursor(t, *got.Next)] = true
		case got.Last != nil && strings.Contains(*got.Last, "cursor="):
			snapshots[snapshotOfCursor(t, *got.Last)] = true
		case strings.Contains(got.Self, "cursor="):
			snapshots[snapshotOfCursor(t, got.Self)] = true
		}
		if len(got.Items) == 0 || got.Next == nil {
			break
		}
		path = *got.Next
	}
	if len(snapshots) != 1 {
		t.Fatalf("同一次翻页读到 %d 个快照，want 1（游标必须钉住同一个 snapshot_id）", len(snapshots))
	}
	wantUsers := []string{userAlice, userBob, userDave, userJudy, userErin, userCarol}
	if len(collected) != len(wantUsers) {
		t.Fatalf("collected %d rows across pages, want %d", len(collected), len(wantUsers))
	}
	for i, userID := range wantUsers {
		if collected[i].rank != i+1 || collected[i].userID != userID {
			t.Fatalf("row %d = rank %d user %s, want rank %d user %s", i, collected[i].rank, collected[i].userID, i+1, userID)
		}
	}
}

// TestRankingsBeyondEndIsEmptyPage covers「非法游标」邻近场景：合法但越界的 keyset
// 位置返回空页，不是错误、不是回绕。
func TestRankingsBeyondEndIsEmptyPage(t *testing.T) {
	stack := requireStack(t)
	first := stack.getRankingPage(t, "/api/rankings?scope=GLOBAL&period=CAREER&limit=2")
	snapshotID := snapshotOfCursor(t, *first.Next)
	page := stack.getRankingPage(t, "/api/rankings?scope=GLOBAL&period=CAREER&limit=20&cursor="+
		mustCursor(t, snapshotID+"|999"))
	if len(page.Items) != 0 {
		t.Fatalf("beyond-end cursor returned %d rows, want 0", len(page.Items))
	}
	if page.Next != nil {
		t.Fatalf("empty page must not advertise next, got %q", *page.Next)
	}
}

func TestRankingsInvalidCursorAndScope(t *testing.T) {
	stack := requireStack(t)
	expired, err := httpkit.EncodeCursor(testSnapshotID+"|1", fixedNow.Add(-time.Minute))
	if err != nil {
		t.Fatalf("encode expired cursor: %v", err)
	}
	cases := []struct{ name, path string }{
		{"garbage-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=not-base64%21%21"},
		{"expired-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=" + expired},
		{"negative-rank-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=" + mustCursor(t, testSnapshotID+"|-1")},
		{"missing-snapshot-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=" + mustCursor(t, "1")},
		{"not-uuid-snapshot-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=" + mustCursor(t, "snap-1|1")},
		// 合法 UUID 但快照不存在（已清理）：400 而不是改读最新快照。
		{"cleaned-snapshot-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=" +
			mustCursor(t, testSnapshotID+"|1")},
		{"class-without-id", "/api/rankings?scope=CLASS&period=CAREER"},
		{"global-with-id", "/api/rankings?scope=GLOBAL&scope_id=" + classC1 + "&period=CAREER"},
		{"bad-scope", "/api/rankings?scope=UNIVERSE&period=CAREER"},
		{"bad-period", "/api/rankings?scope=GLOBAL&period=MONTH"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := stack.get(t, tc.path)
			assertProblemStatus(t, status, body, http.StatusBadRequest, "INVALID_ARGUMENT")
		})
	}
}

// testSnapshotID 是「合法 UUID 但不存在」的快照 id（已清理的游标）。
const testSnapshotID = "0192f0c4-7a3b-7c4d-8e9f-00000000dead"

// snapshotOfCursor decodes a page link and returns the snapshot id it pins.
func snapshotOfCursor(t *testing.T, link string) string {
	t.Helper()
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatalf("parse link %q: %v", link, err)
	}
	raw := parsed.Query().Get("cursor")
	if raw == "" {
		t.Fatalf("link %q carries no cursor", link)
	}
	cursor, err := httpkit.DecodeCursor(raw, fixedNow)
	if err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	parts := strings.SplitN(cursor.Key, "|", 2)
	if len(parts) != 2 {
		t.Fatalf("cursor key %q is not snapshot|rank", cursor.Key)
	}
	return parts[0]
}

func mustCursor(t *testing.T, key string) string {
	t.Helper()
	cursor, err := httpkit.EncodeCursor(key, fixedNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode cursor %q: %v", key, err)
	}
	return cursor
}
