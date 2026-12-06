package problem

import "testing"

func TestUnifyKey(t *testing.T) {
	tests := []struct {
		name     string
		platform Platform
		raw      string
		want     string
	}{
		{"CF 无连字符", CodeForces, "1679B", "1679-B"},
		{"CF 小写题号", CodeForces, "1679-b", "1679-B"},
		{"CF 规范题号", CodeForces, "1679-B", "1679-B"},
		{"CF 旧版含题名", CodeForces, "1-A Game", "1-A"},
		{"CF 旧版含题名小写", CodeForces, "1-a Game", "1-A"},
		{"CF acmsguru 保持", CodeForces, "acmsguru-108", "acmsguru-108"},
		{"CF 单位数 contest", CodeForces, "4a", "4-A"},
		{"CF 空串", CodeForces, "   ", ""},
		{"AtCoder 小写", AtCoder, "abc372_C", "abc372_c"},
		{"AtCoder 带题名", AtCoder, "abc372_c 三数之和", "abc372_c"},
		{"NowCoder 旧版含题名", NowCoder, "21301 牛客练习赛 1", "21301"},
		{"NowCoder 纯数字", NowCoder, " 1001 ", "1001"},
		{"Luogu 小写", LuoGu, "p1001", "P1001"},
		{"Luogu 带题名", LuoGu, "P1001 采药", "P1001"},
		{"Luogu SP 前缀", LuoGu, "sp123", "SP123"},
		{"Luogu B 前缀", LuoGu, "b2001", "B2001"},
		{"Luogu AT 远程评测", LuoGu, "AT_abc372_c", "AT_abc372_c"},
		{"Luogu AT 小写前缀", LuoGu, "at_abc372_c", "AT_abc372_c"},
		{"QOJ 去 #", QOJ, "#1000", "1000"},
		{"QOJ 空白", QOJ, " 1000 ", "1000"},
		{"LeetCode slug 小写", LeetCode, "Two-Sum", "two-sum"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := UnifyKey(tt.platform, tt.raw); got != tt.want {
				t.Fatalf("UnifyKey(%s, %q) = %q, want %q", tt.platform, tt.raw, got, tt.want)
			}
		})
	}
}

func TestUnifyKeyIdempotent(t *testing.T) {
	cases := []struct {
		platform Platform
		raw      string
	}{
		{CodeForces, "1679B"},
		{CodeForces, "1-A Game"},
		{AtCoder, "abc372_C"},
		{LuoGu, "p1001"},
		{QOJ, "#1000"},
		{LeetCode, "Two-Sum"},
	}
	for _, c := range cases {
		once := UnifyKey(c.platform, c.raw)
		twice := UnifyKey(c.platform, once)
		if once != twice {
			t.Fatalf("UnifyKey 非幂等：%s %q -> %q -> %q", c.platform, c.raw, once, twice)
		}
	}
}
