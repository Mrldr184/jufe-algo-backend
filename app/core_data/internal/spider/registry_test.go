package spider

import "testing"

type stubProvider struct {
	name string
}

func (p stubProvider) Name() string { return p.name }

func TestGetCanonicalizesPlatformName(t *testing.T) {
	Register(stubProvider{name: CodeForces})
	for _, input := range []string{"CodeForces", "codeforces", "Codeforces", "  CODEFORCES  "} {
		p, ok := Get(input)
		if !ok || p.Name() != CodeForces {
			t.Fatalf("Get(%q) = (%v,%v), want CodeForces provider", input, p, ok)
		}
	}
	if _, ok := Get(""); ok {
		t.Fatal("Get(\"\") should miss")
	}
	if _, ok := Get("LeetCode"); ok {
		t.Fatal("Get(\"LeetCode\") should miss")
	}
}

func TestRegisterCanonicalizesPlatformName(t *testing.T) {
	Register(stubProvider{name: "atcoder"})
	p, ok := Get("AtCoder")
	if !ok || p.Name() != "atcoder" {
		t.Fatalf("Get(\"AtCoder\") = (%v,%v), want provider registered under alias", p, ok)
	}
}
