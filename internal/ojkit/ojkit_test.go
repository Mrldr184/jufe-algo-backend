package ojkit

import (
	"strings"
	"testing"
)

func TestPlatformOf(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in   string
		want Platform
		ok   bool
	}{
		{"CodeForces", CodeForces, true},
		{"codeforces", CodeForces, true},
		{"  CFD  ", "", false},
		{"CF", CodeForces, true},
		{"atcoder", AtCoder, true},
		{"AtCoder ", AtCoder, true},
		{"nowcoder", NowCoder, true},
		{"牛客", NowCoder, true},
		{"luogu", LuoGu, true},
		{"洛谷", LuoGu, true},
		{"qoj", QOJ, true},
		{"leetcode", LeetCode, true},
		{"leetcode-cn", LeetCode, true},
		{"力扣", LeetCode, true},
		{"", "", false},
		{"kattis", "", false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			got, ok := PlatformOf(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("PlatformOf(%q) = %q/%v, want %q/%v", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestCanonicalKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		p    Platform
		in   string
		want string
		ok   bool
	}{
		{"CF compact", CodeForces, "1679B", "1679-B", true},
		{"CF dashed", CodeForces, "1679-B", "1679-B", true},
		{"CF lowercase", CodeForces, "1679-b", "1679-B", true},
		{"CF spaces", CodeForces, "  1679-A  ", "1679-A", true},
		{"CF full width", CodeForces, "１６７９Ｂ", "1679-B", true},
		{"CF digit suffix", CodeForces, "1679b1", "1679-B1", true},
		{"CF acmsguru kept", CodeForces, "acmsguru-108", "acmsguru-108", true},
		{"CF bare contest", CodeForces, "1679", "1679", true},
		{"AtCoder lower", AtCoder, "abc372_C", "abc372_c", true},
		{"AtCoder upper input", AtCoder, "ABC372_C", "abc372_c", true},
		{"AtCoder spaces", AtCoder, "  abc372_c ", "abc372_c", true},
		{"NowCoder with title", NowCoder, "21301 两数之和", "21301", true},
		{"NowCoder numeric", NowCoder, "21301", "21301", true},
		{"Luogu upper", LuoGu, "p1001", "P1001", true},
		{"Luogu sp", LuoGu, "sp123", "SP123", true},
		{"Luogu AT remote", LuoGu, "at_abc372_c", "AT_abc372_c", true},
		{"QOJ hash", QOJ, "#1000", "1000", true},
		{"QOJ numeric", QOJ, "1000", "1000", true},
		{"QOJ non numeric", QOJ, "abc", "ABC", true},
		{"LeetCode slug", LeetCode, "Two-Sum", "two-sum", true},
		{"LeetCode spaces", LeetCode, "  two-sum  ", "two-sum", true},
		{"empty", CodeForces, "   ", "", false},
		{"unknown platform", Platform("kattis"), "1000", "", false},
		{"CJK key rejected", CodeForces, "题目1000", "", false},
		{"NUL byte rejected", CodeForces, "1679-B\x00", "", false},
		{"too long", CodeForces, strings.Repeat("a", 121), "", false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := CanonicalKey(tc.p, tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("CanonicalKey(%q,%q) = %q/%v, want %q/%v", tc.p, tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		p    Platform
		key  string
		want string
		ok   bool
	}{
		{"CF problem", CodeForces, "1679B", "https://codeforces.com/problemset/problem/1679/B", true},
		{"CF dashed", CodeForces, "1679-B", "https://codeforces.com/problemset/problem/1679/B", true},
		{"CF digit suffix", CodeForces, "1679-B1", "https://codeforces.com/problemset/problem/1679/B1", true},
		{"CF acmsguru has no page", CodeForces, "acmsguru-108", "", false},
		{"CF bare contest has no page", CodeForces, "1679", "", false},
		{"AtCoder task", AtCoder, "abc372_C", "https://atcoder.jp/contests/abc372/tasks/abc372_c", true},
		{"AtCoder arc", AtCoder, "arc123_a", "https://atcoder.jp/contests/arc123/tasks/arc123_a", true},
		{"AtCoder dp", AtCoder, "dp_a", "https://atcoder.jp/contests/dp/tasks/dp_a", true},
		{"AtCoder non task id", AtCoder, "abc", "", false},
		{"NowCoder", NowCoder, "21301", "https://ac.nowcoder.com/acm/problem/21301", true},
		{"NowCoder title stripped", NowCoder, "21301 题名", "https://ac.nowcoder.com/acm/problem/21301", true},
		{"NowCoder non numeric", NowCoder, "abc", "", false},
		{"Luogu P", LuoGu, "p1001", "https://www.luogu.com.cn/problem/P1001", true},
		{"Luogu B", LuoGu, "B2001", "https://www.luogu.com.cn/problem/B2001", true},
		{"Luogu SP", LuoGu, "sp123", "https://www.luogu.com.cn/problem/SP123", true},
		{"Luogu AT remote", LuoGu, "at_abc372_c", "https://www.luogu.com.cn/problem/AT_abc372_c", true},
		{"Luogu other prefix", LuoGu, "CF1000A", "", false},
		{"QOJ numeric", QOJ, "1000", "https://qoj.ac/problem/1000", true},
		{"QOJ hash", QOJ, "#1000", "https://qoj.ac/problem/1000", true},
		{"QOJ non numeric", QOJ, "ABC", "", false},
		{"LeetCode", LeetCode, "Two-Sum", "https://leetcode.cn/problems/two-sum/", true},
		{"LeetCode spaces", LeetCode, "  two-sum  ", "https://leetcode.cn/problems/two-sum/", true},
		{"empty key", CodeForces, "  ", "", false},
		{"unknown platform", Platform("kattis"), "1000", "", false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := URL(tc.p, tc.key)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("URL(%q,%q) = %q/%v, want %q/%v", tc.p, tc.key, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestParseURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		p    Platform
		key  string
		ok   bool
	}{
		{"CF problemset", "https://codeforces.com/problemset/problem/1679/B", CodeForces, "1679-B", true},
		{"CF contest path", "codeforces.com/contest/1679/problem/B", CodeForces, "1679-B", true},
		{"CF mirror", "https://m1.codeforces.com/problemset/problem/4/A", CodeForces, "4-A", true},
		{"CF contest page", "https://codeforces.com/contest/1679", "", "", false},
		{"CF gym", "https://codeforces.com/gym/102012/problem/A", "", "", false},
		{"AtCoder", "https://atcoder.jp/contests/abc372/tasks/abc372_c", AtCoder, "abc372_c", true},
		{"NowCoder", "https://ac.nowcoder.com/acm/problem/21301", NowCoder, "21301", true},
		{"Luogu", "https://www.luogu.com.cn/problem/p1001", LuoGu, "P1001", true},
		{"QOJ", "https://qoj.ac/problem/1000", QOJ, "1000", true},
		{"LeetCode", "https://leetcode.cn/problems/two-sum/", LeetCode, "two-sum", true},
		{"unknown host", "https://example.com/problem/1", "", "", false},
		{"not a URL", "1679B", "", "", false},
		{"empty", "", "", "", false},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, key, ok := ParseURL(tc.in)
			if ok != tc.ok || p != tc.p || key != tc.key {
				t.Fatalf("ParseURL(%q) = %q/%q/%v, want %q/%q/%v", tc.in, p, key, ok, tc.p, tc.key, tc.ok)
			}
		})
	}
}

func TestPlatformsAndTaskAllowlist(t *testing.T) {
	t.Parallel()
	if got := len(Platforms()); got != 6 {
		t.Fatalf("Platforms() len = %d, want 6", got)
	}
	if !IsTaskProblemPlatform(CodeForces) || !IsTaskProblemPlatform(AtCoder) ||
		!IsTaskProblemPlatform(NowCoder) || !IsTaskProblemPlatform(LuoGu) || !IsTaskProblemPlatform(QOJ) {
		t.Fatal("stats platforms must be task-problem platforms")
	}
	if IsTaskProblemPlatform(LeetCode) {
		t.Fatal("LeetCode must not back problem-type tasks (no full submission stream)")
	}
	if IsTaskProblemPlatform(Platform("kattis")) {
		t.Fatal("unknown platform accepted as task platform")
	}
}

func TestUniquenessBoundary(t *testing.T) {
	t.Parallel()
	same := [][2]string{{"1679B", "1679-B"}, {"1679-b", " 1679-B "}, {"１６７９Ｂ", "1679-B"}}
	for _, pair := range same {
		a, _ := CanonicalKey(CodeForces, pair[0])
		b, _ := CanonicalKey(CodeForces, pair[1])
		if a != b {
			t.Fatalf("expected same canonical key: %q vs %q -> %q vs %q", pair[0], pair[1], a, b)
		}
	}
	// Sub-problems and cross-platform duplicates are NOT the same problem.
	a, _ := CanonicalKey(CodeForces, "1679-A")
	b, _ := CanonicalKey(CodeForces, "1679-A1")
	if a == b {
		t.Fatal("1679-A and 1679-A1 collapsed; range suffix must keep keys distinct")
	}
	cf := CodeForces
	luogu := LuoGu
	keyA, _ := CanonicalKey(cf, "1679-A")
	keyB, _ := CanonicalKey(luogu, "AT_abc372_c")
	if cf == luogu || keyA == keyB {
		t.Fatal("cross-platform records must stay distinct")
	}
}
