package service

import (
	"strings"
	"testing"
)

// TestSpiderCacheKeys_AreExactKeysOnly 锁定抓取后的缓存失效清单：
// 只允许精准 key（不出现 SCAN 通配符），且必须包含 lastSubmitTime 的用户视图与全站视图。
func TestSpiderCacheKeys_AreExactKeysOnly(t *testing.T) {
	keys := spiderCacheKeys(42)

	want := []string{
		"core:submit_log:user:42",
		"core:submit_log:user:-1",
		"user:42:lastSubmitTime",
		"user:-1:lastSubmitTime",
		"statistic:period:42",
		"statistic:period:-1",
		"statistic:platform-period:42",
		"statistic:platform-period:-1",
		"core:contest_log:user:42",
	}
	got := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		if strings.ContainsAny(key, "*?[]") {
			t.Fatalf("缓存失效清单不允许通配符（会导致全库 SCAN）: %q", key)
		}
		if _, dup := got[key]; dup {
			t.Fatalf("缓存 key 重复: %q", key)
		}
		got[key] = struct{}{}
	}
	for _, key := range want {
		if _, ok := got[key]; !ok {
			t.Fatalf("缓存失效清单缺少精准 key %q: %v", key, keys)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("缓存失效清单数量 = %d, want %d: %v", len(got), len(want), keys)
	}
}
