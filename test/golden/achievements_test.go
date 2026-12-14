package golden_test

// W3b-07 — achievements API golden (appendix G, 08 §1.3).
//
// 48 items in registry order, hidden+locked items must not leak target/condition,
// and the seeded unlock rows are reproduced with their progress/source/timestamps.
// Rule computation itself (signals + all 48 thresholds + min samples 11/21/101) is
// covered by internal/ojdata/app golden tests, which can import the internal rule
// package (Go internal visibility).

import (
	"encoding/json"
	"net/http"
	"testing"
)

type achievementItem struct {
	Description *string `json:"description"`
	Hidden      bool    `json:"hidden"`
	Key         string  `json:"key"`
	Progress    int     `json:"progress"`
	Source      *string `json:"source"`
	Target      *int    `json:"target"`
	Title       string  `json:"title"`
	Unlocked    bool    `json:"unlocked"`
	UnlockedAt  *string `json:"unlocked_at"`
}

type achievementsResponse struct {
	Items       []achievementItem `json:"items"`
	RuleVersion string            `json:"rule_version"`
}

func (s *goldenStack) getAchievements(t *testing.T) achievementsResponse {
	t.Helper()
	status, body := s.get(t, "/api/achievements")
	if status != http.StatusOK {
		t.Fatalf("GET /api/achievements = %d, want 200; body=%s", status, body)
	}
	var response achievementsResponse
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode achievements: %v (%s)", err, body)
	}
	return response
}

func TestAchievementsGolden(t *testing.T) {
	stack := requireStack(t)
	status, body := stack.get(t, "/api/achievements")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", status, body)
	}
	stack.assertGoldenJSON(t, body, "achievements.json")
}

// TestAchievementsHiddenLockedDoNotLeakCondition is the explicit 08 §1.3-4
// assertion: the 13 hidden badges must be hidden by key, and hidden+locked items
// expose neither target nor description nor progress.
func TestAchievementsHiddenLockedDoNotLeakCondition(t *testing.T) {
	stack := requireStack(t)
	response := stack.getAchievements(t)
	if response.RuleVersion != "2026-12-08-v1" {
		t.Fatalf("rule_version = %q, want 2026-12-08-v1", response.RuleVersion)
	}
	if len(response.Items) != 48 {
		t.Fatalf("items = %d, want 48 (appendix G)", len(response.Items))
	}
	hiddenKeys := map[string]bool{
		"first-try-soul": true, "zero-legend": true, "luogu-at-four": true,
		"last-stand": true, "retirement-failed": true, "new-year-ac": true,
		"three-line-love-letter": true, "night-limited-skin": true,
		"undead-revival": true, "not-bro": true, "one-of-a-kind": true,
		"ququ-chan": true, "amnesia": true,
	}
	hiddenCount := 0
	for _, item := range response.Items {
		if item.Title == "" {
			t.Errorf("%s: empty title", item.Key)
		}
		if item.Description != nil {
			t.Errorf("%s: description must not be exposed (condition leak)", item.Key)
		}
		if !item.Hidden {
			if hiddenKeys[item.Key] {
				t.Errorf("%s: appendix G says hidden, API says visible", item.Key)
			}
			continue
		}
		hiddenCount++
		if !hiddenKeys[item.Key] {
			t.Errorf("%s: API marked hidden but appendix G does not list it", item.Key)
		}
		if item.Unlocked {
			if item.Source == nil || *item.Source != "ALGO" {
				t.Errorf("%s: unlocked hidden badge must expose source ALGO, got %v", item.Key, item.Source)
			}
			if item.UnlockedAt == nil {
				t.Errorf("%s: unlocked hidden badge must expose unlocked_at", item.Key)
			}
			continue
		}
		if item.Target != nil {
			t.Errorf("%s: hidden+locked leaked target %d", item.Key, *item.Target)
		}
		if item.Progress != 0 {
			t.Errorf("%s: hidden+locked leaked progress %d", item.Key, item.Progress)
		}
		if item.UnlockedAt != nil {
			t.Errorf("%s: locked badge has unlocked_at", item.Key)
		}
	}
	if hiddenCount != 13 {
		t.Fatalf("hidden items = %d, want 13 (appendix G)", hiddenCount)
	}
}

// TestAchievementsUnlocksMatchSeed asserts the six seeded unlocks (incl. one hidden
// binary, one hidden percentile and the hidden target=11 amnesia).
func TestAchievementsUnlocksMatchSeed(t *testing.T) {
	stack := requireStack(t)
	response := stack.getAchievements(t)
	want := map[string]int{
		"first-ac": 1, "ten-ac": 5, "oj-wanderer": 3,
		"first-try-soul": 1, "night-limited-skin": 1, "amnesia": 11,
	}
	got := map[string]int{}
	for _, item := range response.Items {
		if item.Unlocked {
			got[item.Key] = item.Progress
		}
	}
	if len(got) != len(want) {
		t.Fatalf("unlocked = %v, want %v", got, want)
	}
	for key, progress := range want {
		if got[key] != progress {
			t.Errorf("%s progress = %d, want %d", key, got[key], progress)
		}
	}
}

// TestAchievementsLockedProgressIsCurrent 断言未解锁项的进度是「当前事实算出来的值」，
// 不再恒为 0；已解锁项仍只认库里的 progress（判别样本：ten-ac 库里 5 vs 现算 10）。
// 期望值推导见 testdata/NOTES.md §8。
func TestAchievementsLockedProgressIsCurrent(t *testing.T) {
	stack := requireStack(t)
	response := stack.getAchievements(t)
	wantLocked := map[string]int{
		"hundred-ac":            21, // alice 生涯 21 题（9 非力扣 + 力扣快照 12），阈值 100
		"thousand-ac":           21,
		"cross-server":          4,  // CF/AT/NC/LEETCODE 四个平台，阈值 5
		"daily-small-burst":     2,  // 单日最多 2 道 AC（12-08），阈值 5
		"solo-carry-double-pit": 52, // 21/40 = 52%，阈值 70%
	}
	seen := 0
	for _, item := range response.Items {
		want, ok := wantLocked[item.Key]
		if !ok {
			continue
		}
		seen++
		if item.Unlocked {
			t.Errorf("%s: unlocked = true, want false（夹具没有这条解锁）", item.Key)
		}
		if item.Progress != want {
			t.Errorf("%s: progress = %d, want %d（未解锁项按当前事实现算）", item.Key, item.Progress, want)
		}
	}
	if seen != len(wantLocked) {
		t.Fatalf("found %d of %d badges in the response", seen, len(wantLocked))
	}
	// 已解锁项只认库里的值（判别样本）：ten-ac 种子故意写低于阈值的 5，而现算进度
	// （21 题封顶 target 10）是 10——接口必须给 5；若回退到现算就会变 10。
	for _, item := range response.Items {
		if item.Key != "ten-ac" {
			continue
		}
		if item.Progress != 5 {
			t.Fatalf("ten-ac progress = %d, want 5（已解锁项只认库里的值；现算会是 10）", item.Progress)
		}
		return
	}
	t.Fatal("ten-ac missing from the response")
}
