package domain_test

// 牛客用户名的规范值（08 §2.6-1 / 08 §5.1）：抓取 URL 是
// /acm/contest/profile/{uid}/practice-coding，所以「用户名」必须是数字 uid。
// 绑定页允许直接粘贴个人主页链接（含尾随路径 / query），服务端取其中的数字 id
// 落库；昵称、空串、超长都拒绝。其它平台保持 1..64 的不透明字符串。

import (
	"strings"
	"testing"

	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/platform/problem"
)

func TestNowCoderUsernameAcceptance(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "bare id", input: "1234567", want: "1234567"},
		{name: "single digit", input: "1", want: "1"},
		{name: "20 digits", input: strings.Repeat("9", 20), want: strings.Repeat("9", 20)},
		{name: "padded id", input: "  1234567  ", want: "1234567"},
		{name: "profile link", input: "https://ac.nowcoder.com/acm/contest/profile/1234567", want: "1234567"},
		{name: "profile link with sub path", input: "https://ac.nowcoder.com/acm/contest/profile/1234567/practice-coding", want: "1234567"},
		{name: "profile link with query", input: "https://ac.nowcoder.com/acm/contest/profile/7654321?from=share", want: "7654321"},
		{name: "users link", input: "https://www.nowcoder.com/users/24681012", want: "24681012"},
		{name: "scheme-less host", input: "ac.nowcoder.com/acm/contest/profile/13579", want: "13579"},
		{name: "path only", input: "/acm/contest/profile/24680/practice-coding", want: "24680"},
		{name: "upper case path", input: "https://ac.nowcoder.com/ACM/Contest/PROFILE/112233", want: "112233"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := domain.NormalizeUsername("NOWCODER", tc.input)
			if err != nil {
				t.Fatalf("NormalizeUsername(%q) = %v，want %q", tc.input, err, tc.want)
			}
			if got != tc.want {
				t.Fatalf("NormalizeUsername(%q) = %q，want %q", tc.input, got, tc.want)
			}
			if err := domain.ValidateUsername("NOWCODER", got); err != nil {
				t.Fatalf("规范化结果 %q 必须通过校验: %v", got, err)
			}
		})
	}
}

func TestNowCoderUsernameRejection(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
	}{
		{name: "nickname", input: "alice"},
		{name: "chinese nickname", input: "牛客昵称"},
		{name: "id with letter suffix", input: "123abc"},
		{name: "empty", input: ""},
		{name: "spaces only", input: "   "},
		{name: "21 digits", input: strings.Repeat("9", 21)},
		{name: "link without id", input: "https://ac.nowcoder.com/acm/contest/profile/"},
		{name: "foreign host with digits", input: "https://example.com/acm/contest/profile/1234567"},
		{name: "scheme-less foreign host", input: "example.com/acm/contest/profile/1234567"},
		{name: "full-width digits", input: "１２３４５６７"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := domain.NormalizeUsername("NOWCODER", tc.input)
			if err == nil {
				t.Fatalf("NormalizeUsername(%q) 应拒绝（牛客必须是数字 uid）", tc.input)
			}
			boundary := problem.AsError(err)
			if boundary == nil || boundary.Status != 400 || boundary.Code != problem.InvalidArgument {
				t.Fatalf("问题体 = %+v，want 400 INVALID_ARGUMENT", boundary)
			}
			if !strings.Contains(boundary.Detail, "牛客需要填数字 ID") ||
				!strings.Contains(boundary.Detail, "不是昵称") {
				t.Fatalf("错误文案 = %q，必须说明牛客要数字 ID、不是昵称", boundary.Detail)
			}
			if err := domain.ValidateUsername("NOWCODER", tc.input); err == nil {
				t.Fatalf("ValidateUsername(%q) 也必须拒绝", tc.input)
			}
		})
	}
}

func TestOtherPlatformsKeepOpaqueHandles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		platform string
		input    string
		want     string
	}{
		{platform: "CODEFORCES", input: "  Tourist  ", want: "Tourist"}, // 大小写保留
		{platform: "CODEFORCES", input: "pavel.k", want: "pavel.k"},
		{platform: "ATCODER", input: "some_user", want: "some_user"},
		// 其它平台不解析链接：粘贴什么都按不透明字符串（1..64）处理，行为不变。
		{platform: "ATCODER", input: "https://atcoder.jp/users/abc", want: "https://atcoder.jp/users/abc"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.platform+"/"+tc.input, func(t *testing.T) {
			t.Parallel()
			got, err := domain.NormalizeUsername(tc.platform, tc.input)
			if err != nil {
				t.Fatalf("NormalizeUsername(%s,%q) = %v，want %q", tc.platform, tc.input, err, tc.want)
			}
			if got != tc.want {
				t.Fatalf("NormalizeUsername(%s,%q) = %q，want %q（不得改写其它平台 handle）",
					tc.platform, tc.input, got, tc.want)
			}
		})
	}
	if err := domain.ValidateUsername("CODEFORCES", strings.Repeat("a", 65)); err == nil {
		t.Fatal("其它平台仍应拒绝 65 字符")
	}
}
