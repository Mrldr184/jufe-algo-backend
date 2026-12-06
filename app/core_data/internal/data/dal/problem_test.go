package dal

import (
	"strings"
	"testing"
)

func TestLegacyKeyPrefixes(t *testing.T) {
	keys := []string{"1679-B", "104468-A"}
	cf := legacyKeyPrefixes("CodeForces", keys)
	if len(cf) != 2 || cf[0] != "1679-B %" || cf[1] != "104468-A %" {
		t.Fatalf("CF 前缀错误: %v", cf)
	}
	nc := legacyKeyPrefixes("NowCoder", []string{"21301"})
	if len(nc) != 1 || nc[0] != "21301 %" {
		t.Fatalf("牛客前缀错误: %v", nc)
	}
	for _, platform := range []string{"AtCoder", "LuoGu", "QOJ", "LeetCode"} {
		if got := legacyKeyPrefixes(platform, keys); got != nil {
			t.Fatalf("%s 不应生成 LIKE 前缀: %v", platform, got)
		}
	}
	if got := legacyKeyPrefixes("CodeForces", []string{"", "  "}); len(got) != 0 {
		t.Fatalf("空 key 不应生成前缀: %v", got)
	}
}

func TestNormalizeLookupKeys(t *testing.T) {
	got := normalizeLookupKeys([]string{" 1679-B ", "1679-B", "", "abc372_c"})
	if len(got) != 2 || got[0] != "1679-B" || got[1] != "abc372_c" {
		t.Fatalf("归一化结果错误: %v", got)
	}
	many := make([]string, 0, 300)
	for i := 0; i < 300; i++ {
		many = append(many, "k")
	}
	if len(normalizeLookupKeys(many)) != 1 {
		t.Fatal("重复 key 应去重")
	}
}

func TestBuildLegacyLookupQuery(t *testing.T) {
	query, args := buildLegacyLookupQuery("CodeForces", []string{"1679-B", "104468-A"}, 42)
	for _, needle := range []string{"IN (?,?)", "problem_key LIKE ?", "GROUP BY problem_key", "BOOL_OR(user_id = ?)"} {
		if !strings.Contains(query, needle) {
			t.Fatalf("SQL 缺少 %q: %s", needle, query)
		}
	}
	if len(args) != 6 {
		t.Fatalf("参数数 = %d, want 6: %v", len(args), args)
	}
	if args[0] != int64(42) || args[1] != "CodeForces" || args[2] != "1679-B" || args[3] != "104468-A" ||
		args[4] != "1679-B %" || args[5] != "104468-A %" {
		t.Fatalf("参数顺序错误: %v", args)
	}
	// 其他平台不生成 LIKE，参数 = userID + platform + keys。
	query, args = buildLegacyLookupQuery("AtCoder", []string{"abc372_c"}, 0)
	if strings.Contains(query, "LIKE") {
		t.Fatalf("AtCoder 不应出现 LIKE: %s", query)
	}
	if len(args) != 3 {
		t.Fatalf("AtCoder 参数数 = %d, want 3: %v", len(args), args)
	}
}
