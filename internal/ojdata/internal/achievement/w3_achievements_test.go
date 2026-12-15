package achievement_test

// 《成就规则目录》（48 条成就规则）的独立验收：从规范推导，不照抄实现。
//
// 位置说明：internal/ojdata/internal/achievement 受 Go internal 规则保护，
// test/** 无法 import；本文件是同目录的外部测试包（只调导出符号）。
//
// 规范来源：docs/成就规则目录.md `0/`1（48 条规则表 + 百分位口径）。

import (
	"context"
	"reflect"
	"testing"
	"time"

	"jufe-algo/internal/ojdata/internal/achievement"
)

// specKeys 是《成就规则目录》 `1 规则表里 48 条规则的 key，**按表格顺序**逐条抄录。
// 任何新增/删除/改名都必须先改《成就规则目录》，否则本用例失败（这正是"缺一条不算完成"的锁）。
var specKeys = []string{
	"first-ac", "ten-ac", "hundred-ac", "thousand-ac", "oj-wanderer", "cross-server",
	"wa-until-dawn", "penalty-sitter", "red-temperature", "rush-wa", "compiler-victim",
	"first-try-soul", "zero-legend", "luogu-at-four", "hands-on", "sus-opened", "hands-off",
	"sus-cannot", "last-stand", "retirement-failed", "seven-day-practice", "monthly-ascetic",
	"streak-rehab", "retirement-edge", "three-days-fishing", "daily-small-burst",
	"daily-board-sweep", "daily-redline", "problem-marathon", "high-intensity-training",
	"new-year-ac", "three-line-love-letter", "midnight-judge", "night-limited-skin",
	"undead-revival", "not-bro", "volume-king-trainee", "reckless-submitter", "quiet-master",
	"one-of-a-kind", "site-redest-day", "today-volume-king", "today-lucky-ac", "off-peak-master",
	"solo-carry-double-pit", "little-jail-bro", "ququ-chan", "amnesia",
}

// specCategoryCounts 是 G `0 的分类总数：总量 6 / 时序 29 / 全站 9 / 团队 3 / 账号 1。
var specCategoryCounts = map[achievement.Category]int{
	achievement.CategoryTotal:   6,
	achievement.CategoryTiming:  29,
	achievement.CategorySite:    9,
	achievement.CategoryTeam:    3,
	achievement.CategoryAccount: 1,
}

// specHidden 是 G `1「隐藏」列为"是"的 12 条。
var specHidden = map[string]bool{
	"first-try-soul": true, "zero-legend": true, "luogu-at-four": true,
	"last-stand": true, "retirement-failed": true, "new-year-ac": true,
	"three-line-love-letter": true, "night-limited-skin": true, "undead-revival": true,
	"not-bro": true, "one-of-a-kind": true, "ququ-chan": true, "amnesia": true,
}

// TestG48RegistryCoversEveryRule 断言规则目录与《成就规则目录》 **逐条一致**（不多不少）。
func TestG48RegistryCoversEveryRule(t *testing.T) {
	keys := achievement.Keys()
	if len(keys) != len(specKeys) {
		t.Fatalf("registry has %d rules, appendix G defines %d（缺一条不算完成）", len(keys), len(specKeys))
	}
	// 集合比较：《成就规则目录》 的表格顺序不是对外契约（registry 可按实现分文件组织），
	// 但**集合必须完全一致**：不多、不少、不改名。
	specSet := make(map[string]bool, len(specKeys))
	for _, key := range specKeys {
		specSet[key] = true
	}
	gotSet := make(map[string]bool, len(keys))
	for _, key := range keys {
		if gotSet[key] {
			t.Fatalf("duplicate rule key %q in registry", key)
		}
		gotSet[key] = true
		if !specSet[key] {
			t.Errorf("registry has %q, which appendix G does not define（新增规则必须先改《成就规则目录》）", key)
		}
	}
	for _, key := range specKeys {
		if !gotSet[key] {
			t.Errorf("appendix G rule %q is missing from the registry（缺一条不算完成）", key)
		}
	}
	if !reflect.DeepEqual(keys, achievement.Keys()) {
		t.Fatalf("registry order must be stable across calls")
	}
	for _, key := range specKeys {
		def, ok := achievement.DefinitionByKey(key)
		if !ok {
			t.Fatalf("DefinitionByKey(%q) not found", key)
		}
		if def.Key != key {
			t.Errorf("definition key = %q, want %q", def.Key, key)
		}
		if def.Name == "" {
			t.Errorf("%s: display name is empty (G `1 每条都有中文名)", key)
		}
	}
}

