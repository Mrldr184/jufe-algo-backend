package spider

import "testing"

func TestCanonicalPlatform(t *testing.T) {
	cases := map[string]string{
		"CodeForces":     "CodeForces",
		"codeforces":     "CodeForces",
		"Codeforces":     "CodeForces",
		"  CODEFORCES  ": "CodeForces",
		"AtCoder":        "AtCoder",
		"atcoder":        "AtCoder",
		"NowCoder":       "NowCoder",
		"nowcoder":       "NowCoder",
		"LuoGu":          "LuoGu",
		"luogu":          "LuoGu",
		"QOJ":            "QOJ",
		"qoj":            "QOJ",
	}
	for input, want := range cases {
		got, ok := CanonicalPlatform(input)
		if !ok || got != want {
			t.Fatalf("CanonicalPlatform(%q) = (%q,%v), want (%q,true)", input, got, ok, want)
		}
	}

	for _, input := range []string{"", "  ", "LeetCode", "CodeForcesX", "牛客"} {
		if got, ok := CanonicalPlatform(input); ok {
			t.Fatalf("CanonicalPlatform(%q) = (%q,true), want ok=false", input, got)
		}
	}
}
