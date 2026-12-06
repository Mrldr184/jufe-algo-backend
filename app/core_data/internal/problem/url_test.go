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
