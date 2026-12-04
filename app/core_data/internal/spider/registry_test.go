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
	if _, ok := Get("UnknownOJ"); ok {
		t.Fatal("Get(\"UnknownOJ\") should miss")
	}
}

func TestRegisterCanonicalizesPlatformName(t *testing.T) {
	Register(stubProvider{name: "atcoder"})
	p, ok := Get("AtCoder")
	if !ok || p.Name() != "atcoder" {
		t.Fatalf("Get(\"AtCoder\") = (%v,%v), want provider registered under alias", p, ok)
	}
}

// fakeCredentialProvider 模拟依赖服务端凭据的 Provider（如洛谷/QOJ）。
type fakeCredentialProvider struct {
	name       string
	hasCredits bool
}

func (p fakeCredentialProvider) Name() string               { return p.name }
func (p fakeCredentialProvider) HasServerCredentials() bool { return p.hasCredits }

// TestIsServerSyncEnabled 锁死“平台是否具备服务端自动抓取能力”的唯一真相源语义：
// 洛谷 / QOJ 硬禁用（无视 oj.env 凭据）、无凭据平台返回 false、免登/未注册平台返回 true、未知平台返回 false。
func TestIsServerSyncEnabled(t *testing.T) {
	// 即使配置了洛谷/QOJ 服务端凭据，也必须继续禁用（D9：不依赖 oj.env）。
	t.Setenv("LUOGU_USERNAME", "bot")
	t.Setenv("LUOGU_PASSWORD", "secret")
	t.Setenv("QOJ_USERNAME", "bot")
	t.Setenv("QOJ_PASSWORD", "secret")
	if _, ok := Get(CodeForces); !ok {
		Register(stubProvider{name: CodeForces}) // 免登平台：未实现 CredentialsChecker
	}
	if _, ok := Get(LuoGu); !ok {
		Register(fakeCredentialProvider{name: LuoGu, hasCredits: false})
	}
	if _, ok := Get(QOJ); !ok {
		Register(fakeCredentialProvider{name: QOJ, hasCredits: true})
	}

	cases := []struct {
		name     string
		platform string
		want     bool
	}{
		{name: "未实现 CredentialsChecker 的免登平台", platform: CodeForces, want: true},
		{name: "大小写/首尾空格归一后判定", platform: "  codeforces  ", want: true},
		{name: "洛谷硬禁用（即使有凭据）", platform: LuoGu, want: false},
		{name: "洛谷别名归一后仍禁用", platform: "luogu", want: false},
		{name: "QOJ 硬禁用（即使有凭据）", platform: QOJ, want: false},
		{name: "未注册但受支持的平台按服务端抓取处理", platform: NowCoder, want: true},
		{name: "未知平台", platform: "UnknownOJ", want: false},
		{name: "空字符串", platform: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsServerSyncEnabled(tc.platform); got != tc.want {
				t.Fatalf("IsServerSyncEnabled(%q) = %v, want %v", tc.platform, got, tc.want)
			}
		})
	}
}

// TestDisabledServerSyncPlatforms 锁死 D9 的禁用清单恰好是洛谷 + QOJ。
func TestDisabledServerSyncPlatforms(t *testing.T) {
	if len(DisabledServerSyncPlatforms) != 2 {
		t.Fatalf("禁用平台数量 = %d, want 2（LuoGu + QOJ）", len(DisabledServerSyncPlatforms))
	}
	for _, name := range []string{LuoGu, QOJ} {
		if _, ok := DisabledServerSyncPlatforms[name]; !ok {
			t.Fatalf("DisabledServerSyncPlatforms 缺少 %q", name)
		}
	}
}
