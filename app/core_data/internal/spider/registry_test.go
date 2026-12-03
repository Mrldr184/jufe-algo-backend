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
// 规范名归一、无凭据平台返回 false、免登/未注册平台返回 true、未知平台返回 false。
func TestIsServerSyncEnabled(t *testing.T) {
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
		{name: "无服务端凭据平台", platform: LuoGu, want: false},
		{name: "别名归一后判定", platform: "luogu", want: false},
		{name: "有服务端凭据平台", platform: QOJ, want: true},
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
