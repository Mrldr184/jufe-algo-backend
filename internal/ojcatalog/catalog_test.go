package ojcatalog_test

import (
	"slices"
	"testing"

	"jufe-algo/internal/ojcatalog"
	"jufe-algo/internal/ojkit"
)

func TestCatalogOrderChannelsAndLimits(t *testing.T) {
	wantCodes := []string{"CODEFORCES", "ATCODER", "NOWCODER", "LUOGU", "QOJ", "LEETCODE"}
	all := ojcatalog.All()
	if len(all) != 6 {
		t.Fatalf("catalogue rows = %d, want 6", len(all))
	}
	if got := ojcatalog.Codes(); !slices.Equal(got, wantCodes) {
		t.Fatalf("Codes() = %v, want %v", got, wantCodes)
	}
	if got := ojcatalog.PluginCodes(); !slices.Equal(got, []string{"ATCODER", "LUOGU", "QOJ"}) {
		t.Fatalf("PluginCodes() = %v", got)
	}
	wantChannels := map[string]ojcatalog.Channel{
		"CODEFORCES": ojcatalog.ChannelServer, "NOWCODER": ojcatalog.ChannelServer, "LEETCODE": ojcatalog.ChannelServer,
		"ATCODER": ojcatalog.ChannelPlugin, "LUOGU": ojcatalog.ChannelPlugin, "QOJ": ojcatalog.ChannelPlugin,
	}
	wantLimits := map[string]ojcatalog.PluginLimits{
		"LUOGU":   {PerPage: 20, MaxPages: 500, MaxRecords: 10000},
		"QOJ":     {PerPage: 100, MaxPages: 200, MaxRecords: 20000},
		"ATCODER": {PerPage: 100, MaxPages: 2000, MaxRecords: 200000},
	}
	for index, spec := range all {
		if spec.Code != wantCodes[index] {
			t.Fatalf("All()[%d] = %q, want %q", index, spec.Code, wantCodes[index])
		}
		if spec.Channel != wantChannels[spec.Code] {
			t.Errorf("%s channel = %q, want %q", spec.Code, spec.Channel, wantChannels[spec.Code])
		}
		if spec.Limits != wantLimits[spec.Code] {
			t.Errorf("%s limits = %+v, want %+v", spec.Code, spec.Limits, wantLimits[spec.Code])
		}
	}
	legacy := ojcatalog.All()
	legacy[0].Code = "MUTATED"
	if ojcatalog.All()[0].Code != "CODEFORCES" {
		t.Fatal("All() must return a copy")
	}
	if _, ok := ojcatalog.ByCode("codeforces"); ok {
		t.Fatal("ByCode must be exact canonical codes")
	}
	if spec, ok := ojcatalog.ByCode("ATCODER"); !ok || spec.Legacy != ojkit.AtCoder {
		t.Fatalf("ByCode(ATCODER) = %+v/%v", spec, ok)
	}
}

func TestNormalizeUsernameRules(t *testing.T) {
	if got, issue := ojcatalog.NormalizeUsername("CODEFORCES", "  Tourist  "); issue != ojcatalog.UsernameOK || got != "Tourist" {
		t.Fatalf("Codeforces trim = %q/%v", got, issue)
	}
	cases := []struct {
		raw   string
		want  string
		issue ojcatalog.UsernameIssue
	}{
		{"1001", "1001", ojcatalog.UsernameOK},
		{"  https://ac.nowcoder.com/acm/contest/profile/12345/practice-coding ", "12345", ojcatalog.UsernameOK},
		{"/users/9876", "9876", ojcatalog.UsernameOK},
		{"nickname", "", ojcatalog.UsernameInvalidDigits},
		{"https://example.com/users/123", "", ojcatalog.UsernameInvalidDigits},
		{"123456789012345678901", "", ojcatalog.UsernameInvalidDigits},
		{"", "", ojcatalog.UsernameInvalidDigits},
	}
	for _, tc := range cases {
		got, issue := ojcatalog.NormalizeUsername("NOWCODER", tc.raw)
		if got != tc.want || issue != tc.issue {
			t.Errorf("NormalizeUsername(NOWCODER, %q) = %q/%v, want %q/%v", tc.raw, got, issue, tc.want, tc.issue)
		}
	}
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	if _, issue := ojcatalog.NormalizeUsername("LEETCODE", string(long)); issue != ojcatalog.UsernameInvalidLength {
		t.Fatalf("65-char handle issue = %v, want invalid length", issue)
	}
	if got, issue := ojcatalog.NormalizeUsername("LEETCODE", "  slug  "); issue != ojcatalog.UsernameOK || got != "slug" {
		t.Fatalf("LeetCode trim = %q/%v", got, issue)
	}
}
