package domain_test

// 牛客用户名的规范值（《用户与登录》 / 《数据从哪里来》）：抓取 URL 是
// /acm/contest/profile/{uid}/practice-coding，所以「用户名」必须是数字 uid。
// 绑定页允许直接粘贴个人主页链接（含尾随路径 / query），服务端取其中的数字 id
// 落库；昵称、空串、超长都拒绝。其它平台保持 trim 后的不透明 handle，但同样必须
// 通过公开投影的 handle 规则（无空白/控制字符/BOM，力扣限字母数字下划线连字符）。

import (
	"strings"
	"testing"

	"jufe-algo/internal/ojcatalog"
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
			if err := domain.ValidateUsername(tc.platform, tc.input); err != nil {
				t.Fatalf("ValidateUsername(%s,%q) = %v，want nil", tc.platform, tc.input, err)
			}
		})
	}
	_, err := domain.NormalizeUsername("CODEFORCES", strings.Repeat("a", 65))
	boundary := problem.AsError(err)
	if boundary == nil || boundary.Status != 400 || boundary.Code != problem.InvalidArgument ||
		!strings.Contains(boundary.Detail, "1..64") {
		t.Fatalf("65 字符绑定问题体 = %+v，want 400 INVALID_ARGUMENT 且说明 1..64", boundary)
	}
}

func TestServerBindingsRejectDirtyHandles(t *testing.T) {
	t.Parallel()
	rejected := []struct {
		name, platform, input, detailPart string
	}{
		{"codeforces internal space", "CODEFORCES", "bad name", "不允许"},
		{"codeforces internal tab", "CODEFORCES", "bad\tname", "不允许"},
		{"codeforces control", "CODEFORCES", "bad\x01name", "不允许"},
		{"codeforces bom", "CODEFORCES", "\ufeffTourist", "不允许"},
		{"codeforces overlong", "CODEFORCES", strings.Repeat("a", 65), "1..64"},
		{"codeforces 33 emoji", "CODEFORCES", strings.Repeat("😀", 33), "1..64"},
		{"leetcode slash", "LEETCODE", "lee/code", "不允许"},
		{"leetcode dot", "LEETCODE", "lee.code", "不允许"},
		{"leetcode space", "LEETCODE", "lee code", "不允许"},
		{"leetcode non-ascii", "LEETCODE", "李扣", "不允许"},
		{"leetcode overlong", "LEETCODE", strings.Repeat("b", 65), "1..64"},
	}
	for _, tc := range rejected {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := domain.NormalizeUsername(tc.platform, tc.input)
			boundary := problem.AsError(err)
			if boundary == nil || boundary.Status != 400 || boundary.Code != problem.InvalidArgument ||
				!strings.Contains(boundary.Detail, tc.detailPart) {
				t.Fatalf("NormalizeUsername(%s,%q) 问题体 = %+v，want 400 INVALID_ARGUMENT 含 %q",
					tc.platform, tc.input, boundary, tc.detailPart)
			}
			validateErr := domain.ValidateUsername(tc.platform, tc.input)
			if validateBoundary := problem.AsError(validateErr); validateBoundary == nil ||
				validateBoundary.Status != boundary.Status || validateBoundary.Code != boundary.Code ||
				validateBoundary.Detail != boundary.Detail {
				t.Fatalf("ValidateUsername(%s,%q) = %+v，与 NormalizeUsername %+v 不一致",
					tc.platform, tc.input, validateBoundary, boundary)
			}
		})
	}
}

func TestAcceptedHandlesStayVisibleToPublicProjection(t *testing.T) {
	t.Parallel()
	cases := []struct {
		platform, input, want string
	}{
		{"CODEFORCES", "  Tourist  ", "Tourist"},
		{"CODEFORCES", "pavel.k", "pavel.k"},
		{"CODEFORCES", strings.Repeat("😀", 32), strings.Repeat("😀", 32)},
		{"LEETCODE", "A-b_9", "A-b_9"},
		{"NOWCODER", "  1234567  ", "1234567"},
		{"NOWCODER", "https://ac.nowcoder.com/acm/contest/profile/24680/practice-coding", "24680"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.platform+"/"+tc.input, func(t *testing.T) {
			t.Parallel()
			got, err := domain.NormalizeUsername(tc.platform, tc.input)
			if err != nil || got != tc.want {
				t.Fatalf("NormalizeUsername(%s,%q) = %q/%v，want %q", tc.platform, tc.input, got, err, tc.want)
			}
			if err := domain.ValidateUsername(tc.platform, tc.input); err != nil {
				t.Fatalf("ValidateUsername(%s,%q) = %v，want nil", tc.platform, tc.input, err)
			}
			public, ok := ojcatalog.PublicHandle(tc.platform, got)
			if !ok || public != tc.want {
				t.Fatalf("写入 %q 后被 PublicHandle 隐藏：(%q,%v)", got, public, ok)
			}
		})
	}
}