// TestG48CategorySplit 断言 G `0 的分类数量（6/29/9/3/1，合计 48）。
func TestG48CategorySplit(t *testing.T) {
	got := map[achievement.Category]int{}
	for _, def := range achievement.All() {
		got[def.Category]++
	}
	if len(got) != len(specCategoryCounts) {
		t.Fatalf("categories = %d, want %d (G `0)", len(got), len(specCategoryCounts))
	}
	for category, want := range specCategoryCounts {
		if got[category] != want {
			t.Errorf("category %s has %d rules, appendix G says %d", category, got[category], want)
		}
	}
	total := 0
	for _, n := range got {
		total += n
	}
	if total != 48 {
		t.Fatalf("total rules = %d, want 48", total)
	}
}

// TestG48HiddenFlags 断言隐藏徽章集合与 G `1 一致（隐藏项不得多、不得少）。
func TestG48HiddenFlags(t *testing.T) {
	for _, def := range achievement.All() {
		want := specHidden[def.Key]
		if def.Hidden != want {
			t.Errorf("%s: hidden = %v, appendix G says %v", def.Key, def.Hidden, want)
		}
	}
}

// TestPercentileStrictLessAndMinSample 覆盖 G `0 的百分位口径：
// 比例 = **严格小于**该用户指标的人数 / 全站有效人数；
// 最小样本量 night ≥11、off-peak ≥21、today-lucky ≥101，样本不足时**不产出**。
func TestPercentileStrictLessAndMinSample(t *testing.T) {
	// 严格小于：10 人里 5 人严格更小 → 50.0；有并列时并列者不计入分子。
	if pct, ok := achievement.Percentile(5, 10, 1); !ok || pct != 50 {
		t.Fatalf("Percentile(5,10) = %v,%v want 50,true（严格小于）", pct, ok)
	}
	if pct, ok := achievement.Percentile(0, 10, 1); !ok || pct != 0 {
		t.Fatalf("Percentile(0,10) = %v,%v want 0,true", pct, ok)
	}
	// 自己不属于"严格小于自己"的集合，所以真实数据里 lessCount 最大是 total-1；
	// 100% 不可达（《成就规则目录》：不得用 (n-1)/n 伪造 100%）。
	if pct, ok := achievement.Percentile(9, 10, 1); !ok || pct >= 100 {
		t.Fatalf("Percentile(9,10) = %v,%v must be < 100（不得伪造 100%%）", pct, ok)
	}
	// 越界输入（lessCount >= total，真实数据不可能出现）必须防御性处理而**不是**报 100%。
	if pct, ok := achievement.Percentile(10, 10, 1); !ok || pct >= 100 {
		t.Fatalf("Percentile(10,10) = %v,%v must stay below 100（越界输入不得产出 100%%）", pct, ok)
	}

	// 最小样本量边界：11 / 21 / 101（恰好足够 → 产出；差 1 → 不产出）。
	cases := []struct {
		total, minSample int
		wantOK           bool
		why              string
	}{
		{11, 11, true, "night 最小样本 11"},
		{10, 11, false, "night 差 1 人"},
		{21, 21, true, "off-peak 最小样本 21"},
		{20, 21, false, "off-peak 差 1 人"},
		{101, 101, true, "today-lucky 最小样本 101"},
		{100, 101, false, "today-lucky 差 1 人"},
	}
	for _, tc := range cases {
		// 取一个较高的 lessCount，确保"不产出"的原因是样本量而不是数值。
		less := tc.total * 95 / 100
		if _, ok := achievement.Percentile(less, tc.total, tc.minSample); ok != tc.wantOK {
			t.Errorf("Percentile(%d,%d,min=%d) ok = %v, want %v（%s）",
				less, tc.total, tc.minSample, ok, tc.wantOK, tc.why)
		}
	}
	// total=0 绝不能除零产出 100。
	if _, ok := achievement.Percentile(0, 0, 1); ok {
		t.Fatalf("Percentile(0,0) must not report a percentile")
	}
}

// fakeStore 是 achievement.Store 的内存实现，按 G `0 的幂等契约工作：
// 主键 (user, key)，首次 unlocked_at 为准，progress 只增，rule_version 取最新评估。
type fakeStore struct {
	rows map[string]achievement.Unlock
}

func newFakeStore() *fakeStore { return &fakeStore{rows: map[string]achievement.Unlock{}} }

func (f *fakeStore) UpsertUnlocks(ctx context.Context, userID string, unlocks []achievement.Unlock) error {
	for _, unlock := range unlocks {
		key := unlock.Key
		if existing, ok := f.rows[key]; ok {
			if existing.Progress > unlock.Progress {
				unlock.Progress = existing.Progress
			}
			unlock.UnlockedAt = existing.UnlockedAt // 首次为准
		}
		f.rows[key] = unlock
	}
	return nil
}

func (f *fakeStore) ListUnlocks(ctx context.Context, userID string) ([]achievement.Unlock, error) {
	out := make([]achievement.Unlock, 0, len(f.rows))
	for _, row := range f.rows {
		out = append(out, row)
	}
	return out, nil
}

