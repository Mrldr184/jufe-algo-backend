package golden_test

// W3b-07 — ranking read-model golden tests (08 §1/§2.10, ADR-012).
//
// Stable ordering, ties (WEEK score 0 plus user_id ASC), keyset pagination,
// empty pages beyond the end and the documented 400s for illegal keyset input.

import (
	"encoding/json"
	"net/http"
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
	Next        *string `json:"next"`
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
// including the WEEK tie at 0 broken by user_id ASC).
func TestRankingsKeysetPagesConcatenate(t *testing.T) {
	stack := requireStack(t)
	path := "/api/rankings?scope=GLOBAL&period=CAREER&limit=2"
	var collected []struct {
		rank   int
		userID string
	}
	previousStable := ""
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
		} else if previousStable == "" {
			t.Fatalf("unreachable")
		}
		for _, item := range got.Items {
			collected = append(collected, struct {
				rank   int
				userID string
			}{item.Rank, item.UserID})
		}
		if len(got.Items) == 0 || got.Next == nil {
			break
		}
		path = *got.Next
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
	cursor, err := httpkit.EncodeCursor("999", fixedNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode cursor: %v", err)
	}
	page := stack.getRankingPage(t, "/api/rankings?scope=GLOBAL&period=CAREER&limit=20&cursor="+cursor)
	if len(page.Items) != 0 {
		t.Fatalf("beyond-end cursor returned %d rows, want 0", len(page.Items))
	}
	if page.Next != nil {
		t.Fatalf("empty page must not advertise next, got %q", *page.Next)
	}
}

func TestRankingsInvalidCursorAndScope(t *testing.T) {
	stack := requireStack(t)
	expired, err := httpkit.EncodeCursor("1", fixedNow.Add(-time.Minute))
	if err != nil {
		t.Fatalf("encode expired cursor: %v", err)
	}
	cases := []struct{ name, path string }{
		{"garbage-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=not-base64%21%21"},
		{"expired-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=" + expired},
		{"negative-rank-cursor", "/api/rankings?scope=GLOBAL&period=CAREER&cursor=" + mustCursor(t, "-1")},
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

func mustCursor(t *testing.T, key string) string {
	t.Helper()
	cursor, err := httpkit.EncodeCursor(key, fixedNow.Add(time.Hour))
	if err != nil {
		t.Fatalf("encode cursor %q: %v", key, err)
	}
	return cursor
}
