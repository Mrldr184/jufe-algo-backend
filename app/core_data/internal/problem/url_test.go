package problem

import "testing"

func TestURL(t *testing.T) {
	tests := []struct {
		name     string
		platform Platform
		key      string
		want     string
	}{
		{"CF 规范题号", CodeForces, "1679-B", "https://codeforces.com/problemset/problem/1679/B"},
		{"CF 未归一题号", CodeForces, "1679B", "https://codeforces.com/problemset/problem/1679/B"},
		{"CF 小写未归一", CodeForces, "4a", "https://codeforces.com/problemset/problem/4/A"},
		{"CF gym", CodeForces, "104468-A", "https://codeforces.com/gym/104468/problem/A"},
		{"CF acmsguru 留空", CodeForces, "acmsguru-108", ""},
		{"CF 非法 key 留空", CodeForces, "hello", ""},
		{"AtCoder 题号", AtCoder, "abc372_c", "https://atcoder.jp/contests/abc372/tasks/abc372_c"},
		{"AtCoder 大写题号", AtCoder, "ABC372_C", "https://atcoder.jp/contests/abc372/tasks/abc372_c"},
		{"AtCoder 非法 key 留空", AtCoder, "1000", ""},
		{"NowCoder 数字", NowCoder, "21301", "https://ac.nowcoder.com/acm/problem/21301"},
		{"NowCoder 非数字留空", NowCoder, "abc", ""},
		{"LuoGu 主站题号", LuoGu, "P1001", "https://www.luogu.com.cn/problem/P1001"},
		{"LuoGu 远程评测", LuoGu, "AT_abc372_c", "https://www.luogu.com.cn/problem/AT_abc372_c"},
		{"LuoGu 非法 key 留空", LuoGu, "hello", ""},
		{"QOJ 数字", QOJ, "1000", "https://qoj.ac/problem/1000"},
		{"QOJ 非数字留空", QOJ, "1000-A", ""},
		{"LeetCode slug", LeetCode, "two-sum", "https://leetcode.cn/problems/two-sum/"},
		{"LeetCode 空 slug", LeetCode, "   ", ""},
		{"未知平台留空", Platform("Unknown"), "1679-B", ""},
		{"空 key 留空", CodeForces, "", ""},
		{"前后空白", CodeForces, " 1679-B ", "https://codeforces.com/problemset/problem/1679/B"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := URL(tt.platform, tt.key); got != tt.want {
				t.Fatalf("URL(%s, %q) = %q, want %q", tt.platform, tt.key, got, tt.want)
			}
		})
	}
}

// TestURLLooseRules 覆盖 verifier P1-2：严格 textLink 解析失败后按 03 §4.6 宽松规则兜底。
func TestURLLooseRules(t *testing.T) {
	tests := []struct {
		name     string
		platform Platform
		key      string
		want     string
	}{
		{"AtCoder 无数字场次 dp_a", AtCoder, "dp_a", "https://atcoder.jp/contests/dp/tasks/dp_a"},
		{"AtCoder 复杂 taskId", AtCoder, "iroha2019_day1_a", "https://atcoder.jp/contests/iroha2019/tasks/iroha2019_day1_a"},
		{"AtCoder 未归一大小写", AtCoder, "ABC372_C", "https://atcoder.jp/contests/abc372/tasks/abc372_c"},
		{"LuoGu CF 远程评测前缀", LuoGu, "CF1000A", "https://www.luogu.com.cn/problem/CF1000A"},
		{"LuoGu CF 远程评测小写", LuoGu, "cf1000a", "https://www.luogu.com.cn/problem/CF1000A"},
		{"LuoGu 远程评测 AT", LuoGu, "AT_abc372_c", "https://www.luogu.com.cn/problem/AT_abc372_c"},
		{"NowCoder 带题名", NowCoder, "21301 牛客练习赛 1", "https://ac.nowcoder.com/acm/problem/21301"},
		{"QOJ 带 #", QOJ, "#1000", "https://qoj.ac/problem/1000"},
		{"LeetCode 大写 slug", LeetCode, "Two-Sum", "https://leetcode.cn/problems/two-sum/"},
		{"CF 宽松兜底", CodeForces, "1679B", "https://codeforces.com/problemset/problem/1679/B"},
		{"CF 前缀不是合法题号", CodeForces, "CF1000A", ""},
		{"acmsguru 仍留空", CodeForces, "acmsguru-108", ""},
		{"AtCoder 无下划线留空", AtCoder, "hello", ""},
		{"LuoGu 非法留空", LuoGu, "hello", ""},
		{"LuoGu 纯字母留空", LuoGu, "ABC", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := URL(tt.platform, tt.key); got != tt.want {
				t.Fatalf("URL(%s, %q) = %q, want %q", tt.platform, tt.key, got, tt.want)
			}
		})
	}
}