// TestUnlockSyncIsIdempotent 覆盖 G `0「写入幂等；unlocked_at 首次为准」。
func TestUnlockSyncIsIdempotent(t *testing.T) {
	store := newFakeStore()
	first := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	svc := achievement.NewService(store, func() time.Time { return first })

	signals := achievement.Signals{TotalAC: 120, PlatformCount: 3}
	if _, err := svc.Sync(context.Background(), "user-1", signals); err != nil {
		t.Fatalf("first Sync: %v", err)
	}
	firstRun := make(map[string]achievement.Unlock, len(store.rows))
	for key, row := range store.rows {
		firstRun[key] = row
	}
	if len(firstRun) == 0 {
		t.Fatalf("expected some unlocks for TotalAC=120/PlatformCount=3")
	}

	// 第二次评估（时钟前进）：已解锁集合不变、unlocked_at 保持首次、progress 不回退。
	later := first.Add(72 * time.Hour)
	svc = achievement.NewService(store, func() time.Time { return later })
	if _, err := svc.Sync(context.Background(), "user-1", signals); err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if len(store.rows) != len(firstRun) {
		t.Fatalf("unlock rows = %d after second run, want %d（重复评估不得重复写）", len(store.rows), len(firstRun))
	}
	for key, before := range firstRun {
		after := store.rows[key]
		if !after.UnlockedAt.Equal(before.UnlockedAt) {
			t.Errorf("%s: unlocked_at = %v, want first unlock time %v", key, after.UnlockedAt, before.UnlockedAt)
		}
		if after.Progress < before.Progress {
			t.Errorf("%s: progress went backwards (%d < %d)", key, after.Progress, before.Progress)
		}
		if after.RuleVersion < before.RuleVersion {
			t.Errorf("%s: rule_version regressed (%d < %d)", key, after.RuleVersion, before.RuleVersion)
		}
	}
}

// TestUnlockThresholdBoundaries 覆盖"达成/未达成/阈值边界"三组（抽 6 条代表规则）。
func TestUnlockThresholdBoundaries(t *testing.T) {
	cases := []struct {
		key      string
		signals  achievement.Signals
		unlocked bool
		progress int
		why      string
	}{
		{"first-ac", achievement.Signals{TotalAC: 0}, false, 0, "0 AC 未达成"},
		{"first-ac", achievement.Signals{TotalAC: 1}, true, 1, "1 AC 恰好达成"},
		{"hundred-ac", achievement.Signals{TotalAC: 99}, false, 99, "99 AC 差 1"},
		{"hundred-ac", achievement.Signals{TotalAC: 100}, true, 100, "100 AC 恰好达成"},
		{"oj-wanderer", achievement.Signals{PlatformCount: 2}, false, 2, "2 平台差 1"},
		{"oj-wanderer", achievement.Signals{PlatformCount: 3}, true, 3, "3 平台恰好达成"},
		{"daily-board-sweep", achievement.Signals{MaxDailyAC: 19}, false, 19, "单日 19 AC 差 1"},
		{"daily-board-sweep", achievement.Signals{MaxDailyAC: 20}, true, 20, "单日 20 AC 恰好达成"},
		{"compiler-victim", achievement.Signals{TotalCE: 10}, true, 10, "CE=10 恰好达成"},
		{"amnesia", achievement.Signals{PasswordChangeCount: 10}, false, 10, "改密 10 次不达成（需 >10）"},
		{"amnesia", achievement.Signals{PasswordChangeCount: 11}, true, 11, "改密 11 次达成"},
	}
	for _, tc := range cases {
		results := achievement.EvaluateAll(tc.signals)
		var found *achievement.Result
		for i := range results {
			if results[i].Key == tc.key {
				found = &results[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("%s: not found in EvaluateAll", tc.key)
		}
		if found.Unlocked != tc.unlocked {
			t.Errorf("%s: unlocked = %v, want %v（%s）", tc.key, found.Unlocked, tc.unlocked, tc.why)
		}
		if found.Unlocked && tc.progress > 0 && found.Progress != tc.progress {
			t.Errorf("%s: progress = %d, want %d（%s）", tc.key, found.Progress, tc.progress, tc.why)
		}
	}
}

// TestRuleVersionIsStable 覆盖 rule_version 的稳定性（前端据此判断是否需要刷新）。
func TestRuleVersionIsStable(t *testing.T) {
	if achievement.RuleVersionName == "" {
		t.Fatalf("RuleVersionName must not be empty")
	}
	if achievement.RuleVersion <= 0 {
		t.Fatalf("RuleVersion = %d, want a positive integer", achievement.RuleVersion)
	}
	results := achievement.EvaluateAll(achievement.Signals{})
	for _, result := range results {
		if result.RuleVersion != achievement.RuleVersion {
			t.Fatalf("%s: rule_version = %d, want %d", result.Key, result.RuleVersion, achievement.RuleVersion)
		}
	}
}
